package main

import (
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/GrimbiXcode/Go-RED/internal/engine"
)

func TestReady(t *testing.T) {
	e, h := newTestServerWith(t, routerOptions{AuthToken: testToken})
	flow := engine.NewFlow("plant", "Plant")
	require.NoError(t, flow.AddNode(&engine.Node{ID: "h", Type: "health", Config: map[string]any{"title": "Meters", "text": "{{why}}"}}))
	require.NoError(t, flow.AddNode(&engine.Node{ID: "info", Type: "health", Config: map[string]any{"critical": false}}))
	require.NoError(t, e.Deploy(flow))

	ask := func(headers map[string]string) (int, map[string]any) {
		w := serve(h, request(http.MethodGet, "/api/ready", headers))
		body := map[string]any{}
		decodeBody(t, w, &body)
		return w.Code, body
	}
	eventually := func(want int) {
		t.Helper()
		require.Eventually(t, func() bool { code, _ := ask(nil); return code == want }, 5*time.Second, 5*time.Millisecond)
	}
	code, body := ask(nil)
	assert.Equal(t, http.StatusOK, code)
	assert.Equal(t, map[string]any{"status": "ready"}, body)

	require.NoError(t, e.InjectMessage("plant", "info", map[string]any{"payload": false}))
	require.NoError(t, e.InjectMessage("plant", "h", map[string]any{"payload": false, "topic": "m1", "why": "secret detail"}))
	eventually(http.StatusServiceUnavailable)
	for _, headers := range []map[string]string{nil, bearer("wrong-token-wrong-token")} {
		_, body = ask(headers)
		assert.Equal(t, map[string]any{"status": "not ready"}, body, "no details without a login")
	}
	_, body = ask(bearer(testToken))
	require.Len(t, body["health"], 2)
	first := body["health"].([]any)[0].(map[string]any)
	assert.Equal(t, "Meters", first["name"])
	assert.Equal(t, "secret detail", first["faults"].([]any)[0].(map[string]any)["text"])

	metrics := serve(h, request(http.MethodGet, "/metrics", bearer(testToken))).Body.String()
	assert.Contains(t, metrics, "gored_ready 0\n")
	assert.Contains(t, metrics, `gored_health_status{flow="plant",node="h",name="Meters",critical="true"} 0`)

	require.NoError(t, e.InjectMessage("plant", "h", map[string]any{"payload": true, "topic": "m1"}))
	eventually(http.StatusOK) // info does not count
	metrics = serve(h, request(http.MethodGet, "/metrics", bearer(testToken))).Body.String()
	assert.Contains(t, metrics, `gored_health_status{flow="plant",node="info",name="",critical="false"} 0`)

	broken := engine.NewFlow("broken", "Broken")
	require.NoError(t, broken.AddNode(&engine.Node{ID: "h", Type: "health", Config: map[string]any{"meaning": "x"}}))
	require.NoError(t, e.AddFlow(broken))
	code, _ = ask(nil)
	assert.Equal(t, http.StatusOK, code, "a flow that nobody started")
	require.Error(t, e.DeployFlow("broken"))
	code, body = ask(bearer(testToken))
	assert.Equal(t, http.StatusServiceUnavailable, code)
	assert.Equal(t, []any{"broken"}, body["failedFlows"])
}
