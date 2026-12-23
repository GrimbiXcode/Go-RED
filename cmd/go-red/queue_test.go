package main

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/GrimbiXcode/Go-RED/internal/engine"
	"github.com/GrimbiXcode/Go-RED/internal/queue"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
	"github.com/GrimbiXcode/Go-RED/internal/state"
)

// /metrics says how much waits on disk and since when.
func TestMetricsShowWhatWaitsInAQueue(t *testing.T) {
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

	flow := engine.NewFlow("plant", "Plant")
	flow.Nodes["buffer"] = &engine.Node{ID: "buffer", Type: "queue", Config: map[string]any{}}
	require.NoError(t, e.Deploy(flow))
	metrics := func() string { return do(t, h, http.MethodGet, "/metrics", nil).Body.String() }
	assert.Contains(t, metrics(), `gored_queue_messages{flow="plant",node="buffer"} 0`)
	assert.NotContains(t, metrics(), "gored_queue_oldest_timestamp_seconds{")

	require.NoError(t, e.InjectMessage("plant", "buffer", registry.Msg{"payload": "x"}))
	require.Eventually(t, func() bool {
		m := metrics()
		return strings.Contains(m, `gored_queue_messages{flow="plant",node="buffer"} 1`) &&
			strings.Contains(m, `gored_queue_oldest_timestamp_seconds{flow="plant",node="buffer"} `)
	}, 2*time.Second, 5*time.Millisecond)
}
