package main

import (
	"math"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/GrimbiXcode/Go-RED/internal/dto"
	"github.com/GrimbiXcode/Go-RED/internal/engine"
	"github.com/GrimbiXcode/Go-RED/internal/queue"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
	"github.com/GrimbiXcode/Go-RED/internal/state"
)

func TestFailedMessages(t *testing.T) {
	data, err := state.OpenDataDir(t.TempDir())
	require.NoError(t, err)
	store, err := queue.Open(data)
	require.NoError(t, err)
	t.Cleanup(func() { _ = store.Close() })
	reg := registry.GetGlobalRegistry()
	e := engine.NewFlowEngine(engine.EngineConfig{Queues: store}, reg)
	require.NoError(t, e.Start())
	t.Cleanup(func() { _ = e.Stop() })
	h := newRouter(e, reg, nil, routerOptions{})

	// The function fails on everything but 1.
	flow := engine.NewFlow("plant", "Plant")
	flow.Config.KeepFailed = engine.KeepFailedUnhandled
	flow.Nodes["scale"] = &engine.Node{ID: "scale", Type: "function", Name: "Scale", Config: map[string]any{"code": "if (msg.payload !== 1) throw new Error('no number'); return msg;"}}
	require.NoError(t, e.Deploy(flow))
	list := func(query string) (out dto.FailedMessages) {
		w := do(t, h, http.MethodGet, "/api/flows/plant/failed"+query, nil)
		require.Equal(t, http.StatusOK, w.Code, w.Body.String())
		decodeBody(t, w, &out)
		return out
	}
	assert.Equal(t, dto.FailedMessages{Messages: []dto.FailedMessage{}}, list(""))
	for range 3 {
		require.NoError(t, e.InjectMessage("plant", "scale", registry.Msg{"payload": []byte("ab"), "limit": math.Inf(1)}))
	}
	require.Eventually(t, func() bool { return list("").Total == 3 }, 5*time.Second, 5*time.Millisecond)
	all := list("").Messages
	m := all[0]
	assert.Equal(t, []string{"scale", "function", "Scale"}, []string{m.NodeID, m.NodeType, m.NodeName})
	assert.Contains(t, m.Error, "no number")
	assert.Nil(t, m.Msg)
	page := list("?limit=1&before=" + all[0].ID)
	assert.Equal(t, 3, page.Total)
	require.Len(t, page.Messages, 1)
	assert.Equal(t, all[1].ID, page.Messages[0].ID)
	assert.Contains(t, do(t, h, http.MethodGet, "/metrics", nil).Body.String(), `gored_failed_messages{flow="plant"} 3`)

	var one dto.FailedMessage
	w := do(t, h, http.MethodGet, "/api/flows/plant/failed/"+m.ID, nil)
	require.Equal(t, http.StatusOK, w.Code)
	decodeBody(t, w, &one)
	assert.Equal(t, map[string]any{"type": "Buffer", "length": 2.0, "base64": "YWI="}, one.Msg["payload"])
	assert.Equal(t, "+Inf", one.Msg["limit"])

	for _, c := range []struct {
		method, path string
		want         int
	}{
		{"GET", "/api/flows/plant/failed?limit=0", http.StatusBadRequest},
		{"GET", "/api/flows/plant/failed?before=x", http.StatusBadRequest},
		{"GET", "/api/flows/nope/failed", http.StatusNotFound},
		{"GET", "/api/flows/plant/failed/x", http.StatusNotFound},
		{"GET", "/api/flows/plant/failed/99999", http.StatusNotFound},
		{"POST", "/api/flows/plant/failed/99999/resend", http.StatusNotFound},
		{"DELETE", "/api/flows/plant/failed/99999", http.StatusNotFound},
		{"DELETE", "/api/flows/plant/failed/" + all[2].ID, http.StatusNoContent},
		{"POST", "/api/flows/plant/failed/" + all[1].ID + "/resend", http.StatusAccepted},
	} {
		w := do(t, h, c.method, c.path, nil)
		assert.Equal(t, c.want, w.Code, "%s %s: %s", c.method, c.path, w.Body)
	}
	require.Eventually(t, func() bool { l := list(""); return l.Total == 2 && l.Messages[0].Resent == 1 }, 5*time.Second, 5*time.Millisecond)

	var result dto.ResendResult
	w = do(t, h, http.MethodPost, "/api/flows/plant/failed/resend", nil)
	require.Equal(t, http.StatusAccepted, w.Code)
	decodeBody(t, w, &result)
	assert.Equal(t, dto.ResendResult{Sent: 2}, result)
	require.NoError(t, e.Undeploy("plant"))
	assert.Equal(t, http.StatusConflict, do(t, h, http.MethodPost, "/api/flows/plant/failed/resend", nil).Code)
	assert.Equal(t, http.StatusNoContent, do(t, h, http.MethodDelete, "/api/flows/plant/failed", nil).Code)
	assert.Zero(t, list("").Total)
}

// A server that cannot store messages says so.
func TestFailedMessagesWithoutAStore(t *testing.T) {
	e, h := newTestServer(t)
	require.NoError(t, e.AddFlow(engine.NewFlow("f", "F")))
	assert.Equal(t, http.StatusServiceUnavailable, do(t, h, http.MethodGet, "/api/flows/f/failed", nil).Code)
}
