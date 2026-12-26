package nodered

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/GrimbiXcode/Go-RED/internal/engine"
	_ "github.com/GrimbiXcode/Go-RED/internal/nodes/escalate"
	_ "github.com/GrimbiXcode/Go-RED/internal/nodes/httpauth"
	_ "github.com/GrimbiXcode/Go-RED/internal/nodes/httpclientnode"
	_ "github.com/GrimbiXcode/Go-RED/internal/nodes/httpin"
	_ "github.com/GrimbiXcode/Go-RED/internal/nodes/httplistener"
	_ "github.com/GrimbiXcode/Go-RED/internal/nodes/httplogin"
	_ "github.com/GrimbiXcode/Go-RED/internal/nodes/httprequest"
	_ "github.com/GrimbiXcode/Go-RED/internal/nodes/notify"
	_ "github.com/GrimbiXcode/Go-RED/internal/nodes/oncall"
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

// A shared server comes along, with its login; so do headers and what only
// Go-RED can answer with.
func TestClientsAndAnswersBothWays(t *testing.T) {
	response := map[string]any{"statusCode": 201.0, "headers": map[string]any{"X-A": "1"}, "send": "file", "folder": "public", "protection": "page",
		"file": map[string]any{"type": "msg", "path": "name"}, "cookies": []any{map[string]any{"name": "a"}}}
	flow := &engine.Flow{ID: "t", Name: "T", Nodes: map[string]*engine.Node{
		"r": {ID: "r", Type: "http request", Config: map[string]any{"method": "GET", "url": map[string]any{"type": "str", "value": "/orders"}, "client": "api"}},
		"a": {ID: "a", Type: "http response", Config: response},
	}}
	shared := []*engine.Node{
		{ID: "api", Type: "http-client", Config: map[string]any{"url": "https://erp/x", "login": "erp"}},
		{ID: "erp", Type: "http-login", Config: map[string]any{"method": "basic"}},
	}
	data, err := json.Marshal(Export(flow, nil, shared))
	require.NoError(t, err)
	result, err := Import(data)
	require.NoError(t, err)
	assert.Empty(t, result.Warnings)
	assert.Equal(t, "api", result.Flows[0].Nodes["r"].Config["client"])
	got := result.Flows[0].Nodes["a"].Config
	for name, want := range response {
		assert.Equal(t, want, got[name], name)
	}
	data, err = json.Marshal(result)
	require.NoError(t, err)
	assert.Contains(t, string(data), `"https://erp/x"`)
	assert.Contains(t, string(data), `"basic"`)
}

// The steps of an escalation name their schedule inside a list; it comes
// along, as does the channel of a notify node.
func TestEscalationBothWays(t *testing.T) {
	steps := []any{map[string]any{"name": "Team"}, map[string]any{"name": "Duty", "after": 60.0, "onCall": "duty"}}
	flow := &engine.Flow{ID: "t", Name: "T", Nodes: map[string]*engine.Node{
		"e":    {ID: "e", Type: "escalate", Config: map[string]any{"steps": steps, "repeat": 60.0}},
		"n":    {ID: "n", Type: "notify", Config: map[string]any{"to": "channel", "channel": "chat"}},
		"duty": {ID: "duty", Type: "on-call", Config: map[string]any{"people": []any{map[string]any{"name": "ada"}}}},
		"chat": {ID: "chat", Type: "notify-channel", Config: map[string]any{"kind": "slack"}},
	}}
	data, err := json.Marshal(Export(flow, nil, nil))
	require.NoError(t, err)
	result, err := Import(data)
	require.NoError(t, err)
	assert.Empty(t, result.Warnings)
	got := result.Flows[0].Nodes
	assert.Equal(t, steps, got["e"].Config["steps"])
	assert.Equal(t, "chat", got["n"].Config["channel"])
	require.Contains(t, got, "duty")
	require.Contains(t, got, "chat")
	assert.Equal(t, "slack", got["chat"].Config["kind"])
}

// What becomes of received bytes has the same names in Node-RED; its default
// is another one.
func TestDatatypesBothWays(t *testing.T) {
	nodes := map[string]*engine.Node{
		"auto": {ID: "auto", Type: "http request", Config: map[string]any{"url": "http://x", "ret": "auto"}},
		"bin":  {ID: "bin", Type: "http request", Config: map[string]any{"url": "http://x", "ret": "bin"}},
		"mqtt": {ID: "mqtt", Type: "mqtt in", Config: map[string]any{"broker": "", "topic": "t", "datatype": "buffer"}},
		"hook": {ID: "hook", Type: "http in", Config: map[string]any{"method": "POST", "path": "/x", "skipBodyParsing": true}},
	}
	data, err := json.Marshal(Export(&engine.Flow{ID: "t", Name: "T", Nodes: nodes}, nil, nil))
	require.NoError(t, err)
	assert.Contains(t, string(data), `"ret":"txt"`, "Node-RED has no auto")
	result, err := Import(data)
	require.NoError(t, err)
	got := result.Flows[0].Nodes
	assert.Equal(t, "auto", got["auto"].Config["ret"])
	assert.Equal(t, "bin", got["bin"].Config["ret"])
	assert.Equal(t, "buffer", got["mqtt"].Config["datatype"])
	assert.Equal(t, true, got["hook"].Config["skipBodyParsing"])

	result, err = Import([]byte(`[{"id":"t","type":"tab"},{"id":"r","type":"http request","z":"t","url":"http://x"},{"id":"m","type":"mqtt in","z":"t","topic":"a"}]`))
	require.NoError(t, err)
	assert.Equal(t, "txt", result.Flows[0].Nodes["r"].Config["ret"])
	assert.Equal(t, "utf8", result.Flows[0].Nodes["m"].Config["datatype"])
}

// The buffer of an output node survives a trip through a Node-RED export.
func TestBuffersBothWays(t *testing.T) {
	buffer := map[string]any{"buffer": true, "bufferAttempts": 5.0, "bufferMaxAgeMs": 1000.0, "bufferMessages": 10.0, "bufferMB": 2.0, "bufferFull": "oldest"}
	nodes := map[string]*engine.Node{}
	for id, typ := range map[string]string{"h": "http request", "m": "mqtt out"} {
		config := map[string]any{"url": "http://x", "broker": "", "topic": "t", "qos": 1.0}
		for name, value := range buffer {
			config[name] = value
		}
		nodes[id] = &engine.Node{ID: id, Type: typ, Config: config}
	}
	data, err := json.Marshal(Export(&engine.Flow{ID: "t", Name: "T", Nodes: nodes}, nil, nil))
	require.NoError(t, err)
	result, err := Import(data)
	require.NoError(t, err)
	for id := range nodes {
		for name, want := range buffer {
			assert.Equal(t, want, result.Flows[0].Nodes[id].Config[name], id+" "+name)
		}
	}
}
