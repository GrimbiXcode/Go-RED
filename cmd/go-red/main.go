// Package main is the entry point for the Go—RED application.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
	_ "time/tzdata" // the Docker image and Windows have no time zones

	"github.com/google/uuid"

	"github.com/GrimbiXcode/Go-RED/cmd/go-red/websocket"
	"github.com/GrimbiXcode/Go-RED/internal/adminauth"
	"github.com/GrimbiXcode/Go-RED/internal/appcert"
	"github.com/GrimbiXcode/Go-RED/internal/audit"
	"github.com/GrimbiXcode/Go-RED/internal/dashboard"
	"github.com/GrimbiXcode/Go-RED/internal/deploys"
	"github.com/GrimbiXcode/Go-RED/internal/dto"
	"github.com/GrimbiXcode/Go-RED/internal/engine"
	"github.com/GrimbiXcode/Go-RED/internal/extension"
	"github.com/GrimbiXcode/Go-RED/internal/fleet"
	"github.com/GrimbiXcode/Go-RED/internal/history"
	"github.com/GrimbiXcode/Go-RED/internal/hostguard"
	"github.com/GrimbiXcode/Go-RED/internal/instance"
	"github.com/GrimbiXcode/Go-RED/internal/logtail"
	"github.com/GrimbiXcode/Go-RED/internal/nodered"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/httpserver"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/tlsconfig"
	"github.com/GrimbiXcode/Go-RED/internal/notices"
	"github.com/GrimbiXcode/Go-RED/internal/packs"
	"github.com/GrimbiXcode/Go-RED/internal/points"
	"github.com/GrimbiXcode/Go-RED/internal/queue"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
	"github.com/GrimbiXcode/Go-RED/internal/state"
	"github.com/GrimbiXcode/Go-RED/internal/timeline"
	"github.com/GrimbiXcode/Go-RED/internal/tracing"
	"github.com/GrimbiXcode/Go-RED/internal/webui"
)

// version is set at build time via -ldflags "-X main.version=...".
var version = "dev"

// logLines is how many lines of the log stay in memory for the hub.
const logLines = 1000

// maxBodyBytes caps the size of any REST request body.
const maxBodyBytes = 10 << 20

func main() {
	config, showVersion, err := loadConfig(os.Args[1:], os.Getenv)
	if err != nil {
		fmt.Fprintln(os.Stderr, "go-red:", err)
		os.Exit(2)
	}
	if showVersion {
		fmt.Printf("go-red %s (%s)\n", version, packs.Variant())
		os.Exit(0)
	}
	logTail := setupLogging(config.LogLevel, config.Instance.Name)
	if config.HashPassword {
		hash, err := hashPasswordFromStdin(os.Stdin)
		if err != nil {
			fmt.Fprintln(os.Stderr, "go-red: hash password:", err)
			os.Exit(1)
		}
		fmt.Println(hash)
		os.Exit(0)
	}
	if config.SetAdmin != "" {
		if err := setAdmin(config, os.Stdin); err != nil {
			fmt.Fprintln(os.Stderr, "go-red: set admin:", err)
			os.Exit(1)
		}
		fmt.Printf("user %q can log in with the new password; restart the server if it is running\n", config.SetAdmin)
		os.Exit(0)
	}
	if config.ImportContext != "" {
		report, err := importNodeREDContext(config)
		if err != nil {
			fmt.Fprintln(os.Stderr, "go-red: import context:", err)
			os.Exit(1)
		}
		fmt.Printf("imported context: %d global keys, %d flows, %d nodes\n", report.Global, report.Flows, report.Nodes)
		for _, s := range report.Skipped {
			fmt.Println("skipped:", s)
		}
		os.Exit(0)
	}
	slog.Info("starting Go-RED", "version", version, "variant", packs.Variant(), "port", config.Port, "dataDir", config.DataDir, "webDir", config.WebUIDir,
		"auth", config.AuthToken != "", "users", config.AdminAuth != nil, "allowedOrigins", config.AllowedOrigins, "rateLimit", config.RateLimit)

	// Before any flow runs.
	hostguard.Protect(config.secretFiles()...)
	hostguard.ProtectPort(config.Port)
	if err := releaseToFlows(config); err != nil {
		slog.Error("invalid flows settings", "err", err)
		os.Exit(1)
	}
	if err := httpserver.SetPolicy(config.HTTPNodes.policy()); err != nil {
		slog.Error("invalid httpNodes settings", "err", err)
		os.Exit(1)
	}

	nodeRegistry := registry.GetGlobalRegistry()
	// Before anything reads the flows: the types say which fields are secret.
	extensions := startExtensions(config.Extensions, nodeRegistry)
	nodeRegistry.SetAbsent(packs.Absent())
	if err := nodeRegistry.Block(config.Flows.DenyNodes...); err != nil {
		slog.Error("invalid flows.denyNodes setting", "err", err)
		os.Exit(1)
	}
	slog.Info("node registry initialized", "nodeTypes", len(nodeRegistry.GetAllNodes()))

	flowStore, subflowStore, err := openFlowStore(config, nodeRegistry)
	if err != nil {
		slog.Error("failed to open the flow store", "err", err)
		os.Exit(1)
	}

	access, err := openLogins(config)
	if err != nil {
		slog.Error("failed to set up the users", "err", err)
		os.Exit(1)
	}
	oidcSignIn, err := openOIDC(config)
	if err != nil {
		slog.Error("failed to set up the sign-in provider", "err", err)
		os.Exit(1)
	}
	devices, err := adminauth.OpenDevices(filepath.Join(config.DataDir, devicesFile))
	if err != nil {
		slog.Error("failed to open the devices", "err", err)
		os.Exit(1)
	}

	areas, err := adminauth.OpenAreas(filepath.Join(config.DataDir, areasFile))
	if err != nil {
		slog.Error("failed to open the areas of the flows", "err", err)
		os.Exit(1)
	}

	contextStores, defaultContextStore, err := openContextStores(config)
	if err != nil {
		slog.Error("failed to open the context stores", "err", err)
		os.Exit(1)
	}

	data, err := state.OpenDataDir(config.DataDir)
	if err != nil {
		slog.Error("failed to open the data directory", "err", err)
		os.Exit(1)
	}

	instanceID, err := state.InstanceID(data)
	if err != nil {
		slog.Error("this instance has no ID", "err", err)
		os.Exit(1)
	}
	here := instance.Identity{ID: instanceID, Name: config.Instance.Name, Labels: config.Instance.Labels}
	instance.Set(here)
	appcert.Use(data.Certificate())
	slog.Info("instance", "id", here.ID, "name", here.Name, "labels", formatLabels(here.Labels))
	auditLog, err := audit.Open(data, audit.Options{Days: config.Audit.Days, Echo: config.Audit.Log})
	if err != nil {
		// A plant must not stand still because of it.
		slog.Error("nobody's actions are logged: the audit log cannot be opened", "err", err)
	}

	noticeManager := notices.NewManager()
	pointManager, err := points.Open(data)
	if err != nil {
		slog.Error("failed to open the data points", "err", err)
		os.Exit(1)
	}
	history, err := timeline.Open(data)
	if err != nil {
		// Everything else works without it.
		slog.Error("data points have no history", "err", err)
	} else {
		pointManager.SetHistory(history)
	}
	dashboards, err := dashboard.Open(data)
	if err != nil {
		slog.Error("failed to open the dashboards", "err", err)
		os.Exit(1)
	}

	var queues registry.QueueStorage // nil: queue nodes report an error
	queueStore, err := queue.Open(data)
	if err != nil {
		slog.Error("queue nodes cannot store messages", "err", err)
	} else {
		queues = queueStore
	}

	var leader atomic.Pointer[fleet.Agent] // once there is one
	var tracer *tracing.Tracer             // nil: no traces
	if config.Tracing.Endpoint != "" {
		if tracer, err = tracing.New(config.Tracing.options(here)); err != nil {
			slog.Error("failed to set up tracing", "err", err)
			os.Exit(1)
		}
		slog.Info("traces of messages go to a collector", "endpoint", config.Tracing.Endpoint, "sample", config.Tracing.Sample)
	}
	flowEngine := engine.NewFlowEngine(engine.EngineConfig{
		Tracer:              tracer,
		Leads:               func() bool { a := leader.Load(); return a == nil || a.Leads() },
		Queues:              queues,
		Points:              pointManager,
		Notices:             noticeManager,
		MessageBufferSize:   config.MaxMessages,
		MaxInflightPerFlow:  config.MaxInflight,
		DefaultTimeout:      30 * time.Second,
		ContextStores:       contextStores,
		DefaultContextStore: defaultContextStore,
	}, nodeRegistry)
	slog.Info("context stores", "stores", flowEngine.ContextStoreNames(), "default", defaultContextStore)
	flowEngine.SetFlowStore(flowStore)
	flowEngine.SetSubflowStore(subflowStore)
	parameterStore, err := state.OpenParameters(data, flowStore.Credentials())
	if err != nil {
		slog.Error("failed to open the parameters", "err", err)
		os.Exit(1)
	}
	set, _ := parameterStore.Current()
	flowEngine.SetParameters(set)
	deployStore, err := deploys.Open(data, deploys.Options{Credentials: flowStore.Credentials(), SecretFields: nodeRegistry.SecretFields, Learn: nodeRegistry.LearnSecrets})
	if err != nil {
		// Everything else works without it.
		slog.Error("deployed states are not kept: there is no rollback, and flows start with their drafts", "err", err)
	} else {
		flowEngine.SetDeployLog(deployStore)
	}

	if err := flowEngine.Start(); err != nil {
		slog.Error("failed to start flow engine", "err", err)
		os.Exit(1)
	}
	if fleet.Held(filepath.Join(config.DataDir, dutyFile)) {
		slog.Info("this server is in a standby group; its flows wait for the hub")
		flowEngine.SetPassive(true, nil)
	}
	// Subflows first: deploying a loaded flow needs the subflows it uses.
	if err := flowEngine.LoadAllSubflows(); err != nil {
		slog.Warn("failed to load existing subflows", "err", err)
	}
	if err := flowEngine.LoadAllFlows(interruptedFlows(config.DataDir)...); err != nil {
		slog.Warn("failed to load existing flows", "err", err)
	}

	wsHub := websocket.NewHub()
	wsHub.CheckOrigin = func(r *http.Request) bool { return originAllowed(r, config.AllowedOrigins) }
	wsHandler := websocket.NewWebSocketHandler(wsHub, flowEngine, nodeRegistry)
	go wsHub.Run()

	if access.Setup != nil {
		access.Setup.done = wsHub.DisconnectAll
	}
	tlsConfig, err := serverTLS(config)
	if err != nil {
		slog.Error("failed to set up TLS", "err", err)
		os.Exit(1)
	}
	if tlsConfig != nil {
		tlsconfig.WatchServer(func() (time.Time, error) {
			cert, err := tlsConfig.GetCertificate(nil)
			if err != nil {
				return time.Time{}, err
			}
			return cert.Leaf.NotAfter, nil
		})
	}
	hub := openHub(config.DataDir, auditLog)
	rollouts := openRollouts(config.DataDir, hub, auditLog)
	standbys := openStandbys(config.DataDir, hub, auditLog)
	var agent *fleet.Agent
	server := &http.Server{
		TLSConfig: tlsConfig,
		Handler: newRouter(flowEngine, nodeRegistry, wsHandler, routerOptions{
			WebDir:              config.WebUIDir,
			Library:             state.NewLibrary(data),
			Project:             newProject(data.Project()),
			Credentials:         flowStore.Credentials(),
			Points:              pointManager,
			Notices:             noticeManager,
			History:             history,
			Dashboards:          dashboards,
			Audit:               auditLog,
			Deploys:             deployStore,
			Parameters:          parameterStore,
			AuthToken:           config.AuthToken,
			AllowedOrigins:      config.AllowedOrigins,
			RateLimitPerMinute:  config.RateLimit,
			Users:               access.Users,
			Sessions:            access.Sessions,
			AnonymousPermission: access.Anonymous,
			UsersFile:           access.UsersFile,
			Areas:               areas,
			Setup:               access.Setup,
			LocalOnly:           access.LocalOnly,
			OIDC:                oidcSignIn,
			Devices:             devices,
			Fleet:               hub,
			Log:                 logTail,
			Tracer:              tracer,
			Rollouts:            rollouts,
			RolloutApproval:     config.Fleet.Approval,
			Standbys:            standbys,
			OpenAgent: func(o fleet.AgentOptions) *fleet.Agent {
				agent = openAgent(config.DataDir, flowStore.Credentials(), o)
				leader.Store(agent)
				return agent
			},
		}),
		ReadHeaderTimeout: 10 * time.Second,
	}

	listeners, err := listen(access.Host, config.Port)
	if err != nil {
		slog.Error("server error", "err", err)
		os.Exit(1)
	}
	for _, ln := range listeners {
		go func() {
			slog.Info("server listening", "addr", ln.Addr().String(), "tls", tlsConfig != nil, "websocket", "/ws")
			serve := server.Serve
			if tlsConfig != nil {
				serve = func(ln net.Listener) error { return server.ServeTLS(ln, "", "") }
			}
			if err := serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
				slog.Error("server error", "err", err)
				os.Exit(1)
			}
		}()
	}
	logExposure(config, access)
	auditServer(auditLog, "start", map[string]any{"version": version, "variant": packs.Variant()})

	quit := make(chan os.Signal, 1)
	signal.Notify(quit, syscall.SIGINT, syscall.SIGTERM)
	<-quit

	slog.Info("shutting down")
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	if agent != nil {
		agent.Close()
	}
	if rollouts != nil {
		rollouts.Close()
	}
	if hub != nil {
		hub.Close()
	}
	if err := server.Shutdown(ctx); err != nil {
		slog.Warn("http server shutdown", "err", err)
	}
	flowEngine.Stop()
	flushCtx, flushed := context.WithTimeout(context.Background(), 5*time.Second)
	tracer.Close(flushCtx)
	flushed()
	for _, x := range extensions {
		x.Close()
	}
	if queueStore != nil {
		if err := queueStore.Close(); err != nil {
			slog.Warn("queues", "err", err)
		}
	}
	if history != nil {
		if err := history.Close(); err != nil {
			slog.Warn("history", "err", err)
		}
	}
	if deployStore != nil {
		if err := deployStore.Close(); err != nil {
			slog.Warn("deployed states", "err", err)
		}
	}
	auditServer(auditLog, "stop", nil)
	if err := auditLog.Close(); err != nil {
		slog.Warn("audit log", "err", err)
	}
	slog.Info("shutdown complete")
}

// releaseToFlows puts the limits of flows in force (FlowsConfig).
func releaseToFlows(config Config) error {
	policy := config.flowPolicy()
	if config.Flows.Files == nil {
		if err := os.MkdirAll(config.flowFilesDir(), 0o755); err != nil {
			return err
		}
	}
	if _, err := hostguard.SetPolicy(policy); err != nil {
		return err
	}
	slog.Info("released to flows", "files", policy.Files, "env", policy.Env, "commands", policy.Commands,
		"network", policy.Network, "deniedNetwork", policy.DenyNetwork, "deniedNodes", config.Flows.DenyNodes, "secrets", policy.Secrets)
	return nil
}

// startExtensions starts the configured extensions, all at once. One that
// fails is logged and left out; its nodes run as placeholders.
func startExtensions(configs []extension.Config, reg *registry.NodeRegistry) []*extension.Extension {
	started := make([]*extension.Extension, len(configs))
	var wg sync.WaitGroup
	for i, cfg := range configs {
		wg.Add(1)
		go func() {
			defer wg.Done()
			x, err := extension.Start(cfg, reg)
			if err != nil {
				slog.Error("extension is not available", "err", err)
				return
			}
			slog.Info("extension started", "extension", cfg.Name, "nodeTypes", x.Types())
			started[i] = x
		}()
	}
	wg.Wait()
	return slices.DeleteFunc(started, func(x *extension.Extension) bool { return x == nil })
}

// openFlowStore opens the flow and subflow files and the encrypted
// credential store and combines them, so secrets never land in a flow or
// subflow file.
func openFlowStore(config Config, reg *registry.NodeRegistry) (*state.CredentialFlowStore, *state.CredentialSubflowStore, error) {
	opts := state.Options{BackupKeep: config.BackupKeep, BackupMinInterval: config.BackupInterval}
	flows, err := state.NewFlowStoreWithOptions(config.DataDir, opts)
	if err != nil {
		return nil, nil, err
	}
	subflows, err := state.NewSubflowStore(config.DataDir, opts)
	if err != nil {
		return nil, nil, err
	}
	data, err := state.OpenDataDir(config.DataDir)
	if err != nil {
		return nil, nil, err
	}
	creds, generated, err := state.OpenCredentialStore(data, state.CredentialOptions{Secret: config.CredentialSecret})
	if err != nil {
		return nil, nil, err
	}
	if generated {
		slog.Warn("credentials are encrypted with a generated key stored in the data directory; " +
			"set credentialSecret (-credential-secret, GORED_CREDENTIAL_SECRET) to keep the key elsewhere")
	}
	// Once per data directory: backups and quarantined files from before
	// the credential store lose their secrets to it.
	if n, err := state.ScrubSecrets(data, creds, reg.SecretFields); err != nil {
		slog.Error("failed to move secrets out of backups; trying again at the next start", "cleaned", n, "err", err)
	} else if n > 0 {
		slog.Info("moved secrets from backups and quarantined files into the credential store", "files", n)
	}
	flowStore, subflowStore := state.NewCredentialFlowStore(flows, creds, reg.SecretFields), state.NewCredentialSubflowStore(subflows, creds, reg.SecretFields)
	flowStore.Learn, subflowStore.Learn = reg.LearnSecrets, reg.LearnSecrets
	return flowStore, subflowStore, nil
}

// setupLogging installs a leveled slog handler as the process-wide default.
// The standard log package is routed through it too, so node packages that
// still use log.Printf end up in the same stream. Every line has the name of
// the instance, if it has one. The returned Tail keeps the last lines.
func setupLogging(level, instanceName string) *logtail.Tail {
	var lvl slog.Level
	switch strings.ToLower(level) {
	case "debug":
		lvl = slog.LevelDebug
	case "warn", "warning":
		lvl = slog.LevelWarn
	case "error":
		lvl = slog.LevelError
	default:
		lvl = slog.LevelInfo
	}
	tail := logtail.New(logLines, "setupCode") // who has the code owns the server
	var always []slog.Attr
	if instanceName != "" {
		always = append(always, slog.String("instance", instanceName))
	}
	slog.SetDefault(slog.New(tail.Handler(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: lvl}), always...)))
	return tail
}

// Notifier is how the REST handlers tell connected WebSocket clients about
// flow changes. The REST API is the only write path; the WebSocket only
// carries the resulting events.
type Notifier interface {
	FlowChanged(flowID string)
	FlowDeleted(flowID string)
	SubflowsChanged()
	StandbyChanged(dto.Standby)
}

type noopNotifier struct{}

func (noopNotifier) FlowChanged(string) {}
func (noopNotifier) FlowDeleted(string) {}
func (noopNotifier) SubflowsChanged()   {}

func (noopNotifier) StandbyChanged(dto.Standby) {}

// server bundles the dependencies the REST handlers need.
type server struct {
	auth      *authenticator // nil without logins
	engine    *engine.FlowEngine
	registry  *registry.NodeRegistry
	notify    Notifier
	webDir    string
	startedAt time.Time
	// web serves the editor (the SPA fallback included).
	web http.Handler
	// adminMu serializes the writes of the Node-RED admin API, so a rev
	// check and the replace that follows see the same configuration.
	adminMu sync.Mutex
	// library is nil when the server runs without a data directory (tests).
	library *state.Library
	// project is nil likewise.
	project *history.Repo
	// credentials keeps the token of the remote repository and parked
	// secrets; nil likewise.
	credentials *state.CredentialStore
	// projectMu serializes what reads the drafts and moves the project;
	// remoteMu what talks to the remote repository, which can take long.
	projectMu, remoteMu sync.Mutex
	fetchedAt           atomic.Pointer[time.Time]
	// points and dashboards are nil likewise.
	points     *points.Manager
	notices    *notices.Manager
	history    *timeline.Store // nil: no history
	dashboards *dashboard.Store
	audit      *audit.Log     // nil: no log
	deploys    *deploys.Store // nil: deployed states are not kept
	parameters *state.ParameterStore
	// checkLogins ends the WebSocket connections of logins that changed.
	checkLogins func()
	fleet       *fleet.Hub // nil: cannot be a hub
	rollouts    *fleet.Rollouts
	// rolloutApproval says that a second person has to approve rollouts.
	rolloutApproval bool
	agent           *fleet.Agent // nil: cannot have one
	standbys        *fleet.Standbys
	// duty is the last state of dutyChanged; dutyMu orders what is told.
	duty   atomic.Pointer[fleet.Duty]
	dutyMu sync.Mutex
	// logTail has the last lines of the log; nil without.
	logTail *logtail.Tail
	tracer  *tracing.Tracer // nil: no traces
	// watched is when the hub last began to look at what (auditWatched).
	watchedMu sync.Mutex
	watched   map[string]time.Time
	// areas says which flows rights for an area are about.
	areas *adminauth.Areas
	// allowedOrigins is the origin policy, for the dashboard socket.
	allowedOrigins []string
}

// routerOptions is the part of the configuration the HTTP layer needs.
type routerOptions struct {
	WebDir             string
	Library            *state.Library
	Project            *history.Repo
	Credentials        *state.CredentialStore
	Points             *points.Manager
	Notices            *notices.Manager
	History            *timeline.Store
	Dashboards         *dashboard.Store
	Audit              *audit.Log
	Deploys            *deploys.Store
	Parameters         *state.ParameterStore
	AuthToken          string
	AllowedOrigins     []string
	RateLimitPerMinute int
	// Users, Sessions and AnonymousPermission come from adminAuth; Users
	// nil means no user logins.
	Users               *adminauth.Users
	Sessions            *adminauth.Sessions
	AnonymousPermission adminauth.Permission
	// UsersFile is where changed users are written; empty if they cannot be
	// changed here.
	UsersFile string
	// Areas are the areas of the flows; nil keeps them in memory.
	Areas *adminauth.Areas
	// Setup lets the first user be created; nil when there is protection, or
	// none is wanted.
	Setup *setup
	// LocalOnly refuses requests that did not come from this computer.
	LocalOnly bool
	// OIDC is the sign-in through a provider, if there is one.
	OIDC *oidcAuth
	// Devices are the paired devices; nil keeps them in memory.
	Devices *adminauth.Devices
	// Fleet are the servers this one is the hub of; OpenAgent connects it to
	// its own hub. Both can be nil.
	Fleet     *fleet.Hub
	OpenAgent func(fleet.AgentOptions) *fleet.Agent
	// Rollouts are those of the hub; nil if there is none.
	Rollouts        *fleet.Rollouts
	RolloutApproval bool
	// Standbys are the standby groups of the hub; nil likewise.
	Standbys *fleet.Standbys
	// Log has the last lines of the log; nil without.
	Log *logtail.Tail
	// Tracer is for the metrics; nil without traces.
	Tracer *tracing.Tracer
}

// newRouter wires every REST route, the WebSocket endpoint (when ws is not
// nil), the operational endpoints and the static WebUI with SPA fallback
// into one handler, guarded by the origin policy and the optional token.
func newRouter(e *engine.FlowEngine, reg *registry.NodeRegistry, ws *websocket.WebSocketHandler, opts routerOptions) http.Handler {
	h, _ := buildRouter(e, reg, ws, opts)
	return h
}

// buildRouter also returns the patterns of all routes, for the test that
// checks every one of them against the rights of a dashboard user.
func buildRouter(e *engine.FlowEngine, reg *registry.NodeRegistry, ws *websocket.WebSocketHandler, opts routerOptions) (http.Handler, []string) {
	var notify Notifier = noopNotifier{}
	if ws != nil {
		notify = ws
	}
	s := &server{engine: e, registry: reg, notify: notify, webDir: opts.WebDir, startedAt: time.Now(), library: opts.Library, project: opts.Project, credentials: opts.Credentials, points: opts.Points, notices: opts.Notices, history: opts.History, dashboards: opts.Dashboards, audit: opts.Audit, deploys: opts.Deploys, parameters: opts.Parameters, fleet: opts.Fleet, rollouts: opts.Rollouts, rolloutApproval: opts.RolloutApproval, standbys: opts.Standbys, logTail: opts.Log, tracer: opts.Tracer, areas: opts.Areas, allowedOrigins: opts.AllowedOrigins, web: webHandler(opts.WebDir)}
	s.checkLogins = func() {}
	if s.areas == nil {
		s.areas, _ = adminauth.OpenAreas("")
	}
	limiter := newRateLimiter(opts.RateLimitPerMinute)
	auth := newAuthenticator(opts)
	logins := newRateLimiter(opts.RateLimitPerMinute)

	s.auth = auth
	pairings := newRateLimiter(pairingRate)
	signIns := newRateLimiter(pairingRate)

	mux := http.NewServeMux()
	var patterns []string
	handle := func(pattern string, h http.HandlerFunc) {
		patterns = append(patterns, pattern)
		mux.HandleFunc(pattern, s.audited(pattern, s.permitted(pattern, h)))
	}
	handle("GET /api/health", s.handleHealth)
	handle("GET /api/ready", s.handleReady)
	handle("GET /api/active", s.handleActive)
	handle("GET /api/version", s.handleVersion)
	handle("GET /metrics", s.handleMetrics)
	handle("GET /api/flows", s.handleGetFlows)
	handle("POST /api/flows", s.handleCreateFlow)
	handle("POST /api/flows/import", limiter.limit(s.handleImportFlow))
	handle("GET /api/flows/{id}", s.handleGetFlow)
	handle("PUT /api/flows/{id}", s.handleUpdateFlow)
	handle("DELETE /api/flows/{id}", s.handleDeleteFlow)
	handle("POST /api/flows/{id}/merge", s.handleMergeFlow)
	handle("POST /api/flows/{id}/deploy", limiter.limit(s.handleDeployFlow))
	handle("POST /api/flows/{id}/undeploy", s.handleUndeployFlow)
	handle("POST /api/deploy", limiter.limit(s.handleDeployAll))
	handle("GET /api/flows/{id}/export", s.handleExportFlow)
	handle("POST /api/flows/{id}/nodes/{node}/shared", s.handleShareNode)
	handle("DELETE /api/flows/{id}/nodes/{node}/shared", s.handleUnshareNode)
	handle("POST /api/flows/{id}/nodes/{node}/explore", s.handleExplore)
	handle("GET /api/subflows", s.handleGetSubflows)
	handle("POST /api/subflows", s.handleCreateSubflow)
	handle("GET /api/subflows/{id}", s.handleGetSubflow)
	handle("PUT /api/subflows/{id}", s.handleUpdateSubflow)
	handle("POST /api/subflows/{id}/merge", s.handleMergeSubflow)
	handle("DELETE /api/subflows/{id}", s.handleDeleteSubflow)
	handle("GET /api/links", s.handleGetLinks)
	handle("GET /api/search", s.handleSearch)
	handle("GET /api/secrets", s.handleGetSecrets)
	handle("GET /api/config-nodes", s.handleGetConfigNodes)
	handle("GET /api/parameters", s.handleGetParameters)
	handle("PUT /api/parameters", s.handlePutParameters)
	handle("POST /api/parameters/apply", limiter.limit(s.handleApplyParameters))
	handle("GET /api/flows/{id}/deployed", s.handleGetDeployed)
	handle("GET /api/flows/{id}/deploys", s.handleListDeploys)
	handle("GET /api/flows/{id}/deploys/{deploy}", s.handleGetDeploy)
	handle("POST /api/flows/{id}/rollback", limiter.limit(s.handleRollback))
	handle("GET /api/flows/{id}/failed", s.handleListFailed)
	handle("DELETE /api/flows/{id}/failed", s.handleDeleteAllFailed)
	handle("POST /api/flows/{id}/failed/resend", limiter.limit(s.handleResendAllFailed))
	handle("GET /api/flows/{id}/failed/{message}", s.handleGetFailed)
	handle("DELETE /api/flows/{id}/failed/{message}", s.handleDeleteFailed)
	handle("POST /api/flows/{id}/failed/{message}/resend", s.handleResendFailed)
	handle("GET /api/nodes/inject/schedule", s.handleInjectSchedule)
	handle("GET /api/project", s.handleProjectStatus)
	handle("POST /api/project/branches", s.handleCreateBranch)
	handle("DELETE /api/project/branches/{name...}", s.handleDeleteBranch)
	handle("POST /api/project/switch", s.handleSwitchBranch)
	handle("PUT /api/project/remote", limiter.limit(s.handlePutRemote))
	handle("DELETE /api/project/remote", s.handleDeleteRemote)
	handle("POST /api/project/fetch", s.handleFetch)
	handle("POST /api/project/push", s.handlePush)
	handle("POST /api/project/merge", s.handleMerge)
	handle("GET /api/project/versions", s.handleListVersions)
	handle("POST /api/project/versions", s.handleSaveVersion)
	handle("GET /api/project/versions/{version}", s.handleGetVersion)
	handle("POST /api/project/restore", s.handleRestoreVersion)
	handle("GET /api/library/{kind}", s.handleListLibrary)
	handle("GET /api/library/{kind}/{path...}", s.handleGetLibraryItem)
	handle("PUT /api/library/{kind}/{path...}", s.handlePutLibraryItem)
	handle("DELETE /api/library/{kind}/{path...}", s.handleDeleteLibraryItem)
	handle("GET /api/points", s.handleListPoints)
	handle("POST /api/points", s.handleCreatePoint)
	handle("GET /api/points/{path...}", s.handleGetPoint)
	handle("PUT /api/points/{path...}", s.handlePutPoint)
	handle("DELETE /api/points/{path...}", s.handleDeletePoint)
	handle("GET /api/point-history/{path...}", s.handlePointHistory)
	handle("GET /api/dashboards/{id}/history", s.handleDashboardHistory)
	handle("GET /api/dashboards", s.handleListDashboards)
	handle("GET /api/point-usage", s.handlePointUsage)
	handle("POST /api/dashboards", s.handleCreateDashboard)
	handle("POST /api/dashboards/import", limiter.limit(s.handleImportDashboard))
	handle("GET /api/dashboards/{id}", s.handleGetDashboard)
	handle("PUT /api/dashboards/{id}", s.handlePublishDashboard)
	handle("DELETE /api/dashboards/{id}", s.handleDeleteDashboard)
	handle("GET /api/dashboards/{id}/export", s.handleExportDashboard)
	handle("GET /api/dashboards/{id}/live", s.handleLive)
	handle("POST /api/dashboards/{id}/commands", s.handleCommand)
	handle("POST /api/dashboards/{id}/answers", s.handleAnswer)
	handle("GET /api/dashboards/{id}/image", s.handleDashboardImage)
	handle("GET /api/point-image/{path...}", s.handlePointImage)
	handle("GET /api/dashboards/{id}/commands", s.handleCommandLog)
	handle("POST /api/dashboards/{id}/tiles", s.handleAddTile)
	handle("DELETE /api/dashboards/{id}/tiles/{tile}", s.handleRemoveTile)
	handle("GET /api/nodes", s.handleGetNodes)
	handle("GET /api/nodes/{type}", s.handleGetNode)
	// Node-RED's admin API (adminapi.go, contextapi.go).
	handle("GET /flows", s.handleAdminGetFlows)
	handle("POST /flows", limiter.limit(s.handleAdminPostFlows))
	handle("GET /flow/{id}", s.handleAdminGetFlow)
	handle("POST /flow", limiter.limit(s.handleAdminAddFlow))
	handle("PUT /flow/{id}", limiter.limit(s.handleAdminPutFlow))
	handle("DELETE /flow/{id}", s.handleAdminDeleteFlow)
	handle("GET /nodes", s.handleAdminGetNodes)
	handle("GET /nodes/{module}", s.handleAdminGetModule)
	handle("GET /nodes/{module}/{set}", s.handleAdminGetModule)
	handle("POST /nodes", s.handleAdminNodesNotSupported)
	handle("PUT /nodes/{module}", s.handleAdminNodesNotSupported)
	handle("PUT /nodes/{module}/{set}", s.handleAdminNodesNotSupported)
	handle("DELETE /nodes/{module}", s.handleAdminNodesNotSupported)
	handle("GET /settings", s.handleAdminSettings)
	handle("GET /context/global", s.handleAdminGetContext)
	handle("GET /context/global/{key}", s.handleAdminGetContext)
	handle("DELETE /context/global/{key}", s.handleAdminDeleteContext)
	handle("GET /context/{scope}/{id}", s.handleAdminGetContext)
	handle("GET /context/{scope}/{id}/{key}", s.handleAdminGetContext)
	handle("DELETE /context/{scope}/{id}/{key}", s.handleAdminDeleteContext)
	handle("GET /api/me", s.handleMe)
	handle("POST /api/me/password", logins.limit(s.handleChangePassword))
	handle("GET /api/users", s.handleListUsers)
	handle("POST /api/users", s.handleCreateUser)
	handle("PUT /api/users/{name}", s.handleUpdateUser)
	handle("DELETE /api/users/{name}", s.handleDeleteUser)
	handle("GET /api/areas", s.handleListAreas)
	handle("PUT /api/areas/{id}", s.handleSetArea)
	handle("GET /api/audit", s.handleAudit)
	handle("GET /api/audit/export", s.handleAuditExport)
	handle("GET /api/fleet", s.handleGetFleet)
	handle("POST /api/fleet/invitations", s.handleInvite)
	handle("DELETE /api/fleet/servers/{id}", s.handleRemoveServer)
	handle("POST "+fleet.JoinPath, newRateLimiter(joinRate).limit(s.handleFleetJoin))
	handle("GET "+fleet.ConnectPath, s.handleFleetConnect)
	handle("GET "+fleet.ContentPath, s.handleRolloutContent)
	handle("GET /api/fleet/rollouts", s.handleListRollouts)
	handle("POST /api/fleet/rollouts", s.handleCreateRollout)
	handle("POST /api/fleet/rollouts/{id}/{action}", s.handleRolloutAction)
	handle("GET /api/fleet/standby", s.handleListStandbys)
	handle("POST /api/fleet/standby", s.handleCreateStandby)
	handle("POST /api/fleet/standby/{id}/active", s.handleSwitchStandby)
	handle("DELETE /api/fleet/standby/{id}", s.handleDeleteStandby)
	handle("GET /api/standby", s.handleGetStandby)
	handle("GET /api/hub", s.handleGetHub)
	handle("PUT /api/hub", limiter.limit(s.handlePutHub))
	handle("DELETE /api/hub", s.handleDeleteHub)
	handle("PUT /api/hub/access", s.handleHubAccess)
	handle("GET /api/fleet/servers/{id}/watch", s.handleFleetWatch)
	handle("GET /api/devices", s.handleListDevices)
	handle("POST /api/devices", s.handleApproveDevice)
	handle("PUT /api/devices/{id}", s.handleUpdateDevice)
	handle("DELETE /api/devices/{id}", s.handleRevokeDevice)
	handle("POST /auth/device", pairings.limit(s.handleBeginPairing))
	handle("POST /auth/device/token", pairings.limit(s.handleCollectPairing))
	handle("GET /auth/login", auth.handleLogin)
	handle("GET /auth/setup", auth.handleGetSetup)
	handle("POST /auth/setup", newRateLimiter(setupRate).limit(auth.handleSetup))
	handle("POST /auth/token", logins.limit(auth.handleToken))
	handle("POST /auth/revoke", auth.handleRevoke)
	handle("GET "+oidcLoginPath, signIns.limit(auth.viaOIDC((*oidcAuth).handleLogin)))
	handle("GET "+oidcCallbackPath, signIns.limit(auth.viaOIDC((*oidcAuth).handleCallback)))
	handle("POST "+oidcTokenPath, auth.viaOIDC((*oidcAuth).handleToken))
	if ws != nil {
		ws.GetHub().StillAllowed = s.sameLogin
		s.checkLogins = ws.GetHub().CheckLogins
		ws.Inject = s.inject
		handle("GET /ws", ws.ServeWebSocket)
	}
	if opts.OpenAgent != nil {
		s.agent = opts.OpenAgent(fleet.AgentOptions{Status: s.fleetStatus, Source: s.fleetSource, Installer: installer{s}, OnRollout: s.auditRollout, Switch: dutySwitch{e}, OnDuty: s.dutyChanged})
	}
	// Not the page of the editor: a client would take it for success.
	mux.HandleFunc("/api/", func(w http.ResponseWriter, _ *http.Request) { writeError(w, http.StatusNotFound, "not found") })
	mux.Handle("/", s.web)
	guarded := corsMiddleware(opts.AllowedOrigins, auth.middleware(mux))
	if opts.LocalOnly {
		guarded = auth.localOnly(guarded)
	}
	return guarded, patterns
}

// webHandler serves the editor: from dir when one is configured (-web-dir,
// for development), otherwise from the build embedded in the binary. A
// binary built without the editor gets a hint page instead of a blank one.
func webHandler(dir string) http.Handler {
	if dir != "" {
		return spaHandler(os.DirFS(dir))
	}
	fsys, ok := webui.Dist()
	if !ok {
		return editorNotBuiltHandler()
	}
	return spaHandler(fsys)
}

// spaHandler serves the built WebUI from fsys. Existing files are served
// as-is; any other extension-less path falls back to index.html so
// client-side routes survive a reload. Missing files with an extension are
// a plain 404. Dashboards (/d/...) are a page of their own,
// dashboard.html.
func spaHandler(fsys fs.FS) http.Handler {
	files := http.FileServer(http.FS(fsys))

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		clean := path.Clean("/" + r.URL.Path)
		name := strings.TrimPrefix(clean, "/")
		if name == "" {
			name = "."
		}

		if info, err := fs.Stat(fsys, name); err == nil && !info.IsDir() {
			files.ServeHTTP(w, r)
			return
		}
		if path.Ext(clean) != "" {
			http.NotFound(w, r)
			return
		}

		page := "index.html"
		if clean == "/d" || strings.HasPrefix(clean, "/d/") {
			page = "dashboard.html"
			// A custom tile runs in a frame whose content is part of the page
			// (srcdoc). It must not lead that frame to another address, which
			// would carry values out.
			w.Header().Set("Content-Security-Policy", "frame-src 'none'; object-src 'none'; base-uri 'self'")
		}
		f, err := fsys.Open(page)
		if err != nil {
			http.NotFound(w, r)
			return
		}
		defer f.Close()
		info, err := f.Stat()
		if err != nil {
			http.NotFound(w, r)
			return
		}
		content, ok := f.(io.ReadSeeker)
		if !ok {
			http.NotFound(w, r)
			return
		}
		// ServeContent (not ServeFile) so the response does not depend on
		// the request path at all: no "/index.html" redirect and no
		// rejection of paths containing "..".
		w.Header().Set("Cache-Control", "no-cache")
		http.ServeContent(w, r, page, info.ModTime(), content)
	})
}

// editorNotBuiltHandler explains how to get the editor when this binary
// was compiled without a frontend build.
func editorNotBuiltHandler() http.Handler {
	const page = `<!doctype html><html lang="en"><head><meta charset="utf-8"><title>Go-RED</title>
<style>body{font:15px/1.5 system-ui,sans-serif;max-width:40rem;margin:4rem auto;padding:0 1rem;color:#1f2933}code{background:#f0f4f8;padding:.1em .3em;border-radius:3px}</style></head>
<body><h1>Go-RED is running, but this binary carries no editor</h1>
<p>The API is up (<code>/api/health</code>). To get the editor: use a release binary or the Docker image, or run
<code>npm run build</code> in <code>web/</code> before <code>go build</code> so the build is embedded, or start the server with
<code>-web-dir</code> pointing at a built editor.</p></body></html>`
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if path.Ext(r.URL.Path) != "" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-cache")
		w.WriteHeader(http.StatusServiceUnavailable)
		_, _ = w.Write([]byte(page))
	})
}

// sanitizeString strips null bytes and caps the length of user-supplied
// strings before they are stored or echoed back to a client.
func sanitizeString(s string) string {
	s = strings.ReplaceAll(s, "\x00", "")
	if len(s) > 10000 {
		s = s[:10000]
	}
	return s
}

func writeJSON(w http.ResponseWriter, status int, v interface{}) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(v); err != nil {
		slog.Warn("failed to write response", "err", err)
	}
}

// writeError sends a JSON error body with the given status.
func writeError(w http.ResponseWriter, status int, message string) {
	writeJSON(w, status, dto.ErrorResponse{Error: message})
}

// statusForError maps engine errors to HTTP status codes.
func statusForError(err error) int {
	switch {
	case errors.Is(err, engine.ErrFlowNotFound), errors.Is(err, engine.ErrSubflowNotFound),
		errors.Is(err, engine.ErrNodeNotFound), errors.Is(err, engine.ErrNoFailedMessage):
		return http.StatusNotFound
	case errors.Is(err, engine.ErrFlowExists), errors.Is(err, engine.ErrSubflowExists),
		errors.Is(err, engine.ErrSubflowInUse):
		return http.StatusConflict
	case errors.Is(err, engine.ErrFlowNotDeployed), errors.Is(err, engine.ErrConflict),
		errors.Is(err, engine.ErrNodeInUse), errors.Is(err, engine.ErrNodeExists),
		errors.Is(err, engine.ErrFailedUnderWay), errors.Is(err, engine.ErrPassive):
		return http.StatusConflict
	case errors.Is(err, engine.ErrInvalidFlowID), errors.Is(err, engine.ErrUnknownContextStore):
		return http.StatusBadRequest
	case errors.Is(err, engine.ErrInvalidFlow), errors.Is(err, engine.ErrNodeInit),
		errors.Is(err, engine.ErrInvalidSubflow):
		return http.StatusUnprocessableEntity
	case errors.Is(err, engine.ErrExplore):
		return http.StatusBadGateway
	case errors.Is(err, registry.ErrFlowFull), errors.Is(err, registry.ErrNoQueues):
		return http.StatusServiceUnavailable
	default:
		return http.StatusInternalServerError
	}
}

// writeEngineError turns an engine error into a response. Errors the engine
// classifies (see engine's sentinel errors) are user-facing and returned as
// they are; anything else is logged in full and answered generically so
// internal details never reach a client.
func writeEngineError(w http.ResponseWriter, err error) {
	status := statusForError(err)
	if status == http.StatusInternalServerError {
		slog.Error("request failed", "err", err)
		writeError(w, status, "internal error")
		return
	}
	writeError(w, status, err.Error())
}

// decodeJSON reads a size-capped JSON request body into v.
func decodeJSON(w http.ResponseWriter, r *http.Request, v interface{}) error {
	r.Body = http.MaxBytesReader(w, r.Body, maxBodyBytes)
	return json.NewDecoder(r.Body).Decode(v)
}

func (s *server) handleHealth(w http.ResponseWriter, r *http.Request) {
	flows := s.engine.GetAllFlows()
	deployed := 0
	for _, flow := range flows {
		if s.engine.IsDeployed(flow.ID) {
			deployed++
		}
	}
	writeJSON(w, http.StatusOK, map[string]interface{}{
		"status":        "ok",
		"version":       version,
		"flows":         len(flows),
		"deployed":      deployed,
		"uptimeSeconds": int(time.Since(s.startedAt).Seconds()),
	})
}

func (s *server) handleGetFlows(w http.ResponseWriter, r *http.Request) {
	flows := s.engine.GetAllFlows()
	response := make([]dto.FlowSummary, len(flows))
	for i, flow := range flows {
		response[i] = dto.ToWireSummary(flow)
	}
	writeJSON(w, http.StatusOK, response)
}

func (s *server) handleCreateFlow(w http.ResponseWriter, r *http.Request) {
	var request dto.FlowCreateRequest
	if err := decodeJSON(w, r, &request); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	request.Name = strings.TrimSpace(sanitizeString(request.Name))
	request.Description = sanitizeString(request.Description)
	if request.Name == "" {
		writeError(w, http.StatusBadRequest, "name is required")
		return
	}

	if request.ID == "" {
		request.ID = "flow-" + uuid.New().String()
	}
	develop := permissionOf(r).Develop()
	area := s.areas.Of(request.ID)
	if area == "" {
		if area = request.Area; area == "" && !develop.All {
			area = develop.Areas[0]
		}
	}
	if area != "" && !adminauth.ValidArea(area) {
		writeError(w, http.StatusBadRequest, "an area has 1 to 64 letters, digits, dashes and underscores")
		return
	}
	if !develop.Covers(area) {
		s.deny(w, r)
		return
	}
	flow, err := s.engine.CreateFlow(request.ID, request.Name, request.Description)
	if err != nil {
		writeEngineError(w, err)
		return
	}
	if err := s.areas.Set(flow.ID, area); err != nil {
		writeEngineError(w, errors.Join(err, s.engine.DeleteFlow(flow.ID)))
		return
	}
	if area != "" {
		noteOf(r).detail("area", area)
	}
	noteOf(r).about(flow.ID, flow.Name)
	s.notify.FlowChanged(flow.ID)
	writeJSON(w, http.StatusCreated, dto.ToWire(flow))
}

func (s *server) handleGetFlow(w http.ResponseWriter, r *http.Request) {
	flow, err := s.engine.GetFlow(r.PathValue("id"))
	if err != nil {
		writeEngineError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, dto.ToWire(flow))
}

func (s *server) handleUpdateFlow(w http.ResponseWriter, r *http.Request) {
	var request dto.FlowUpdateRequest
	if err := decodeJSON(w, r, &request); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	if request.Name != nil {
		sanitized := sanitizeString(*request.Name)
		request.Name = &sanitized
	}
	if request.Description != nil {
		sanitized := sanitizeString(*request.Description)
		request.Description = &sanitized
	}
	for id, node := range request.Nodes {
		node.Type = sanitizeString(node.Type)
		node.Name = sanitizeString(node.Name)
		node.Description = sanitizeString(node.Description)
		request.Nodes[id] = node
	}
	for id, g := range request.Groups {
		g.Name = sanitizeString(g.Name)
		request.Groups[id] = g
	}

	flowID := r.PathValue("id")
	if !request.OnlyOrder() && !s.mayDevelop(permissionOf(r), flowID) {
		s.deny(w, r)
		return
	}
	if request.OnlyOrder() {
		// Moving a tab is no edit: no new revision, no undeployed change.
		noteOf(r).nothing = true
		if err := s.engine.SetFlowOrder(flowID, *request.Order); err != nil {
			writeEngineError(w, err)
			return
		}
		flow, err := s.engine.GetFlow(flowID)
		if err != nil {
			writeEngineError(w, err)
			return
		}
		s.notify.FlowChanged(flow.ID)
		writeJSON(w, http.StatusOK, dto.ToWire(flow))
		return
	}
	flow, err := s.engine.UpdateFlow(flowID, func(f *engine.Flow) error {
		if request.BaseRevision != nil && *request.BaseRevision != f.Revision() {
			return engine.ErrConflict
		}
		before := f.Clone()
		request.ApplyTo(f)
		noteOf(r).flowChange(before, f)
		return nil
	})
	if err != nil {
		writeEngineError(w, err)
		return
	}
	s.notify.FlowChanged(flow.ID)
	writeJSON(w, http.StatusOK, dto.ToWire(flow))
}

func (s *server) handleDeleteFlow(w http.ResponseWriter, r *http.Request) {
	flowID := r.PathValue("id")
	if flow, err := s.engine.GetFlow(flowID); err == nil && flow.Status != engine.FlowStatusInactive && !s.mayDeploy(permissionOf(r), flowID) {
		s.deny(w, r) // it would stop
		return
	}
	if err := s.engine.DeleteFlow(flowID); err != nil {
		writeEngineError(w, err)
		return
	}
	if err := s.areas.Set(flowID, ""); err != nil {
		slog.Error("the area of a deleted flow is still there", "flow", flowID, "err", err)
	}
	s.notify.FlowDeleted(flowID)
	writeJSON(w, http.StatusOK, map[string]interface{}{"status": "deleted", "flowId": flowID})
}

func (s *server) handleDeployFlow(w http.ResponseWriter, r *http.Request) {
	flowID := r.PathValue("id")
	// Deploy and undeploy results reach clients as engine runtime events
	// (flow:status); no REST-side notification needed.
	mode, err := engine.ParseDeployMode(r.URL.Query().Get("mode"))
	if err != nil {
		writeEngineError(w, err)
		return
	}
	noteOf(r).detail("mode", string(mode))
	if err := s.engine.DeployFlowMode(flowID, mode, deployedBy(r), engine.AtRevision(r.URL.Query().Get("revision"))); err != nil {
		writeEngineError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, s.deployResponse(flowID, dto.FlowStatusRunning))
}

// handleDeployAll deploys every flow meant to run, or only the changed
// ones (POST /api/deploy).
func (s *server) handleDeployAll(w http.ResponseWriter, r *http.Request) {
	var request dto.DeployRequest
	if err := decodeJSON(w, r, &request); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	var results []engine.DeployResult
	p := permissionOf(r)
	theirs := engine.OnlyFlows(func(flowID string) bool { return s.mayDeploy(p, flowID) })
	switch request.Mode {
	case "full":
		results = s.engine.DeployFlows(false, engine.DeployFull, deployedBy(r), theirs)
	case "flows":
		results = s.engine.DeployFlows(true, engine.DeployFull, deployedBy(r), theirs)
	case "nodes":
		results = s.engine.DeployFlows(true, engine.DeployNodes, deployedBy(r), theirs)
	default:
		writeError(w, http.StatusBadRequest, "mode must be full, flows or nodes")
		return
	}
	noteOf(r).detail("mode", request.Mode)
	writeJSON(w, http.StatusOK, dto.DeployAllResponse{Mode: request.Mode, Results: s.deployResults(r, results)})
}

// deployResults converts the results of a deploy of several flows, and notes
// them.
func (s *server) deployResults(r *http.Request, results []engine.DeployResult) []dto.DeployResponse {
	note, failed := noteOf(r), []string{}
	out := make([]dto.DeployResponse, 0, len(results))
	for _, result := range results {
		if result.Err == nil {
			out = append(out, s.deployResponse(result.FlowID, dto.FlowStatusRunning))
			continue
		}
		failed = append(failed, result.FlowID)
		// A failed deploy of modified nodes leaves the flow running.
		entry := s.deployResponse(result.FlowID, "")
		entry.Message = "internal error"
		if statusForError(result.Err) != http.StatusInternalServerError {
			entry.Message = result.Err.Error()
		} else {
			slog.Error("deploy failed", "flow", result.FlowID, "err", result.Err)
		}
		out = append(out, entry)
	}
	note.detail("deployed", len(results)-len(failed))
	if len(failed) > 0 {
		note.detail("failed", failed)
	}
	return out
}

func (s *server) handleUndeployFlow(w http.ResponseWriter, r *http.Request) {
	flowID := r.PathValue("id")
	if err := s.engine.Undeploy(flowID); err != nil {
		writeEngineError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, s.deployResponse(flowID, dto.FlowStatusDraft))
}

// deployResponse builds the response of deploy/undeploy from the flow's
// current timestamps; an empty status means the flow's current one.
func (s *server) deployResponse(flowID string, status dto.FlowStatus) dto.DeployResponse {
	resp := dto.DeployResponse{FlowID: flowID, Status: status}
	if flow, err := s.engine.GetFlow(flowID); err == nil {
		summary := dto.ToWireSummary(flow)
		resp.UpdatedAt = summary.UpdatedAt
		resp.DeployedAt = summary.DeployedAt
		if status == "" {
			resp.Status = summary.Status
		}
	}
	return resp
}

func (s *server) handleGetNodes(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.registry.GetAllNodes())
}

func (s *server) handleGetNode(w http.ResponseWriter, r *http.Request) {
	metadata, err := s.registry.GetMetadata(r.PathValue("type"))
	if err != nil {
		writeError(w, http.StatusNotFound, "node type not found")
		return
	}
	writeJSON(w, http.StatusOK, metadata)
}

func (s *server) handleExportFlow(w http.ResponseWriter, r *http.Request) {
	flowID := r.PathValue("id")
	// Exports never carry secrets (Node-RED's do not either).
	flow, err := s.engine.ExportFlow(flowID)
	if err != nil {
		writeEngineError(w, err)
		return
	}

	if r.URL.Query().Get("format") == "node-red" {
		w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=flow-%s.node-red.json", flowID))
		used := s.engine.SubflowsUsedBy(flow.Nodes)
		writeJSON(w, http.StatusOK, nodered.Export(flow, used, s.engine.SharedUsedBy(flow, used)))
		return
	}

	// The export carries the schema version so an import by a later build
	// can run the same migrations as a flow file.
	// The subflows and shared config nodes the flow uses travel with it.
	used := s.engine.SubflowsUsedBy(flow.Nodes)
	subflows := make([]dto.Subflow, len(used))
	groups := []map[string]*engine.Node{flow.Nodes}
	for i, sf := range used {
		subflows[i] = dto.SubflowToWire(sf)
		groups = append(groups, sf.Nodes)
	}
	var shared []dto.Node
	for _, n := range s.engine.SharedUsedBy(flow, used) {
		shared = append(shared, dto.NodeToWire(n))
	}
	w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=flow-%s.json", flowID))
	writeJSON(w, http.StatusOK, struct {
		SchemaVersion int `json:"schemaVersion"`
		goREDExport
	}{state.CurrentSchemaVersion(), goREDExport{Flow: dto.ToWire(flow), Subflows: subflows, SharedNodes: shared, Points: s.pointDefinitions(pointsOfNodes(groups...))}})
}

// goREDExport is the body of a Go-RED export (besides schemaVersion): the
// flow, the subflows and shared config nodes it uses and their data points.
type goREDExport struct {
	dto.Flow
	Subflows []dto.Subflow `json:"subflows,omitempty"`
	// SharedNodes are the shared config nodes, without secrets.
	SharedNodes []dto.Node `json:"sharedNodes,omitempty"`
	// Points are the definitions of the data points the nodes use.
	Points []dto.PointDefinition `json:"points,omitempty"`
}

func (s *server) handleImportFlow(w http.ResponseWriter, r *http.Request) {
	// The body is either a canonical wire Flow (the shape produced by
	// GET /api/flows/{id}/export) or a Node-RED export: a JSON array of
	// nodes with "wires", which may hold several tabs. An OpenAPI document
	// (JSON or YAML) becomes a flow with its endpoints.
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxBodyBytes))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	if nodered.IsExport(body) {
		result, err := nodered.Import(body)
		s.importFlows(w, "node-red", result, err)
		return
	}
	if doc, ok := openAPIDocument(body); ok {
		result, err := flowOfOpenAPI(doc)
		s.importFlows(w, "openapi", result, err)
		return
	}
	if env, ok := nodered.ParseEnvelope(body); ok {
		// A Node-RED export with its flows_cred.json.
		result, err := nodered.ImportEnvelope(env)
		s.importFlows(w, "node-red", result, err)
		return
	}

	var export goREDExport
	if err := decodeGoREDExport(body, &export); err != nil {
		if errors.Is(err, state.ErrSchemaVersionTooNew) {
			writeError(w, http.StatusBadRequest, "the flow was exported by a newer Go-RED")
			return
		}
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}

	importData := export.Flow
	importData.Name = strings.TrimSpace(sanitizeString(importData.Name))
	importData.Description = sanitizeString(importData.Description)
	if importData.Name == "" {
		writeError(w, http.StatusBadRequest, "flow name is required")
		return
	}

	// Imported flows always get a fresh ID so they never collide with an
	// existing flow; the original ID is echoed back for reference.
	originalID := importData.ID
	flow := engine.NewFlow(uuid.New().String(), importData.Name)
	dto.PopulateFromWire(flow, importData)
	s.sanitizeNodes(flow)

	subflows := make([]*engine.Subflow, len(export.Subflows))
	for i, sf := range export.Subflows {
		subflows[i] = dto.SubflowFromWire(sf)
	}
	sharedNodes := map[string]*engine.Node{}
	for _, n := range export.SharedNodes {
		if n.ID != "" {
			sharedNodes[n.ID] = dto.NodeFromWire(n.ID, n)
		}
	}
	shared, warnings, err := s.importShared(sharedNodes, []*engine.Flow{flow}, subflows)
	if err != nil {
		writeEngineError(w, err)
		return
	}
	importedSubflows, err := s.importSubflows(subflows, []*engine.Flow{flow})
	if err != nil {
		writeEngineError(w, err)
		return
	}

	if err := s.engine.AddFlow(flow); err != nil {
		writeEngineError(w, err)
		return
	}
	s.notify.FlowChanged(flow.ID)

	// The flow is in already, so points that are not valid only warn.
	if warnings == nil {
		warnings = []string{}
	}
	created, kept, err := s.importPoints(export.Points)
	if err != nil {
		slog.Warn("data points of an imported flow refused", "flow", flow.ID, "err", err)
		warnings = append(warnings, "the settings of the data points could not be imported")
		created, kept = []string{}, []string{}
	}

	writeJSON(w, http.StatusCreated, map[string]interface{}{
		"points":     map[string]any{"created": created, "kept": kept},
		"status":     "imported",
		"format":     "go-red",
		"flowId":     flow.ID,
		"originalId": originalID,
		"name":       flow.Name,
		"flows":      []map[string]interface{}{{"flowId": flow.ID, "originalId": originalID, "name": flow.Name}},
		"subflows":   importedSubflows,
		"shared":     shared,
		"warnings":   warnings,
		"message":    "Flow imported successfully",
	})
}

// decodeGoREDExport decodes a Go-RED export into out after upgrading it to
// the current schema version (state.Migrate); exports without a
// schemaVersion predate it and run the whole chain. The subflows in the
// export run the same chain from the export's version.
func decodeGoREDExport(body []byte, out *goREDExport) error {
	var raw map[string]any
	if err := json.Unmarshal(body, &raw); err != nil {
		return err
	}
	version := raw["schemaVersion"]
	if err := state.Migrate(raw); err != nil {
		return err
	}
	delete(raw, "schemaVersion")
	subflows, _ := raw["subflows"].([]any)
	for _, item := range subflows {
		sf, ok := item.(map[string]any)
		if !ok {
			return errors.New("subflow is not an object")
		}
		sf["schemaVersion"] = version
		if err := state.Migrate(sf); err != nil {
			return err
		}
		delete(sf, "schemaVersion")
	}
	upgraded, err := json.Marshal(raw)
	if err != nil {
		return err
	}
	return json.Unmarshal(upgraded, out)
}

// importFlows adds the flows made of a file of another format, such as every
// tab of a Node-RED export.
func (s *server) importFlows(w http.ResponseWriter, format string, result *nodered.ImportResult, err error) {
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if len(result.Flows) == 0 && len(result.Subflows) == 0 && len(result.Shared) == 0 {
		writeError(w, http.StatusBadRequest, "the export contains no flows")
		return
	}

	// Tab IDs are not valid flow IDs (they contain dots): every flow gets a
	// new ID, and links across flows follow.
	originalIDs := make([]string, len(result.Flows))
	rename := make(map[string]string, len(result.Flows))
	for i, flow := range result.Flows {
		originalIDs[i] = flow.ID
		rename[flow.ID] = uuid.New().String()
		flow.ID = rename[originalIDs[i]]
	}
	for _, flow := range result.Flows {
		nodered.RenameLinkFlows(flow.Nodes, rename)
	}
	for _, sf := range result.Subflows {
		nodered.RenameLinkFlows(sf.Nodes, rename)
	}

	shared, sharedWarnings, err := s.importShared(result.Shared, result.Flows, result.Subflows)
	if err != nil {
		writeEngineError(w, err)
		return
	}
	importedSubflows, err := s.importSubflows(result.Subflows, result.Flows)
	if err != nil {
		writeEngineError(w, err)
		return
	}

	imported := make([]map[string]interface{}, 0, len(result.Flows))
	for i, flow := range result.Flows {
		originalID := originalIDs[i]
		flow.Name = strings.TrimSpace(sanitizeString(flow.Name))
		if flow.Name == "" {
			flow.Name = "Imported flow"
		}
		flow.Description = sanitizeString(flow.Description)
		s.sanitizeNodes(flow)
		if err := s.engine.AddFlow(flow); err != nil {
			writeEngineError(w, err)
			return
		}
		s.notify.FlowChanged(flow.ID)
		imported = append(imported, map[string]interface{}{"flowId": flow.ID, "originalId": originalID, "name": flow.Name})
	}
	warnings := append(result.Warnings, sharedWarnings...)
	if warnings == nil {
		warnings = []string{}
	}
	response := map[string]interface{}{
		"status":   "imported",
		"format":   format,
		"flows":    imported,
		"subflows": importedSubflows,
		"shared":   shared,
		"warnings": warnings,
		"message":  fmt.Sprintf("%d flow(s) and %d subflow(s) imported", len(imported), len(importedSubflows)),
	}
	if len(imported) > 0 {
		response["flowId"], response["originalId"], response["name"] = imported[0]["flowId"], imported[0]["originalId"], imported[0]["name"]
	}
	writeJSON(w, http.StatusCreated, response)
}

// sanitizeNodes strips control characters from user-visible node strings.
func (s *server) sanitizeNodes(flow *engine.Flow) {
	for nodeID, node := range flow.Nodes {
		node.Type = sanitizeString(node.Type)
		node.Name = sanitizeString(node.Name)
		node.Description = sanitizeString(node.Description)
		flow.Nodes[nodeID] = node
	}
}
