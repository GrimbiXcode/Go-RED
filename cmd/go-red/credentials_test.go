package main

import (
	"encoding/json"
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
	"github.com/GrimbiXcode/Go-RED/internal/nodered"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
	"github.com/GrimbiXcode/Go-RED/internal/state"
)

// credentialServer runs the router on the real flow and credential stores
// in a temp data directory.
func credentialServer(t *testing.T, dataDir string) (*engine.FlowEngine, http.Handler) {
	t.Helper()
	cfg := defaultConfig()
	cfg.DataDir = dataDir
	cfg.CredentialSecret = "test-secret"
	reg := registry.GetGlobalRegistry()
	store, subflows, err := openFlowStore(cfg, reg)
	require.NoError(t, err)
	e := engine.NewFlowEngine(engine.EngineConfig{MessageBufferSize: 100, DefaultTimeout: 5 * time.Second}, reg)
	e.SetFlowStore(store)
	e.SetSubflowStore(subflows)
	require.NoError(t, e.Start())
	t.Cleanup(func() { e.Stop() })
	require.NoError(t, e.LoadAllSubflows())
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

func TestSubflowCredentialsNeverLeaveTheServer(t *testing.T) {
	dataDir := t.TempDir()
	_, h := credentialServer(t, dataDir)

	w := do(t, h, http.MethodPost, "/api/subflows", map[string]any{"id": "sf1", "name": "Broker inside"})
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var sf dto.Subflow
	decodeBody(t, w, &sf)
	sf.Nodes = map[string]dto.Node{"b": brokerNode("hunter2")}
	w = do(t, h, http.MethodPut, "/api/subflows/sf1", sf)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.NotContains(t, w.Body.String(), "hunter2", "the update response is masked")

	// The editor writes back what it read: the placeholder keeps the secret.
	decodeBody(t, w, &sf)
	assert.Equal(t, registry.SecretPlaceholder, sf.Nodes["b"].Config["password"])
	sf.Name = "Renamed"
	require.Equal(t, http.StatusOK, do(t, h, http.MethodPut, "/api/subflows/sf1", sf).Code)

	// A flow places it; exports carry the subflow without the secret.
	w = do(t, h, http.MethodPost, "/api/flows", dto.FlowCreateRequest{Name: "Uses it"})
	var created dto.Flow
	decodeBody(t, w, &created)
	url := "/api/flows/" + created.ID
	require.Equal(t, http.StatusOK, do(t, h, http.MethodPut, url, dto.FlowUpdateRequest{
		Nodes: map[string]dto.Node{"i": {ID: "i", Type: "subflow:sf1", Config: map[string]any{}}},
	}).Code)
	for _, target := range []string{"/api/subflows", "/api/subflows/sf1", url + "/export", url + "/export?format=node-red"} {
		w = do(t, h, http.MethodGet, target, nil)
		require.Equal(t, http.StatusOK, w.Code, target)
		assert.NotContains(t, w.Body.String(), "hunter2", target)
		if strings.Contains(target, "export") {
			assert.Contains(t, w.Body.String(), "Renamed", target)
			assert.NotContains(t, w.Body.String(), registry.SecretPlaceholder, target)
		}
	}

	_ = filepath.Walk(dataDir, func(path string, info os.FileInfo, err error) error {
		if err == nil && !info.IsDir() {
			raw, _ := os.ReadFile(path)
			assert.NotContains(t, string(raw), "hunter2", path)
		}
		return nil
	})

	// After a restart the secret is still set; deleting the subflow drops it.
	_, h2 := credentialServer(t, dataDir)
	w = do(t, h2, http.MethodGet, "/api/subflows/sf1", nil)
	decodeBody(t, w, &sf)
	assert.Equal(t, registry.SecretPlaceholder, sf.Nodes["b"].Config["password"], "the secret survives a restart")
	assert.Equal(t, http.StatusOK, do(t, h2, http.MethodDelete, url, nil).Code)
	assert.Equal(t, http.StatusOK, do(t, h2, http.MethodDelete, "/api/subflows/sf1", nil).Code)
	data, err := state.OpenDataDir(dataDir)
	require.NoError(t, err)
	creds, _, err := state.OpenCredentialStore(data, state.CredentialOptions{Secret: "test-secret"})
	require.NoError(t, err)
	assert.Nil(t, creds.Flow("subflow:sf1"))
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
	_, _, err := openFlowStore(cfg, registry.GetGlobalRegistry())
	assert.Error(t, err, "a wrong credentialSecret refuses to start instead of losing the secrets")
}

// TestMoreNodesKeepTheirSecrets covers the secret properties added after
// the MQTT broker: masked in REST answers, absent from exports and files.
func TestMoreNodesKeepTheirSecrets(t *testing.T) {
	nodes := map[string]dto.Node{
		"h": {ID: "h", Type: "http request", Config: map[string]interface{}{
			"url": map[string]interface{}{"type": "str", "value": "http://localhost"}, "authType": "basic", "user": "u", "password": "s3cret-http",
		}},
		"t": {ID: "t", Type: "tls-config", Config: map[string]interface{}{"certType": "files", "passphrase": "s3cret-tls"}},
		"p": {ID: "p", Type: "tls-config", Config: map[string]interface{}{"certType": "pem", "cert": "CERT", "keyPem": "s3cret-pem-key"}},
	}
	dataDir := t.TempDir()
	_, h := credentialServer(t, dataDir)
	w := do(t, h, http.MethodPost, "/api/flows", dto.FlowCreateRequest{Name: "More secrets"})
	require.Equal(t, http.StatusCreated, w.Code)
	var created dto.Flow
	decodeBody(t, w, &created)
	url := "/api/flows/" + created.ID

	w = do(t, h, http.MethodPut, url, dto.FlowUpdateRequest{Nodes: nodes})
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var got dto.Flow
	decodeBody(t, do(t, h, http.MethodGet, url, nil), &got)
	assert.Equal(t, registry.SecretPlaceholder, got.Nodes["h"].Config["password"])
	assert.Equal(t, "u", got.Nodes["h"].Config["user"], "the user name is no secret")
	assert.Equal(t, registry.SecretPlaceholder, got.Nodes["t"].Config["passphrase"])
	assert.Equal(t, registry.SecretPlaceholder, got.Nodes["p"].Config["keyPem"])
	assert.Equal(t, "CERT", got.Nodes["p"].Config["cert"], "the certificate is no secret")

	for _, target := range []string{url, url + "/export", url + "/export?format=node-red", "/api/flows"} {
		w = do(t, h, http.MethodGet, target, nil)
		require.Equal(t, http.StatusOK, w.Code, target)
		assert.NotContains(t, w.Body.String(), "s3cret", target)
	}
	_ = filepath.Walk(dataDir, func(path string, info os.FileInfo, err error) error {
		if err == nil && !info.IsDir() {
			raw, _ := os.ReadFile(path)
			assert.NotContains(t, string(raw), "s3cret", path)
		}
		return nil
	})
}

// TestImportNodeREDWithCredentials imports flows.json and flows_cred.json
// written by Node-RED 4: the MQTT broker password ends up in the
// credential store (and so in the deployed node), masked in the API.
func TestImportNodeREDWithCredentials(t *testing.T) {
	read := func(name string) json.RawMessage {
		raw, err := os.ReadFile(filepath.Join("..", "..", "internal", "nodered", "testdata", name))
		require.NoError(t, err)
		return raw
	}
	dataDir := t.TempDir()
	_, h := credentialServer(t, dataDir)
	w := do(t, h, http.MethodPost, "/api/flows/import", nodered.Envelope{
		Flows: read("nodered4-flows.json"), Credentials: read("nodered4-flows_cred.json"), CredentialSecret: "go-red-test-secret",
	})
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	assert.NotContains(t, w.Body.String(), "mqtt-pass")
	var resp struct {
		FlowID   string   `json:"flowId"`
		Warnings []string `json:"warnings"`
	}
	decodeBody(t, w, &resp)
	assert.Empty(t, resp.Warnings)

	var got dto.Flow
	decodeBody(t, do(t, h, http.MethodGet, "/api/flows/"+engine.SharedFlowID, nil), &got)
	assert.Equal(t, registry.SecretPlaceholder, got.Nodes["b0b0b0b0b0b0b0b0"].Config["password"])
	assert.Equal(t, "mqtt-user", got.Nodes["b0b0b0b0b0b0b0b0"].Config["username"])
	data, err := state.OpenDataDir(dataDir)
	require.NoError(t, err)
	creds, _, err := state.OpenCredentialStore(data, state.CredentialOptions{Secret: "test-secret"})
	require.NoError(t, err)
	assert.Equal(t, "mqtt-pass", creds.Flow(engine.SharedFlowID)["b0b0b0b0b0b0b0b0"]["password"], "the password is in the credential store")
	assert.Equal(t, "http-pass", creds.Flow(resp.FlowID)["d2d2d2d2d2d2d2d2"]["password"])

	// Without the secret: imported, without secrets, with a warning.
	w = do(t, h, http.MethodPost, "/api/flows/import", nodered.Envelope{
		Flows: read("nodered4-flows.json"), Credentials: read("nodered4-flows_cred.json"),
	})
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	decodeBody(t, w, &resp)
	require.NotEmpty(t, resp.Warnings)
	assert.Contains(t, resp.Warnings[0], "credentialSecret")
}
