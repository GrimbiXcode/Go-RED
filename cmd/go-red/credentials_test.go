package main

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/GrimbiXcode/Go-RED/internal/dto"
	"github.com/GrimbiXcode/Go-RED/internal/engine"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

// credentialServer runs the router on the real flow and credential stores
// in a temp data directory.
func credentialServer(t *testing.T, dataDir string) (*engine.FlowEngine, http.Handler) {
	t.Helper()
	cfg := defaultConfig()
	cfg.DataDir = dataDir
	cfg.CredentialSecret = "test-secret"
	reg := registry.GetGlobalRegistry()
	store, err := openFlowStore(cfg, reg)
	require.NoError(t, err)
	e := engine.NewFlowEngine(engine.EngineConfig{MessageBufferSize: 100, DefaultTimeout: 5 * time.Second}, reg)
	e.SetFlowStore(store)
	require.NoError(t, e.Start())
	t.Cleanup(func() { e.Stop() })
	require.NoError(t, e.LoadAllFlows())
	return e, newRouter(e, reg, nil, routerOptions{WebDir: t.TempDir()})
}

func brokerNode(password string) dto.Node {
	return dto.Node{ID: "b", Type: "mqtt-broker", Config: map[string]interface{}{
		"broker": "localhost", "port": 1883.0, "username": "user", "password": password,
	}}
}

func TestCredentialsNeverLeaveTheServer(t *testing.T) {
	dataDir := t.TempDir()
	_, h := credentialServer(t, dataDir)

	w := do(t, h, http.MethodPost, "/api/flows", dto.FlowCreateRequest{Name: "Secrets"})
	require.Equal(t, http.StatusCreated, w.Code)
	var created dto.Flow
	decodeBody(t, w, &created)
	url := "/api/flows/" + created.ID

	w = do(t, h, http.MethodPut, url, dto.FlowUpdateRequest{Nodes: map[string]dto.Node{"b": brokerNode("hunter2")}})
	require.Equal(t, http.StatusOK, w.Code)
	assert.NotContains(t, w.Body.String(), "hunter2", "the update response is masked")

	w = do(t, h, http.MethodGet, url, nil)
	var got dto.Flow
	decodeBody(t, w, &got)
	assert.Equal(t, registry.SecretPlaceholder, got.Nodes["b"].Config["password"])
	assert.Equal(t, "user", got.Nodes["b"].Config["username"])

	// Writing the masked node back keeps the secret.
	node := got.Nodes["b"]
	node.Name = "renamed"
	w = do(t, h, http.MethodPut, url, dto.FlowUpdateRequest{Nodes: map[string]dto.Node{"b": node}})
	require.Equal(t, http.StatusOK, w.Code)

	for _, target := range []string{url + "/export", url + "/export?format=node-red", "/api/flows"} {
		w = do(t, h, http.MethodGet, target, nil)
		require.Equal(t, http.StatusOK, w.Code, target)
		assert.NotContains(t, w.Body.String(), "hunter2", target)
		if strings.Contains(target, "export") {
			assert.NotContains(t, w.Body.String(), registry.SecretPlaceholder, target)
		}
	}

	// Nothing on disk holds the secret in the clear.
	_ = filepath.Walk(dataDir, func(path string, info os.FileInfo, err error) error {
		if err == nil && !info.IsDir() {
			raw, _ := os.ReadFile(path)
			assert.NotContains(t, string(raw), "hunter2", path)
		}
		return nil
	})

	// A restart decrypts it again: the deployed node gets the real value.
	e2, h2 := credentialServer(t, dataDir)
	exported, err := e2.ExportFlow(created.ID)
	require.NoError(t, err)
	assert.NotContains(t, exported.Nodes["b"].Config, "password")
	w = do(t, h2, http.MethodGet, url, nil)
	decodeBody(t, w, &got)
	assert.Equal(t, registry.SecretPlaceholder, got.Nodes["b"].Config["password"], "the secret is still set after a restart")
	assert.Equal(t, "renamed", got.Nodes["b"].Name)
}

func TestLoadConfigCredentialSecret(t *testing.T) {
	cfg, _, err := loadConfig(nil, envOf(map[string]string{"GORED_CREDENTIAL_SECRET": "from-env"}))
	require.NoError(t, err)
	assert.Equal(t, "from-env", cfg.CredentialSecret)
	cfg, _, err = loadConfig([]string{"-credential-secret", "from-flag"}, envOf(map[string]string{"GORED_CREDENTIAL_SECRET": "from-env"}))
	require.NoError(t, err)
	assert.Equal(t, "from-flag", cfg.CredentialSecret)
}

func TestOpenFlowStoreWrongSecret(t *testing.T) {
	dataDir := t.TempDir()
	credentialServer(t, dataDir)
	_, h := credentialServer(t, dataDir)
	w := do(t, h, http.MethodPost, "/api/flows", dto.FlowCreateRequest{Name: "x"})
	var created dto.Flow
	decodeBody(t, w, &created)
	do(t, h, http.MethodPut, "/api/flows/"+created.ID, dto.FlowUpdateRequest{Nodes: map[string]dto.Node{"b": brokerNode("pw")}})

	cfg := defaultConfig()
	cfg.DataDir = dataDir
	cfg.CredentialSecret = "another-secret"
	_, err := openFlowStore(cfg, registry.GetGlobalRegistry())
	assert.Error(t, err, "a wrong credentialSecret refuses to start instead of losing the secrets")
}
