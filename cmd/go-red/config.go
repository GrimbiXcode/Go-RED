package main

import (
	"bytes"
	"errors"
	"flag"
	"fmt"
	"io"
	"maps"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/GrimbiXcode/Go-RED/internal/adminauth"
	"github.com/GrimbiXcode/Go-RED/internal/appcert"
	"github.com/GrimbiXcode/Go-RED/internal/extension"
	"github.com/GrimbiXcode/Go-RED/internal/hostguard"
	"github.com/GrimbiXcode/Go-RED/internal/instance"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/httpserver"
	"github.com/GrimbiXcode/Go-RED/internal/state"
	"github.com/GrimbiXcode/Go-RED/internal/tracing"
)

// Config holds the server configuration. Values come from, in rising
// precedence, the built-in defaults, an optional YAML file (-config or
// GORED_CONFIG), GORED_* environment variables and command-line flags; see
// loadConfig. The yaml tags are the keys of the config file.
type Config struct {
	// Port is the TCP port the HTTP server listens on.
	Port int `yaml:"port"`
	// Host is the address the server listens on. Empty means all of them if
	// a login is needed, and this computer only if not (setup.go).
	Host string `yaml:"host"`
	// NoAuth leaves the server open to everybody who reaches it, for one
	// behind a proxy that asks for a login.
	NoAuth bool `yaml:"noAuth"`
	// TLS encrypts the server's port.
	TLS TLSConfig `yaml:"tls"`
	// DataDir holds the persisted flows (and their backups and quarantine).
	DataDir string `yaml:"dataDir"`
	// WebUIDir, when set, serves the editor from that directory instead of
	// the build embedded in the binary (a development convenience).
	WebUIDir string `yaml:"webDir"`
	// MaxInflight bounds concurrent node executions per flow; a flow's own
	// maxConcurrency overrides it.
	MaxInflight int `yaml:"maxInflight"`
	// MaxMessages is the message queue size per flow.
	MaxMessages int `yaml:"maxMessages"`
	// LogLevel is debug, info, warn or error.
	LogLevel string `yaml:"logLevel"`
	// AuthToken, when set, is required as a bearer token on /api/*, /ws and
	// /metrics (health and version stay public).
	AuthToken string `yaml:"authToken"`
	// AllowedOrigins lists browser origins (scheme://host[:port], or "*")
	// that may call the API and open the WebSocket from another site; the
	// editor's own origin is always allowed.
	AllowedOrigins []string `yaml:"allowedOrigins"`
	// RateLimit caps import and deploy requests per client address and
	// minute; 0 disables the limit.
	RateLimit int `yaml:"rateLimit"`
	// BackupKeep is how many backups of a flow file are kept (0 disables).
	BackupKeep int `yaml:"backupKeep"`
	// BackupInterval is the minimum age of the newest backup before a save
	// makes another one.
	BackupInterval time.Duration `yaml:"backupInterval"`
	// ContextStorage configures the named context stores (Node-RED's
	// contextStorage); empty means one memory store.
	ContextStorage map[string]ContextStoreConfig `yaml:"contextStorage"`
	// CredentialSecret encrypts credentials.json; empty means a generated
	// key kept in the data directory (with a warning at startup).
	CredentialSecret string `yaml:"credentialSecret"`
	// ContextFlushInterval is how often localfilesystem context stores
	// write changes, unless a store sets its own flushInterval.
	ContextFlushInterval time.Duration `yaml:"contextFlushInterval"`
	// AdminAuth configures users who log in to the editor and the admin
	// API, as Node-RED's adminAuth setting does; only the config file sets
	// it.
	AdminAuth *AdminAuthConfig `yaml:"adminAuth"`
	// Extensions are processes that provide more node types
	// (docs/EXTENSIONS.md); only the config file sets them.
	Extensions []extension.Config `yaml:"extensions"`

	// Flows is what flows may use of the server's computer.
	Flows FlowsConfig `yaml:"flows"`
	// settingFiles are the files that GORED_*_FILE variables named.
	settingFiles []string
	// HTTPNodes is what the server demands of the endpoints of flows.
	HTTPNodes HTTPNodesConfig `yaml:"httpNodes"`

	// Audit is the log of who did what.
	Audit AuditConfig `yaml:"audit"`
	// Fleet is for a server that is the hub of others.
	Fleet FleetConfig `yaml:"fleet"`
	// Instance says which server this is.
	Instance InstanceConfig `yaml:"instance"`
	// Tracing sends how messages go through the flows to a collector.
	Tracing TracingConfig `yaml:"tracing"`

	// ImportContext, set only on the command line, makes the server copy a
	// Node-RED context directory into a context store and exit
	// (importNodeREDContext). ImportContextFlows is that installation's
	// flows.json, ImportContextStore the store to write to.
	ImportContext      string `yaml:"-"`
	ImportContextFlows string `yaml:"-"`
	ImportContextStore string `yaml:"-"`
	// HashPassword, set only on the command line, makes the server read a
	// password from standard input, print its bcrypt hash for adminAuth and
	// exit.
	HashPassword bool `yaml:"-"`
	// SetAdmin, set only on the command line, makes the server read a
	// password from standard input, store it for this user and exit.
	SetAdmin string `yaml:"-"`
	// File is the config file the values came from, empty without one.
	File string `yaml:"-"`
}

// InstanceConfig tells this server from others:
//
//	instance:
//	  name: Press line 1
//	  labels: {plant: berlin, line: "1"}
type InstanceConfig struct {
	Name   string            `yaml:"name"`
	Labels map[string]string `yaml:"labels"`
}

// TracingConfig sends traces of OpenTelemetry over OTLP/HTTP; without an endpoint
// there are none:
//
//	tracing:
//	  endpoint: http://collector:4318   # /v1/traces is added
//	  sample: 0.1                       # share of the traces, default 1
//	  headers: {Authorization: "Basic ..."}
//	  ca: /etc/ssl/plant-ca.pem
//	  service: go-red                   # service.name
type TracingConfig struct {
	Endpoint string            `yaml:"endpoint"`
	Sample   float64           `yaml:"sample"`
	Headers  map[string]string `yaml:"headers"`
	CA       string            `yaml:"ca"`
	Service  string            `yaml:"service"`
}

// options are those of internal/tracing, for the server here.
func (c TracingConfig) options(here instance.Identity) tracing.Options {
	resource := map[string]string{"service.name": c.Service, "service.version": version}
	if here.ID != "" {
		resource["service.instance.id"] = here.ID
	}
	if here.Name != "" {
		resource["gored.instance.name"] = here.Name
	}
	for key, value := range here.Labels {
		resource["gored.label."+key] = value
	}
	return tracing.Options{Endpoint: c.Endpoint, Headers: c.Headers, CA: c.CA, Sample: c.Sample, Version: version, Resource: resource}
}

func (c TracingConfig) validate() error {
	if c.Endpoint == "" {
		return nil
	}
	if err := c.options(instance.Identity{}).Check(); err != nil {
		return fmt.Errorf("tracing: %w", err)
	}
	return nil
}

// parseHeaders reads name=value,name=value. Errors do not show the values.
func parseHeaders(s string) (map[string]string, error) {
	headers := map[string]string{}
	for i, item := range splitList(s) {
		name, value, ok := strings.Cut(item, "=")
		if !ok {
			return nil, fmt.Errorf("header %d must be name=value", i+1)
		}
		headers[strings.TrimSpace(name)] = strings.TrimSpace(value)
	}
	return headers, nil
}

// parseLabels reads plant=berlin,line=1.
func parseLabels(s string) (map[string]string, error) {
	labels := map[string]string{}
	for _, item := range splitList(s) {
		key, value, ok := strings.Cut(item, "=")
		key = strings.TrimSpace(key)
		if _, twice := labels[key]; !ok || twice {
			return nil, fmt.Errorf("instance labels: %q must be key=value, each key once", item)
		}
		labels[key] = strings.TrimSpace(value)
	}
	return labels, nil
}

func formatLabels(labels map[string]string) string {
	items := make([]string, 0, len(labels))
	for _, key := range slices.Sorted(maps.Keys(labels)) {
		items = append(items, key+"="+labels[key])
	}
	return strings.Join(items, ",")
}

// FlowsConfig is what flows may use of the computer the server runs on.
// "*" in a list releases everything of its kind:
//
//	flows:
//	  files: [/srv/plant, /mnt/reports]    # default: <dataDir>/files
//	  env: [PLANT_*, MQTT_HOST]            # default: none
//	  commands: [uptime, /opt/plant/bin/*] # default: none
//	  denyNodes: ["tcp*", exec]            # default: none
//	  network: [10.20.0.0/16, "*.example.com:443"] # default: "*"
//	  denyNetwork: [10.20.0.1]             # default: none
type FlowsConfig struct {
	Files     []string `yaml:"files"`
	Env       []string `yaml:"env"`
	Commands  []string `yaml:"commands"`
	DenyNodes []string `yaml:"denyNodes"`
	// Network and DenyNetwork are where flows may connect to, see
	// hostguard.Policy. Without Network they may connect to everything but
	// what needs an entry of its own.
	Network     []string `yaml:"network"`
	DenyNetwork []string `yaml:"denyNetwork"`
	// Secrets is a directory with one file per secret, such as /run/secrets.
	// Credential fields of nodes may name them.
	Secrets string `yaml:"secrets"`
}

// flowFilesDir is where flows keep their files unless flows.files says
// otherwise.
func (c Config) flowFilesDir() string { return filepath.Join(c.DataDir, "files") }

// flowPolicy is the part of FlowsConfig that internal/hostguard enforces.
func (c Config) flowPolicy() hostguard.Policy {
	p := hostguard.Policy{Files: c.Flows.Files, Env: c.Flows.Env, Commands: c.Flows.Commands,
		Network: c.Flows.Network, DenyNetwork: c.Flows.DenyNetwork, Secrets: c.Flows.Secrets}
	if p.Network == nil {
		p.Network = []string{hostguard.Everything}
	}
	if p.Files == nil {
		p.Files = []string{c.flowFilesDir()}
	}
	return p
}

// HTTPNodesConfig is the policy for "http in" and "websocket-listener"
// nodes. A flow can be stricter, never laxer:
//
//	httpNodes:
//	  allowAnonymous: ["/health"]   # paths that need no access profile
//	  minTLS: "1.2"
//	  maxBodyBytes: 10485760
type HTTPNodesConfig struct {
	AllowAnonymous []string `yaml:"allowAnonymous"`
	MinTLS         string   `yaml:"minTLS"`
	MaxBodyBytes   int64    `yaml:"maxBodyBytes"`
}

func (c HTTPNodesConfig) policy() httpserver.Policy {
	return httpserver.Policy{AllowAnonymous: c.AllowAnonymous, MinTLS: c.MinTLS, MaxBodyBytes: c.MaxBodyBytes}
}

// AdminAuthConfig is Node-RED's adminAuth setting in YAML:
//
//	adminAuth:
//	  type: credentials
//	  sessionExpiryTime: 604800   # seconds, default 7 days
//	  users:
//	    - username: admin
//	      password: "$2a$08$..."  # bcrypt, see -hash-password
//	      permissions: "*"        # or read, develop[:<area>], deploy[:<area>],
//	                              # dashboard:<id>[:operate], or a list
//	  default:
//	    permissions: read         # what requests without a login may do
//	  oidc: {...}                 # sign-in through a provider, see OIDCConfig
type AdminAuthConfig struct {
	Type              string            `yaml:"type"`
	SessionExpiryTime int               `yaml:"sessionExpiryTime"`
	Users             []AdminUserConfig `yaml:"users"`
	Default           *struct {
		Permissions any `yaml:"permissions"`
	} `yaml:"default"`
	OIDC *OIDCConfig `yaml:"oidc"`
}

// AdminUserConfig is one user of AdminAuthConfig.
type AdminUserConfig struct {
	Username    string `yaml:"username"`
	Password    string `yaml:"password"`
	Permissions any    `yaml:"permissions"`
}

// users checks the users and returns them, with the permission of
// requests that carry no login.
func (a *AdminAuthConfig) users() (*adminauth.Users, adminauth.Permission, error) {
	if a.Type != "" && a.Type != "credentials" {
		return nil, "", fmt.Errorf("adminAuth: type %q is not supported (only credentials)", a.Type)
	}
	if a.SessionExpiryTime < 0 {
		return nil, "", errors.New("adminAuth: sessionExpiryTime must not be negative")
	}
	if a.OIDC != nil {
		if _, err := a.OIDC.settings(); err != nil {
			return nil, "", err
		}
	} else if len(a.Users) == 0 {
		return nil, "", errors.New("adminAuth: no users")
	}
	list := make([]adminauth.User, 0, len(a.Users))
	for _, u := range a.Users {
		p, err := adminauth.ParsePermission(u.Permissions)
		if err != nil {
			return nil, "", fmt.Errorf("adminAuth: user %q: %w", u.Username, err)
		}
		list = append(list, adminauth.User{Username: u.Username, PasswordHash: u.Password, Permission: p})
	}
	users, err := adminauth.NewUsers(list)
	if err != nil {
		return nil, "", err
	}
	anonymous := adminauth.PermissionNone
	if a.Default != nil {
		if anonymous, err = adminauth.ParsePermission(a.Default.Permissions); err != nil {
			return nil, "", fmt.Errorf("adminAuth: default: %w", err)
		}
	}
	return users, anonymous, nil
}

// sessionExpiry is how long a login lasts.
func (a *AdminAuthConfig) sessionExpiry() time.Duration {
	if a.SessionExpiryTime == 0 {
		return adminauth.DefaultExpiry
	}
	return time.Duration(a.SessionExpiryTime) * time.Second
}

// flagOutput receives flag errors and the -help text (tests replace it).
var flagOutput io.Writer = os.Stderr

// secretFlag registers a flag for a secret. Unlike the other flags it does
// not show the value so far (from the config file or environment) as its
// default, so -help and the usage text printed on a mistyped flag, which
// often end up in service logs, never contain the secret.
func secretFlag(fs *flag.FlagSet, dst *string, name, usage string) {
	fs.Func(name, usage, func(v string) error {
		*dst = v
		return nil
	})
}

// defaultConfig is the configuration without any file, env or flag.
func defaultConfig() Config {
	return Config{
		Port:           8080,
		DataDir:        "data",
		MaxInflight:    1024,
		MaxMessages:    1000,
		LogLevel:       "info",
		RateLimit:      60,
		BackupKeep:     5,
		BackupInterval: 10 * time.Minute,

		ContextFlushInterval: 30 * time.Second,
		Audit:                AuditConfig{Days: 365},
		Tracing:              TracingConfig{Sample: 1, Service: "go-red"},
	}
}

// loadConfig builds the configuration from args (the command line without
// the program name) and getenv (usually os.Getenv). It returns the config,
// whether -version was asked for, and any parse or validation error.
func loadConfig(args []string, getenv func(string) string) (Config, bool, error) {
	cfg := defaultConfig()

	// 1. Config file: -config on the command line wins over GORED_CONFIG.
	file := getenv("GORED_CONFIG")
	if fromArgs := configFileFromArgs(args); fromArgs != "" {
		file = fromArgs
	}
	if file != "" {
		if err := loadConfigFile(file, &cfg); err != nil {
			return cfg, false, err
		}
		cfg.File = file
	}

	// 2. Environment.
	if err := applyEnv(&cfg, getenv); err != nil {
		return cfg, false, err
	}

	// 3. Flags, whose defaults are the values so far, so an unset flag
	// keeps what file and environment said.
	fs := flag.NewFlagSet("go-red", flag.ContinueOnError)
	fs.SetOutput(flagOutput)
	fs.String("config", file, "YAML config file (keys: port, host, noAuth, tls, dataDir, webDir, maxInflight, maxMessages, logLevel, authToken, allowedOrigins, rateLimit, backupKeep, backupInterval, credentialSecret, contextStorage, contextFlushInterval, adminAuth, extensions, flows, httpNodes, audit, instance, tracing)")
	fs.IntVar(&cfg.Port, "port", cfg.Port, "Port to listen on")
	fs.StringVar(&cfg.Host, "host", cfg.Host, "Address to listen on, e.g. 0.0.0.0 or localhost (empty: all addresses if a login is needed, otherwise this computer only)")
	fs.BoolVar(&cfg.NoAuth, "no-auth", cfg.NoAuth, "Let everybody who reaches the server do everything; only behind a proxy that asks for a login")
	fs.StringVar(&cfg.TLS.Cert, "tls-cert", cfg.TLS.Cert, "PEM file with the certificate (and its chain) for HTTPS")
	fs.StringVar(&cfg.TLS.Key, "tls-key", cfg.TLS.Key, "PEM file with the private key of -tls-cert")
	fs.BoolVar(&cfg.TLS.SelfSigned, "tls-self-signed", cfg.TLS.SelfSigned, "Use HTTPS with a certificate the server makes itself and keeps in the data directory")
	fs.StringVar(&cfg.DataDir, "data-dir", cfg.DataDir, "Directory for flow data")
	fs.StringVar(&cfg.WebUIDir, "web-dir", cfg.WebUIDir, "Serve the editor from this directory instead of the embedded build (development)")
	fs.IntVar(&cfg.MaxInflight, "max-inflight", cfg.MaxInflight, "Maximum concurrent node executions per flow (a flow's maxConcurrency overrides it)")
	fs.IntVar(&cfg.MaxMessages, "max-messages", cfg.MaxMessages, "Messages that may wait in a flow before its sources wait (or lose them, if the flow says so)")
	fs.StringVar(&cfg.LogLevel, "log-level", cfg.LogLevel, "Log level: debug, info, warn, error")
	secretFlag(fs, &cfg.AuthToken, "auth-token", "Bearer token required on /api/*, /ws and /metrics (prefer GORED_AUTH_TOKEN or the config file)")
	origins := fs.String("allowed-origins", strings.Join(cfg.AllowedOrigins, ","), "Comma-separated browser origins allowed to use the API cross-site, or * (the editor's own origin is always allowed)")
	fs.IntVar(&cfg.RateLimit, "rate-limit", cfg.RateLimit, "Import and deploy requests allowed per client and minute (0 disables)")
	fs.IntVar(&cfg.BackupKeep, "backup-keep", cfg.BackupKeep, "Backups to keep per flow file (0 disables)")
	fs.DurationVar(&cfg.BackupInterval, "backup-interval", cfg.BackupInterval, "Minimum time between two backups of the same flow")
	anonymous := fs.String("http-allow-anonymous", strings.Join(cfg.HTTPNodes.AllowAnonymous, ","), "Comma-separated paths of http in and websocket-listener nodes that need no access profile, e.g. /health,/public/*; * allows all")
	listFlag(fs, &cfg.Flows.Files, "flow-files", "Comma-separated directories flows may read and write, * for all; relative names in flows start at the first (default: files in the data directory)")
	listFlag(fs, &cfg.Flows.Env, "flow-env", "Comma-separated environment variables flows may read, e.g. PLANT_*,MQTT_HOST; * for all but the server's own")
	listFlag(fs, &cfg.Flows.Commands, "flow-commands", "Comma-separated commands the exec node may run, as name, path or directory/*; * for all")
	listFlag(fs, &cfg.Flows.DenyNodes, "deny-nodes", "Comma-separated node types that must not run on this server, e.g. exec,tcp*")
	listFlag(fs, &cfg.Flows.Network, "flow-network", "Comma-separated addresses flows may connect to, as address, range, name or *.name, each with an optional :port or :from-to, e.g. 10.20.0.0/16,broker.example.com:8883 (default: * for all but cloud metadata and this server)")
	listFlag(fs, &cfg.Flows.DenyNetwork, "deny-network", "Comma-separated addresses flows may not connect to, written like -flow-network")
	fs.StringVar(&cfg.Flows.Secrets, "flow-secrets", cfg.Flows.Secrets, "Directory with one file per secret, e.g. /run/secrets, that credential fields of nodes may name (default: none)")
	fs.IntVar(&cfg.Audit.Days, "audit-days", cfg.Audit.Days, "Days to keep the log of who did what (0: for good)")
	fs.BoolVar(&cfg.Fleet.Approval, "fleet-approval", cfg.Fleet.Approval, "A second administrator has to approve each rollout to the fleet")
	fs.BoolVar(&cfg.Audit.Log, "audit-log", cfg.Audit.Log, "Write who did what to the server's log too")
	fs.StringVar(&cfg.Instance.Name, "instance-name", cfg.Instance.Name, "Name of this server in the editor, metrics and log, e.g. \"Press line 1\"")
	fs.Func("instance-labels", "Comma-separated labels of this server for metrics and flows, e.g. plant=berlin,line=1", func(v string) (err error) {
		cfg.Instance.Labels, err = parseLabels(v)
		return err
	})
	fs.StringVar(&cfg.Tracing.Endpoint, "tracing-endpoint", cfg.Tracing.Endpoint, "Collector that gets traces of the messages over OTLP/HTTP, e.g. http://collector:4318 (empty: no traces)")
	fs.Float64Var(&cfg.Tracing.Sample, "tracing-sample", cfg.Tracing.Sample, "Share of the traces to record, 0 to 1")
	fs.StringVar(&cfg.Tracing.CA, "tracing-ca", cfg.Tracing.CA, "PEM file with the authority of the collector's certificate (empty: those of the system)")
	fs.StringVar(&cfg.Tracing.Service, "tracing-service", cfg.Tracing.Service, "Name of this server's service in traces")
	secretFlag(fs, &cfg.CredentialSecret, "credential-secret", "Key that encrypts node credentials in credentials.json (prefer GORED_CREDENTIAL_SECRET or the config file; empty: a generated key kept in the data directory)")
	contextStorage := fs.String("context-storage", formatContextStorage(cfg.ContextStorage), "Context stores as name=module pairs (memory, localfilesystem), e.g. default=memory,file=localfilesystem; default=<name> makes another store the default")
	fs.DurationVar(&cfg.ContextFlushInterval, "context-flush-interval", cfg.ContextFlushInterval, "How often localfilesystem context stores write changes")
	fs.StringVar(&cfg.ImportContext, "import-context", "", "Copy a Node-RED localfilesystem context directory (<userDir>/context) into a context store and exit; run it with the server stopped, after importing the flows")
	fs.StringVar(&cfg.ImportContextFlows, "import-context-flows", "", "The Node-RED flows.json that -import-context matches flows by (default: flows.json next to the context directory)")
	fs.StringVar(&cfg.ImportContextStore, "import-context-store", "", "The localfilesystem context store -import-context writes to (default: default)")
	fs.BoolVar(&cfg.HashPassword, "hash-password", false, "Read a password from standard input, print its bcrypt hash for adminAuth in the config file and exit")
	fs.StringVar(&cfg.SetAdmin, "set-admin", "", "Read a password from standard input, store it for this user, who may do everything, and exit; the user is created if needed")
	showVersion := fs.Bool("version", false, "Print the version and exit")
	if err := fs.Parse(args); err != nil {
		return cfg, false, err
	}
	cfg.AllowedOrigins = splitList(*origins)
	cfg.HTTPNodes.AllowAnonymous = splitList(*anonymous)
	if *contextStorage != formatContextStorage(cfg.ContextStorage) {
		stores, err := parseContextStorage(*contextStorage)
		if err != nil {
			return cfg, false, err
		}
		cfg.ContextStorage = stores
	}

	if err := cfg.validate(); err != nil {
		return cfg, false, err
	}
	return cfg, *showVersion, nil
}

// secretFiles are the files with secrets of the server and the ones that say
// who did what, what runs after a restart and which server this is; flows may
// neither read nor change them (hostguard.Protect).
func (c Config) secretFiles() []string {
	files := state.SecretFiles(c.DataDir)
	for _, name := range []string{"audit.db", "deploys.db"} {
		db := filepath.Join(c.DataDir, name)
		files = append(files, db, db+"-wal", db+"-shm")
	}
	files = append(files, filepath.Join(c.DataDir, "instance.json"), filepath.Join(c.DataDir, "parameters.json"))
	files = append(files, filepath.Join(c.DataDir, sessionsFile), filepath.Join(c.DataDir, devicesFile))
	files = append(files, filepath.Join(c.DataDir, usersFile), filepath.Join(c.DataDir, areasFile), filepath.Join(c.DataDir, fleetFile), filepath.Join(c.DataDir, hubFile), filepath.Join(c.DataDir, selfSignedKeyFile))
	certificate := filepath.Join(c.DataDir, "certificate")
	for _, name := range []string{appcert.File, appcert.KeyFile} {
		files = append(files, filepath.Join(certificate, name), filepath.Join(certificate, name+".tmp"))
	}
	if c.TLS.Key != "" {
		files = append(files, c.TLS.Key)
	}
	if c.File != "" {
		files = append(files, c.File)
	}
	files = append(files, c.settingFiles...)
	return files
}

// listFlag is a flag for a comma-separated list. An empty value empties it.
func listFlag(fs *flag.FlagSet, dst *[]string, name, usage string) {
	fs.Func(name, usage, func(v string) error {
		*dst = append([]string{}, splitList(v)...)
		return nil
	})
}

// configFileFromArgs finds -config in args without parsing the rest, so the
// file can be read before the other flags are given their defaults.
func configFileFromArgs(args []string) string {
	for i, arg := range args {
		name, value, hasValue := strings.Cut(strings.TrimLeft(arg, "-"), "=")
		if !strings.HasPrefix(arg, "-") || name != "config" {
			continue
		}
		if hasValue {
			return value
		}
		if i+1 < len(args) {
			return args[i+1]
		}
	}
	return ""
}

// loadConfigFile decodes a YAML file into cfg; keys it does not know are
// an error, so a typo never passes silently as "default".
func loadConfigFile(path string, cfg *Config) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("config file: %w", err)
	}
	decoder := yaml.NewDecoder(bytes.NewReader(data))
	decoder.KnownFields(true)
	if err := decoder.Decode(cfg); err != nil && !errors.Is(err, io.EOF) {
		return fmt.Errorf("config file %s: %w", path, err)
	}
	return nil
}

// secretVars may also come from a file, named by the variable with _FILE
// at its end, as Docker and Kubernetes provide secrets.
var secretVars = []string{"GORED_AUTH_TOKEN", "GORED_CREDENTIAL_SECRET", "GORED_OIDC_CLIENT_SECRET", "GORED_TRACING_HEADERS"}

// applyEnv overrides cfg with every GORED_* variable that is set.
func applyEnv(cfg *Config, getenv func(string) string) error {
	setInt := func(dst *int) func(string) error {
		return func(v string) error {
			n, err := strconv.Atoi(v)
			if err != nil {
				return err
			}
			*dst = n
			return nil
		}
	}
	setString := func(dst *string) func(string) error {
		return func(v string) error {
			*dst = v
			return nil
		}
	}
	setDuration := func(dst *time.Duration) func(string) error {
		return func(v string) error {
			d, err := time.ParseDuration(v)
			if err != nil {
				return err
			}
			*dst = d
			return nil
		}
	}
	setBool := func(dst *bool) func(string) error {
		return func(v string) error {
			b, err := strconv.ParseBool(v)
			if err != nil {
				return err
			}
			*dst = b
			return nil
		}
	}
	setList := func(dst *[]string) func(string) error {
		return func(v string) error { *dst = splitList(v); return nil }
	}
	// The switch from before there was a list.
	if getenv("GORED_ENABLE_EXEC") != "" && cfg.Flows.Commands == nil {
		cfg.Flows.Commands = []string{hostguard.Everything}
	}
	vars := []struct {
		key   string
		apply func(string) error
	}{
		{"GORED_PORT", setInt(&cfg.Port)},
		{"GORED_HOST", setString(&cfg.Host)},
		{"GORED_NO_AUTH", setBool(&cfg.NoAuth)},
		{"GORED_TLS_CERT", setString(&cfg.TLS.Cert)},
		{"GORED_TLS_KEY", setString(&cfg.TLS.Key)},
		{"GORED_TLS_SELF_SIGNED", setBool(&cfg.TLS.SelfSigned)},
		{"GORED_DATA_DIR", setString(&cfg.DataDir)},
		{"GORED_AUDIT_DAYS", setInt(&cfg.Audit.Days)},
		{"GORED_AUDIT_LOG", setBool(&cfg.Audit.Log)},
		{"GORED_FLEET_APPROVAL", setBool(&cfg.Fleet.Approval)},
		{"GORED_INSTANCE_NAME", setString(&cfg.Instance.Name)},
		{"GORED_INSTANCE_LABELS", func(v string) (err error) { cfg.Instance.Labels, err = parseLabels(v); return err }},
		{"GORED_TRACING_ENDPOINT", setString(&cfg.Tracing.Endpoint)},
		{"GORED_TRACING_SAMPLE", func(v string) (err error) { cfg.Tracing.Sample, err = strconv.ParseFloat(v, 64); return err }},
		{"GORED_TRACING_HEADERS", func(v string) (err error) { cfg.Tracing.Headers, err = parseHeaders(v); return err }},
		{"GORED_TRACING_CA", setString(&cfg.Tracing.CA)},
		{"GORED_TRACING_SERVICE", setString(&cfg.Tracing.Service)},
		{"GORED_WEB_DIR", setString(&cfg.WebUIDir)},
		{"GORED_MAX_INFLIGHT", setInt(&cfg.MaxInflight)},
		{"GORED_MAX_MESSAGES", setInt(&cfg.MaxMessages)},
		{"GORED_LOG_LEVEL", setString(&cfg.LogLevel)},
		{"GORED_AUTH_TOKEN", setString(&cfg.AuthToken)},
		{"GORED_CREDENTIAL_SECRET", setString(&cfg.CredentialSecret)},
		{"GORED_OIDC_CLIENT_SECRET", func(v string) error {
			if cfg.AdminAuth == nil || cfg.AdminAuth.OIDC == nil {
				return errors.New("the config file has no adminAuth.oidc")
			}
			cfg.AdminAuth.OIDC.ClientSecret = v
			return nil
		}},
		{"GORED_ALLOWED_ORIGINS", func(v string) error { cfg.AllowedOrigins = splitList(v); return nil }},
		{"GORED_HTTP_ALLOW_ANONYMOUS", func(v string) error { cfg.HTTPNodes.AllowAnonymous = splitList(v); return nil }},
		{"GORED_FLOW_FILES", setList(&cfg.Flows.Files)},
		{"GORED_FLOW_ENV", setList(&cfg.Flows.Env)},
		{"GORED_FLOW_COMMANDS", setList(&cfg.Flows.Commands)},
		{"GORED_DENY_NODES", setList(&cfg.Flows.DenyNodes)},
		{"GORED_FLOW_NETWORK", setList(&cfg.Flows.Network)},
		{"GORED_DENY_NETWORK", setList(&cfg.Flows.DenyNetwork)},
		{"GORED_FLOW_SECRETS", setString(&cfg.Flows.Secrets)},
		{"GORED_RATE_LIMIT", setInt(&cfg.RateLimit)},
		{"GORED_BACKUP_KEEP", setInt(&cfg.BackupKeep)},
		{"GORED_BACKUP_INTERVAL", setDuration(&cfg.BackupInterval)},
		{"GORED_CONTEXT_STORAGE", func(v string) error {
			stores, err := parseContextStorage(v)
			if err != nil {
				return err
			}
			cfg.ContextStorage = stores
			return nil
		}},
		{"GORED_CONTEXT_FLUSH_INTERVAL", setDuration(&cfg.ContextFlushInterval)},
	}
	for _, v := range vars {
		value := getenv(v.key)
		if slices.Contains(secretVars, v.key) {
			file := getenv(v.key + "_FILE")
			switch {
			case file != "" && value != "":
				return fmt.Errorf("%s and %s_FILE are both set", v.key, v.key)
			case file != "":
				var err error
				if value, err = hostguard.ReadSecretFile(file); err != nil {
					return fmt.Errorf("%s_FILE: %w", v.key, err)
				}
				cfg.settingFiles = append(cfg.settingFiles, file)
			}
		}
		if value == "" {
			continue
		}
		if err := v.apply(value); err != nil {
			return fmt.Errorf("%s: %w", v.key, err)
		}
	}
	return nil
}

// splitList turns a comma-separated list into its trimmed, non-empty items.
func splitList(s string) []string {
	var out []string
	for _, item := range strings.Split(s, ",") {
		if item = strings.TrimSpace(item); item != "" {
			out = append(out, item)
		}
	}
	return out
}

// validate rejects values the server could not run with.
func (c Config) validate() error {
	if c.Port < 1 || c.Port > 65535 {
		return fmt.Errorf("port must be between 1 and 65535, got %d", c.Port)
	}
	if strings.ContainsAny(c.Host, "/ ") || strings.Contains(c.Host, ":") && net.ParseIP(c.Host) == nil {
		return fmt.Errorf("host must be a name or an address without a port, got %q", c.Host)
	}
	if c.NoAuth && (c.AuthToken != "" || c.AdminAuth != nil) {
		return errors.New("noAuth contradicts authToken and adminAuth")
	}
	if c.Audit.Days < 0 {
		return errors.New("audit: days must not be negative")
	}
	if err := instance.Check(c.Instance.Name, c.Instance.Labels); err != nil {
		return err
	}
	if err := c.Tracing.validate(); err != nil {
		return err
	}
	if err := c.TLS.validate(); err != nil {
		return err
	}
	names := map[string]bool{}
	for _, x := range c.Extensions {
		if err := x.Check(); err != nil {
			return err
		}
		if names[x.Name] {
			return fmt.Errorf("two extensions are named %q", x.Name)
		}
		names[x.Name] = true
	}
	if c.MaxInflight < 1 {
		return fmt.Errorf("max-inflight must be at least 1, got %d", c.MaxInflight)
	}
	if c.MaxMessages < 1 {
		return fmt.Errorf("max-messages must be at least 1, got %d", c.MaxMessages)
	}
	if c.RateLimit < 0 || c.BackupKeep < 0 || c.BackupInterval < 0 {
		return errors.New("rate-limit, backup-keep and backup-interval must not be negative")
	}
	switch strings.ToLower(c.LogLevel) {
	case "debug", "info", "warn", "warning", "error":
	default:
		return fmt.Errorf("log-level must be debug, info, warn or error, got %q", c.LogLevel)
	}
	if c.ContextFlushInterval < 0 {
		return errors.New("context-flush-interval must not be negative")
	}
	if err := c.flowPolicy().Check(); err != nil {
		return fmt.Errorf("flows: %w", err)
	}
	if err := c.HTTPNodes.policy().Check(); err != nil {
		return fmt.Errorf("httpNodes: %w", err)
	}
	if err := validateContextStorage(c.ContextStorage); err != nil {
		return err
	}
	if err := validateToken(c.AuthToken); err != nil {
		return err
	}
	if c.AdminAuth != nil {
		if _, _, err := c.AdminAuth.users(); err != nil {
			return err
		}
	}
	for _, origin := range c.AllowedOrigins {
		if origin == "*" {
			continue
		}
		u, err := url.Parse(origin)
		if err != nil || u.Scheme == "" || u.Host == "" || u.Path != "" {
			return fmt.Errorf("allowed origin %q must look like scheme://host[:port]", origin)
		}
	}
	return nil
}

// FleetConfig are the settings of a hub.
type FleetConfig struct {
	// Approval means that a rollout waits until a second administrator
	// approves it.
	Approval bool `yaml:"approval"`
}
