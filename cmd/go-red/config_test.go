package main

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/GrimbiXcode/Go-RED/internal/hostguard"
	"github.com/GrimbiXcode/Go-RED/internal/instance"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/httpserver"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func envOf(values map[string]string) func(string) string {
	return func(key string) string { return values[key] }
}

func TestLoadConfigPrecedence(t *testing.T) {
	file := filepath.Join(t.TempDir(), "go-red.yaml")
	require.NoError(t, os.WriteFile(file, []byte(`
port: 9000
authToken: file-token-1234567890
allowedOrigins: [http://a.example, http://b.example]
backupInterval: 5m
rateLimit: 5
`), 0o644))

	cfg, showVersion, err := loadConfig([]string{"-config", file, "-port", "9002", "-log-level", "debug"}, envOf(map[string]string{
		"GORED_PORT":         "9001",
		"GORED_RATE_LIMIT":   "7",
		"GORED_MAX_MESSAGES": "50",
	}))
	require.NoError(t, err)
	assert.False(t, showVersion)
	assert.Equal(t, 9002, cfg.Port, "flag beats env and file")
	assert.Equal(t, 7, cfg.RateLimit, "env beats file")
	assert.Equal(t, 50, cfg.MaxMessages, "env beats default")
	assert.Equal(t, "file-token-1234567890", cfg.AuthToken, "file beats default")
	assert.Equal(t, []string{"http://a.example", "http://b.example"}, cfg.AllowedOrigins)
	assert.Equal(t, 5*time.Minute, cfg.BackupInterval)
	assert.Equal(t, "debug", cfg.LogLevel)
	assert.Equal(t, defaultConfig().DataDir, cfg.DataDir, "untouched values keep their default")

	cfg, _, err = loadConfig(nil, envOf(map[string]string{"GORED_CONFIG": file, "GORED_ALLOWED_ORIGINS": " http://c.example ,*"}))
	require.NoError(t, err)
	assert.Equal(t, 9000, cfg.Port, "GORED_CONFIG names the file")
	assert.Equal(t, []string{"http://c.example", "*"}, cfg.AllowedOrigins)

	cfg, _, err = loadConfig([]string{"-config=" + file, "-allowed-origins", "http://d.example"}, envOf(nil))
	require.NoError(t, err)
	assert.Equal(t, []string{"http://d.example"}, cfg.AllowedOrigins, "the flag replaces the file's list")

	_, showVersion, err = loadConfig([]string{"-version"}, envOf(nil))
	require.NoError(t, err)
	assert.True(t, showVersion)
}

func TestLoadConfigRejectsBadValues(t *testing.T) {
	cases := map[string]struct {
		args []string
		env  map[string]string
		yaml string
	}{
		"unknown yaml key":      {yaml: "prot: 1\n"},
		"bad env int":           {env: map[string]string{"GORED_PORT": "eighty"}},
		"bad env duration":      {env: map[string]string{"GORED_BACKUP_INTERVAL": "soon"}},
		"port out of range":     {args: []string{"-port", "70000"}},
		"short token":           {args: []string{"-auth-token", "abc"}},
		"token with slashes":    {args: []string{"-auth-token", "abc/def/ghi/jkl/mno"}},
		"origin without scheme": {args: []string{"-allowed-origins", "app.example"}},
		"origin with path":      {args: []string{"-allowed-origins", "http://app.example/api"}},
		"bad log level":         {args: []string{"-log-level", "loud"}},
		"negative backups":      {args: []string{"-backup-keep", "-1"}},
		"anonymous path":        {args: []string{"-http-allow-anonymous", "health"}},
		"old TLS":               {yaml: "httpNodes: {minTLS: \"1.0\"}\n"},
		"unknown flag":          {args: []string{"-max-workers", "3"}},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			args := tc.args
			if tc.yaml != "" {
				file := filepath.Join(t.TempDir(), "c.yaml")
				require.NoError(t, os.WriteFile(file, []byte(tc.yaml), 0o644))
				args = append([]string{"-config", file}, args...)
			}
			_, _, err := loadConfig(args, envOf(tc.env))
			assert.Error(t, err)
		})
	}
}

func TestHTTPNodesPolicy(t *testing.T) {
	assert.Empty(t, defaultConfig().HTTPNodes.policy().AllowAnonymous, "no endpoint is open by default")

	file := filepath.Join(t.TempDir(), "c.yaml")
	require.NoError(t, os.WriteFile(file, []byte("httpNodes:\n  allowAnonymous: [/health]\n  minTLS: \"1.3\"\n  maxBodyBytes: 1000\n"), 0o600))
	cfg, _, err := loadConfig([]string{"-config", file}, envOf(nil))
	require.NoError(t, err)
	assert.Equal(t, httpserver.Policy{AllowAnonymous: []string{"/health"}, MinTLS: "1.3", MaxBodyBytes: 1000}, cfg.HTTPNodes.policy())

	cfg, _, err = loadConfig([]string{"-config", file}, envOf(map[string]string{"GORED_HTTP_ALLOW_ANONYMOUS": "/a, /b/*"}))
	require.NoError(t, err)
	assert.Equal(t, []string{"/a", "/b/*"}, cfg.HTTPNodes.AllowAnonymous)
	cfg, _, err = loadConfig([]string{"-config", file, "-http-allow-anonymous", "*"}, envOf(nil))
	require.NoError(t, err)
	assert.Equal(t, []string{"*"}, cfg.HTTPNodes.AllowAnonymous)
	assert.Equal(t, "1.3", cfg.HTTPNodes.MinTLS)
}

func TestDefaultConfigIsValid(t *testing.T) {
	cfg, _, err := loadConfig(nil, envOf(nil))
	require.NoError(t, err)
	assert.Equal(t, defaultConfig(), cfg)
	assert.NoError(t, cfg.validate())
}

func TestLoadConfigContextStorage(t *testing.T) {
	file := filepath.Join(t.TempDir(), "go-red.yaml")
	require.NoError(t, os.WriteFile(file, []byte(`
contextStorage:
  default: file
  memoryOnly:
    module: memory
  file:
    module: localfilesystem
    flushInterval: 5s
contextFlushInterval: 1m
`), 0o644))
	cfg, _, err := loadConfig([]string{"-config", file}, envOf(nil))
	require.NoError(t, err)
	assert.Equal(t, map[string]ContextStoreConfig{
		"default":    {Alias: "file"},
		"memoryOnly": {Module: "memory"},
		"file":       {Module: "localfilesystem", FlushInterval: 5 * time.Second},
	}, cfg.ContextStorage)
	assert.Equal(t, time.Minute, cfg.ContextFlushInterval)

	cfg, _, err = loadConfig([]string{"-config", file, "-context-storage", "default=localfilesystem"}, envOf(nil))
	require.NoError(t, err)
	assert.Equal(t, map[string]ContextStoreConfig{"default": {Module: "localfilesystem"}}, cfg.ContextStorage, "the flag replaces the file's stores")

	cfg, _, err = loadConfig(nil, envOf(map[string]string{"GORED_CONTEXT_STORAGE": "default=memory, disk=localfilesystem", "GORED_CONTEXT_FLUSH_INTERVAL": "2s"}))
	require.NoError(t, err)
	assert.Equal(t, map[string]ContextStoreConfig{"default": {Module: "memory"}, "disk": {Module: "localfilesystem"}}, cfg.ContextStorage)
	assert.Equal(t, 2*time.Second, cfg.ContextFlushInterval)

	for _, bad := range []string{"default=redis", "a=memory,b=memory", "file=default", "default=nope", "x y=memory", "novalue"} {
		_, _, err := loadConfig([]string{"-context-storage", bad}, envOf(nil))
		assert.Error(t, err, bad)
	}
}

func TestOpenContextStores(t *testing.T) {
	cfg := defaultConfig()
	cfg.DataDir = t.TempDir()
	stores, def, err := openContextStores(cfg)
	require.NoError(t, err)
	assert.Nil(t, stores, "no configuration: the engine's single memory store")
	assert.Empty(t, def)

	cfg.ContextStorage = map[string]ContextStoreConfig{"default": {Alias: "file"}, "file": {Module: "localfilesystem"}, "mem": {Module: "memory"}}
	stores, def, err = openContextStores(cfg)
	require.NoError(t, err)
	assert.Equal(t, "default", def)
	assert.Same(t, stores["file"], stores["default"])
	assert.DirExists(t, filepath.Join(cfg.DataDir, "context", "file"))
	for _, s := range stores {
		require.NoError(t, s.Close())
	}

	cfg.ContextStorage = map[string]ContextStoreConfig{"disk": {Module: "localfilesystem"}}
	stores, def, err = openContextStores(cfg)
	require.NoError(t, err)
	assert.Equal(t, "disk", def, "a single store is the default")
	require.NoError(t, stores["disk"].Close())
}

func TestExtensionsFromConfigFile(t *testing.T) {
	load := func(yaml string) (Config, error) {
		file := filepath.Join(t.TempDir(), "c.yaml")
		require.NoError(t, os.WriteFile(file, []byte(yaml), 0o600))
		cfg, _, err := loadConfig([]string{"-config", file}, func(string) string { return "" })
		return cfg, err
	}
	cfg, err := load("extensions:\n  - name: a\n    command: [node, a.js]\n    env: {X: \"1\"}\n")
	require.NoError(t, err)
	require.Len(t, cfg.Extensions, 1)
	assert.Equal(t, []string{"node", "a.js"}, cfg.Extensions[0].Command)
	assert.Equal(t, "1", cfg.Extensions[0].Env["X"])

	_, err = load("extensions:\n  - name: a\n")
	assert.ErrorContains(t, err, "no command")
	_, err = load("extensions:\n  - {name: a, command: [x]}\n  - {name: a, command: [y]}\n")
	assert.ErrorContains(t, err, "two extensions")
}

func TestSecretFiles(t *testing.T) {
	file := filepath.Join(t.TempDir(), "go-red.yaml")
	require.NoError(t, os.WriteFile(file, []byte("authToken: 0123456789abcdef\n"), 0o600))
	cfg, _, err := loadConfig([]string{"-config", file, "-data-dir", "d"}, envOf(nil))
	require.NoError(t, err)
	assert.ElementsMatch(t, []string{
		filepath.Join("d", "credentials.json"), filepath.Join("d", ".credential-secret"),
		filepath.Join("d", ".sessions.json"), filepath.Join("d", ".devices.json"),
		filepath.Join("d", ".areas.json"), filepath.Join("d", ".fleet.json"), filepath.Join("d", ".hub.json"), filepath.Join("d", ".users.json"), filepath.Join("d", ".tls-key.pem"), file,
		filepath.Join("d", "audit.db"), filepath.Join("d", "audit.db-wal"), filepath.Join("d", "audit.db-shm"), filepath.Join("d", "deploys.db"), filepath.Join("d", "deploys.db-wal"), filepath.Join("d", "deploys.db-shm"), filepath.Join("d", "instance.json"), filepath.Join("d", "parameters.json"),
		filepath.Join("d", "certificate", "certificate.pem"), filepath.Join("d", "certificate", "certificate.pem.tmp"), filepath.Join("d", "certificate", "key.pem"), filepath.Join("d", "certificate", "key.pem.tmp"),
	}, cfg.secretFiles())
	cfg.TLS.Key = "/etc/key.pem"
	assert.Contains(t, cfg.secretFiles(), "/etc/key.pem")
}

func TestSecretsStayOutOfUsageText(t *testing.T) {
	var out bytes.Buffer
	flagOutput = &out
	t.Cleanup(func() { flagOutput = os.Stderr })
	env := envOf(map[string]string{
		"GORED_AUTH_TOKEN":        "env-auth-token-0123456789",
		"GORED_CREDENTIAL_SECRET": "env-credential-secret",
	})

	for _, args := range [][]string{{"-help"}, {"-no-such-flag"}} {
		out.Reset()
		_, _, err := loadConfig(args, env)
		require.Error(t, err)
		usage := out.String()
		assert.Contains(t, usage, "-credential-secret", "the flags are still listed")
		for _, secret := range []string{"env-auth-token", "env-credential-secret"} {
			assert.NotContains(t, usage, secret, "%v prints %s", args, secret)
		}
	}

	// The secret flags still work, and beat the environment.
	cfg, _, err := loadConfig([]string{"-auth-token", "flag-auth-token-0123456789"}, env)
	require.NoError(t, err)
	assert.Equal(t, "flag-auth-token-0123456789", cfg.AuthToken)
	assert.Equal(t, "env-credential-secret", cfg.CredentialSecret, "an unset secret flag keeps the environment's value")
}

func TestFlowLimits(t *testing.T) {
	cfg, _, err := loadConfig([]string{"-data-dir", "d"}, envOf(nil))
	require.NoError(t, err)
	assert.Equal(t, hostguard.Policy{Files: []string{filepath.Join("d", "files")}, Network: []string{"*"}}, cfg.flowPolicy(), "of this computer nothing by default")

	file := filepath.Join(t.TempDir(), "c.yaml")
	require.NoError(t, os.WriteFile(file, []byte("flows:\n  files: []\n  env: [PLANT_*]\n  commands: [uptime]\n  denyNodes: [exec]\n"), 0o600))
	cfg, _, err = loadConfig([]string{"-config", file}, envOf(map[string]string{"GORED_FLOW_ENV": "A, B", "GORED_ENABLE_EXEC": "1"}))
	require.NoError(t, err)
	assert.Empty(t, cfg.flowPolicy().Files, "an empty list releases nothing")
	assert.Equal(t, []string{"A", "B"}, cfg.Flows.Env)
	assert.Equal(t, []string{"uptime"}, cfg.Flows.Commands, "the list wins over the old switch")
	assert.Equal(t, []string{"exec"}, cfg.Flows.DenyNodes)

	cfg, _, err = loadConfig([]string{"-config", file, "-flow-files", "/a,/b", "-flow-commands", ""}, envOf(nil))
	require.NoError(t, err)
	assert.Equal(t, []string{"/a", "/b"}, cfg.flowPolicy().Files)
	assert.Empty(t, cfg.flowPolicy().Commands)
	cfg, _, err = loadConfig(nil, envOf(map[string]string{"GORED_ENABLE_EXEC": "1"}))
	require.NoError(t, err)
	assert.Equal(t, []string{"*"}, cfg.flowPolicy().Commands)

	require.NoError(t, os.WriteFile(file, []byte("flows:\n  network: []\n"), 0o600))
	cfg, _, err = loadConfig([]string{"-config", file}, envOf(nil))
	require.NoError(t, err)
	assert.Empty(t, cfg.flowPolicy().Network, "an empty list releases nothing")
	cfg, _, err = loadConfig([]string{"-config", file, "-deny-network", "10.0.0.1, 10.0.0.2"}, envOf(map[string]string{"GORED_FLOW_NETWORK": "10.0.0.0/8:502"}))
	require.NoError(t, err)
	assert.Equal(t, []string{"10.0.0.0/8:502"}, cfg.flowPolicy().Network)
	assert.Equal(t, []string{"10.0.0.1", "10.0.0.2"}, cfg.flowPolicy().DenyNetwork)
	_, _, err = loadConfig([]string{"-flow-network", "10.0.0.0/99"}, envOf(nil))
	assert.ErrorContains(t, err, "flows: network")

	_, _, err = loadConfig([]string{"-flow-env", "A=b"}, envOf(nil))
	assert.ErrorContains(t, err, "flows: env")
}

func TestTracingConfig(t *testing.T) {
	secret := filepath.Join(t.TempDir(), "headers")
	require.NoError(t, os.WriteFile(secret, []byte("Authorization=Basic YWJj==,X-Scope=plant\n"), 0o600))
	cfg, _, err := loadConfig([]string{"-tracing-sample", "0.5"}, envOf(map[string]string{"GORED_TRACING_ENDPOINT": "http://collector:4318", "GORED_TRACING_HEADERS_FILE": secret}))
	require.NoError(t, err)
	assert.Equal(t, TracingConfig{Endpoint: "http://collector:4318", Sample: 0.5, Service: "go-red", Headers: map[string]string{"Authorization": "Basic YWJj==", "X-Scope": "plant"}}, cfg.Tracing)
	assert.Contains(t, cfg.secretFiles(), secret)
	o := cfg.Tracing.options(instance.Identity{ID: "i1", Name: "Press line 1", Labels: map[string]string{"plant": "berlin"}})
	assert.Equal(t, map[string]string{"service.name": "go-red", "service.version": version, "service.instance.id": "i1", "gored.instance.name": "Press line 1", "gored.label.plant": "berlin"}, o.Resource)

	for name, env := range map[string]map[string]string{
		"endpoint": {"GORED_TRACING_ENDPOINT": "collector:4318"},
		"sample":   {"GORED_TRACING_ENDPOINT": "http://collector:4318", "GORED_TRACING_SAMPLE": "10"},
		"headers":  {"GORED_TRACING_HEADERS": "secret"},
	} {
		_, _, err := loadConfig(nil, envOf(env))
		if assert.Error(t, err, name) {
			assert.NotContains(t, err.Error(), "secret")
		}
	}
}
