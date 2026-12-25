package influxquery

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/GrimbiXcode/Go-RED/internal/nodes/influxconnection"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/nodetest"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

func runtime(t *testing.T, config map[string]any) (context.Context, *registry.NodeRuntime) {
	db := &influxconnection.Node{}
	require.NoError(t, db.SetConfig(config))
	rt := nodetest.Nodes(map[string]registry.Node{"db": db})
	require.NoError(t, db.Open(rt))
	t.Cleanup(func() { _ = db.Close() })
	return nodetest.Context(rt), rt
}

func query(t *testing.T, language, text string, parameters ...any) *Node {
	n := &Node{}
	require.NoError(t, n.SetConfig(map[string]any{"database": "db", "language": language, "query": text, "parameters": parameters}))
	return n
}

func param(name, path, as string) map[string]any {
	return map[string]any{"name": name, "value": map[string]any{"type": "msg", "path": path}, "as": as}
}

func TestParameters(t *testing.T) {
	var body string
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		data, _ := io.ReadAll(r.Body)
		body = string(data)
		_, _ = io.WriteString(w, `[{"a":1}]`)
	}))
	defer s.Close()
	ctx, _ := runtime(t, map[string]any{"version": "3", "url": s.URL, "database": "d"})
	n := query(t, "sql", "SELECT $since, $n, $m, $x", param("since", "timestamp", "time"), param("$n", "n", "integer"), param("m", "payload", "auto"))
	rec, err := nodetest.Run(ctx, n, registry.Msg{"payload": "a' OR 1=1", "timestamp": 1769860800000.0, "n": "5", "params": map[string]any{"m": "not this", "x": true}})
	require.NoError(t, err)
	assert.Equal(t, []any{map[string]any{"a": 1.0}}, rec.Last()["payload"])
	assert.JSONEq(t, `{"db":"d","format":"json","q":"SELECT $since, $n, $m, $x","params":{"since":"2026-01-31T12:00:00Z","n":5,"m":"a' OR 1=1","x":true}}`, body)

	for want, msg := range map[string]registry.Msg{
		"parameter since": {"payload": 1.0, "n": 1.0, "timestamp": "soon"},
		"parameter n":     {"payload": 1.0, "n": 1.5, "timestamp": 1.0},
		"parameter m":     {"n": 1.0, "timestamp": 1.0},
		"parameter y":     {"payload": 1.0, "n": 1.0, "timestamp": 1.0, "params": map[string]any{"y": nil}},
	} {
		_, err := nodetest.Run(ctx, n, msg)
		assert.ErrorContains(t, err, want)
	}
}

func TestSetConfig(t *testing.T) {
	for _, config := range []map[string]any{
		{"query": "x"}, {"database": "db", "query": " "}, {"database": "db", "query": "x", "maxRows": -1.0},
		{"database": "db", "query": "$a", "parameters": []any{param("", "a", "")}}, {"database": "db", "query": "$ab", "parameters": []any{param("a", "a", "auto")}},
		{"database": "db", "query": "$a", "parameters": []any{param("a", "a", "auto"), param("$a", "a", "auto")}}, {"database": "db", "query": "$a", "parameters": []any{param("a", "a", "x")}},
		{"database": "db", "query": "$a", "language": "flux", "parameters": []any{param("a", "a", "auto")}},
	} {
		assert.Error(t, (&Node{}).SetConfig(config), "%v", config)
	}
}

func TestStart_Language(t *testing.T) {
	for version, language := range map[string]string{"1": "sql", "2": "sql", "3": "flux"} {
		ctx, rt := runtime(t, map[string]any{"version": version, "url": "http://127.0.0.1:1", "org": "o", "database": "d"})
		assert.ErrorContains(t, query(t, language, "x").Start(ctx, rt), "does not understand")
		assert.NoError(t, query(t, "influxql", "x").Start(ctx, rt))
	}
}

func TestReceive_Cancelled(t *testing.T) {
	hang := make(chan struct{})
	s := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { <-hang }))
	defer s.Close()
	defer close(hang)
	base, _ := runtime(t, map[string]any{"version": "3", "url": s.URL, "database": "d"})
	ctx, cancel := context.WithCancel(base)
	time.AfterFunc(20*time.Millisecond, cancel)
	_, err := nodetest.Run(ctx, query(t, "sql", "x"), registry.Msg{})
	assert.ErrorIs(t, err, context.Canceled)
}
