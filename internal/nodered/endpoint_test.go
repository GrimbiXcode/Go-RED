package nodered

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/GrimbiXcode/Go-RED/internal/engine"
	_ "github.com/GrimbiXcode/Go-RED/internal/nodes/httpauth"
	_ "github.com/GrimbiXcode/Go-RED/internal/nodes/httpin"
	_ "github.com/GrimbiXcode/Go-RED/internal/nodes/httplistener"
	_ "github.com/GrimbiXcode/Go-RED/internal/nodes/httplogin"
	_ "github.com/GrimbiXcode/Go-RED/internal/nodes/httprequest"
	_ "github.com/GrimbiXcode/Go-RED/internal/nodes/tlsconfig"
	_ "github.com/GrimbiXcode/Go-RED/internal/nodes/websocketlistener"
)

// A flow that goes through Node-RED's format and back must not lose who may
// call its endpoints.
func TestEndpointsKeepTheirAccess(t *testing.T) {
	node := func(id, typ string, config map[string]any) *engine.Node {
		return &engine.Node{ID: id, Type: typ, Config: config}
	}
	flow := &engine.Flow{ID: "t", Name: "T", Nodes: map[string]*engine.Node{
		"hook":   node("hook", "http in", map[string]any{"method": "POST", "path": "/x", "listener": "secure", "auth": "erp", "roles": []any{"write"}, "upload": true}),
		"ws":     node("ws", "websocket in", map[string]any{"server": "sock", "output": "connections"}),
		"reply":  node("reply", "websocket out", map[string]any{"server": "sock", "to": "subject", "subject": map[string]any{"type": "msg", "path": "who"}}),
		"sock":   node("sock", "websocket-listener", map[string]any{"path": "/ws", "auth": "users"}),
		"secure": node("secure", "http-listener", map[string]any{"port": 8443.0, "tls": "cert"}),
		"cert":   node("cert", "tls-config", map[string]any{"certType": "files", "cert": "/c.pem", "key": "/k.pem"}),
		"erp":    node("erp", "http-auth", map[string]any{"method": "apikey", "keys": "__PWRD__"}),
		"users":  node("users", "http-auth", map[string]any{"method": "basic", "users": "__PWRD__"}),
	}}
	data, err := json.Marshal(Export(flow, nil, nil))
	require.NoError(t, err)
	result, err := Import(data)
	require.NoError(t, err)
	assert.Empty(t, result.Warnings)
	got := result.Flows[0].Nodes
	for id := range flow.Nodes {
		assert.Contains(t, got, id)
	}
	for _, name := range []string{"listener", "auth", "roles", "upload"} {
		assert.Equal(t, flow.Nodes["hook"].Config[name], got["hook"].Config[name], name)
	}
	assert.Equal(t, "users", got["sock"].Config["auth"])
	assert.Equal(t, "connections", got["ws"].Config["output"])
	assert.Equal(t, flow.Nodes["reply"].Config, got["reply"].Config)
	assert.Equal(t, "cert", got["secure"].Config["tls"])
	assert.Equal(t, "apikey", got["erp"].Config["method"])
}

// The same for how a request logs in and which pages it fetches.
func TestRequestsKeepTheirLogin(t *testing.T) {
	config := map[string]any{"method": "GET", "url": map[string]any{"type": "str", "value": "https://erp/x"}, "authType": "profile", "login": "erp",
		"retries": 3.0, "retryAll": true, "senderr": true, "paging": "url", "pageNext": "next", "pageItems": "data"}
	flow := &engine.Flow{ID: "t", Name: "T", Nodes: map[string]*engine.Node{"r": {ID: "r", Type: "http request", Config: config}}}
	shared := []*engine.Node{
		{ID: "erp", Type: "http-login", Config: map[string]any{"method": "oauth2", "tls": "ca"}},
		{ID: "ca", Type: "tls-config", Config: map[string]any{"certType": "files"}},
	}
	data, err := json.Marshal(Export(flow, nil, shared))
	require.NoError(t, err)
	result, err := Import(data)
	require.NoError(t, err)
	assert.Empty(t, result.Warnings)
	got := result.Flows[0].Nodes["r"].Config
	for name, want := range config {
		assert.Equal(t, want, got[name], name)
	}
	data, err = json.Marshal(result)
	require.NoError(t, err)
	assert.Contains(t, string(data), `"oauth2"`)
}
