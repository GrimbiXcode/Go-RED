package httprequest_test

import (
	"io"
	"net"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/GrimbiXcode/Go-RED/internal/engine"
	_ "github.com/GrimbiXcode/Go-RED/internal/nodes/function"
	_ "github.com/GrimbiXcode/Go-RED/internal/nodes/httpin"
	_ "github.com/GrimbiXcode/Go-RED/internal/nodes/httprequest"
	_ "github.com/GrimbiXcode/Go-RED/internal/nodes/httpresponse"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/httpserver"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
	"github.com/GrimbiXcode/Go-RED/internal/tracing"
	"github.com/GrimbiXcode/Go-RED/internal/tracing/tracetest"
)

func TestMain(m *testing.M) {
	os.Setenv("GORED_HTTP_NODE_PORT", "0")
	os.Exit(m.Run())
}

// A request goes through one flow to an endpoint of another; all of it is one
// trace.
func TestTrace_AcrossRequests(t *testing.T) {
	require.NoError(t, httpserver.SetPolicy(httpserver.Policy{AllowAnonymous: []string{"*"}}))
	t.Cleanup(func() { _ = httpserver.SetPolicy(httpserver.Policy{}) })
	c := tracetest.Start(t, nil)
	e := engine.NewFlowEngine(engine.EngineConfig{MessageBufferSize: 100, MaxInflightPerFlow: 16, DefaultTimeout: 5 * time.Second, Tracer: c.Tracer(t, 1)}, registry.GetGlobalRegistry())
	require.NoError(t, e.Start())
	t.Cleanup(func() { _ = e.Stop() })
	deploy := func(id string, nodes map[string]*engine.Node, wires ...[3]string) {
		flow := engine.NewFlow(id, id)
		for nodeID, n := range nodes {
			n.ID = nodeID
			flow.Nodes[nodeID] = n
		}
		for i, w := range wires {
			flow.Connections = append(flow.Connections, engine.NodeConnection{ID: string(rune('a' + i)), SourceNode: w[0], SourcePort: w[1], TargetNode: w[2], TargetPort: "input"})
		}
		require.NoError(t, e.Deploy(flow))
	}
	deploy("inner", map[string]*engine.Node{
		"in":  {Type: "http in", Config: map[string]any{"method": "POST", "path": "/inner/:id"}},
		"f":   {Type: "function", Name: "Work", Config: map[string]any{"code": "msg.statusCode = 503; return msg;", "outputs": 1.0}},
		"out": {Type: "http response", Config: map[string]any{}},
	}, [3]string{"in", "output", "f"}, [3]string{"f", "0", "out"})
	require.Eventually(t, func() bool { return httpserver.DefaultAddr() != "" }, 2*time.Second, time.Millisecond)
	_, port, err := net.SplitHostPort(httpserver.DefaultAddr())
	require.NoError(t, err)
	base := "http://127.0.0.1:" + port
	deploy("outer", map[string]*engine.Node{
		"in":  {Type: "http in", Config: map[string]any{"method": "GET", "path": "/outer"}},
		"ask": {Type: "http request", Name: "Ask", Config: map[string]any{"method": "POST", "url": map[string]any{"type": "str", "value": base + "/inner/7?key=secret"}}},
		"out": {Type: "http response", Config: map[string]any{}},
	}, [3]string{"in", "output", "ask"}, [3]string{"ask", "output", "out"})

	require.Eventually(t, func() bool {
		mounted, err := httpserver.Endpoints(nil)
		return err == nil && len(mounted) == 2
	}, 5*time.Second, time.Millisecond, "the nodes register their endpoints after the deploy")

	req, err := http.NewRequest(http.MethodGet, base+"/outer", nil)
	require.NoError(t, err)
	req.Header.Set("traceparent", "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01")
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	_, _ = io.Copy(io.Discard, resp.Body)
	resp.Body.Close()
	assert.Equal(t, http.StatusServiceUnavailable, resp.StatusCode)

	got := c.Spans(t, 6)
	outer, ask, inner, work := got["GET /outer"], got["Ask"], got["POST /inner/:id"], got["Work"]
	assert.Equal(t, "00f067aa0ba902b7", outer.ParentSpanID)
	for _, step := range [][2]tracetest.Span{{outer, ask}, {ask, inner}, {inner, work}} {
		assert.Equal(t, "4bf92f3577b34da6a3ce929d0e0e4736", step[1].TraceID)
		assert.Equal(t, step[0].SpanID, step[1].ParentSpanID, step[1].Name)
	}
	assert.Equal(t, tracing.Server, inner.Kind)
	assert.Equal(t, tracing.Client, ask.Kind)
	assert.Equal(t, "503", inner.Get("http.response.status_code"))
	assert.Equal(t, "503", ask.Get("http.response.status_code"))
	assert.Equal(t, "127.0.0.1", ask.Get("server.address"))
	assert.Equal(t, 2, inner.Status.Code)
	// A request ends in the trace after its answer is sent, so either of the two
	// can end first. But the outer one waits for the work of the inner one.
	assert.GreaterOrEqual(t, outer.End, work.Start)
	for _, span := range got {
		for _, a := range span.Attributes {
			for _, v := range a.Value {
				text, _ := v.(string)
				assert.False(t, strings.Contains(text, "secret"), a.Key)
			}
		}
	}
}
