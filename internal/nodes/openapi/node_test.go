package openapi

import (
	"context"
	"encoding/json"
	"os"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/GrimbiXcode/Go-RED/internal/nodes/httpauth"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/httpin"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/httpserver"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/nodetest"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

type obj = map[string]any

func TestMain(m *testing.M) {
	os.Setenv("GORED_HTTP_NODE_PORT", "0")
	if err := httpserver.SetPolicy(httpserver.Policy{AllowAnonymous: []string{"/api/*"}}); err != nil {
		panic(err)
	}
	os.Exit(m.Run())
}

func TestDescribesWhatRuns(t *testing.T) {
	auth := &httpauth.Node{}
	require.NoError(t, auth.SetConfig(obj{"method": "apikey", "header": "X-Key", "keys": "a:0123456789abcdef0123456789abcdef"}))
	nodes := map[string]registry.Node{"auth": auth}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	serve := func(flow string, config obj) {
		n := &httpin.Node{}
		require.NoError(t, n.SetConfig(config))
		rt := registry.NewNodeRuntime(registry.RuntimeOptions{FlowID: flow, NodeID: "n", GetNode: func(id string) (registry.Node, bool) { n, ok := nodes[id]; return n, ok }})
		go func() { _ = n.Start(registry.WithRuntime(ctx, rt), rt) }()
	}
	serve("f", obj{"path": "/api/orders/:id", "summary": "One order", "details": "By number.", "answerSchema": `{"type":"object"}`})
	serve("f", obj{"path": "/api/orders", "method": "POST", "schema": `{"type":"array"}`, "auth": "auth", "roles": []any{"write"}})
	serve("f", obj{"path": "/api/hook", "method": "POST", "hidden": true})
	serve("f", obj{"path": "/closed"})
	serve("g", obj{"path": "/api/other"})
	require.Eventually(t, func() bool { all, err := httpserver.Endpoints(nil); return err == nil && len(all) == 3 }, 5*time.Second, 5*time.Millisecond)

	describe := func(config obj) obj {
		n := &Node{}
		require.NoError(t, n.SetConfig(config))
		msg, err := nodetest.Single(t, nodetest.Context(nodetest.Nodes(nodes)), n, registry.Msg{"req": 1})
		require.NoError(t, err)
		text, err := json.Marshal(msg["payload"])
		require.NoError(t, err)
		var doc obj
		require.NoError(t, json.Unmarshal(text, &doc))
		return doc
	}
	doc := describe(obj{"title": "Shop", "server": "https://x/"})
	assert.Equal(t, obj{"title": "Shop", "version": "1.0.0"}, doc["info"])
	assert.Equal(t, []any{obj{"url": "https://x"}}, doc["servers"])
	paths := doc["paths"].(obj)
	assert.Len(t, paths, 3)
	one := paths["/api/orders/{id}"].(obj)["get"].(obj)
	assert.Equal(t, "One order", one["summary"])
	assert.Equal(t, "By number.", one["description"])
	assert.NotContains(t, one, "security")
	assert.Equal(t, []any{obj{"key": []any{"write"}}}, paths["/api/orders"].(obj)["post"].(obj)["security"])
	assert.Equal(t, obj{"key": obj{"type": "apiKey", "in": "header", "name": "X-Key"}}, doc["components"].(obj)["securitySchemes"])

	assert.Len(t, describe(obj{"thisFlow": true})["paths"], 2)
	assert.Len(t, describe(obj{"prefix": "/api/orders/"})["paths"], 2)
	assert.Empty(t, describe(obj{"prefix": "/api/ord"})["paths"])

	n := &Node{}
	assert.ErrorContains(t, n.SetConfig(obj{"prefix": "api"}), "must start with /")
	require.NoError(t, n.SetConfig(obj{"listener": "gone"}))
	_, err := nodetest.Run(nodetest.Context(nodetest.Nodes(nodes)), n, registry.Msg{})
	assert.ErrorContains(t, err, "does not exist")
}
