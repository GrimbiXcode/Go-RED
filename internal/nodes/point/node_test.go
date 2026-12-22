package point

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/GrimbiXcode/Go-RED/internal/nodes/nodetest"
	"github.com/GrimbiXcode/Go-RED/internal/points"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

func setup(t *testing.T, config map[string]any) (*Node, *points.Manager, context.Context) {
	t.Helper()
	n := &Node{}
	require.NoError(t, n.SetConfig(config))
	m := points.NewManager()
	rec := &nodetest.Recorder{}
	rt := nodetest.Runtime(rec, registry.RuntimeOptions{FlowID: "f", NodeID: "n", Points: m})
	return n, m, registry.WithRuntime(context.Background(), rt)
}

func TestConfig(t *testing.T) {
	for _, path := range []string{"", "  ", "../x", "a//b"} {
		assert.Error(t, (&Node{}).SetConfig(map[string]any{"path": path}), path)
	}
}

func TestReceiveWritesThePoint(t *testing.T) {
	n, m, ctx := setup(t, map[string]any{"path": " room/temp ", "property": map[string]any{"type": "msg", "path": "payload.t"}})
	require.NoError(t, n.Receive(ctx, registry.Msg{"payload": map[string]any{"t": "21.5"}}, nil))
	p, ok := m.Get("room/temp")
	require.True(t, ok)
	assert.Equal(t, 21.5, p.Value)
	assert.Equal(t, "f", p.Source.FlowID)

	assert.ErrorContains(t, n.Receive(ctx, registry.Msg{"payload": 1.0}, nil), "no payload.t")
	require.NoError(t, m.Put(points.Definition{Path: "room/temp", Kind: points.KindNumber}))
	assert.ErrorContains(t, n.Receive(ctx, registry.Msg{"payload": map[string]any{"t": "warm"}}, nil), "holds numbers")
}

func TestStartKeepsThePointActiveUntilCancelled(t *testing.T) {
	n, m, ctx := setup(t, map[string]any{"path": "p"})
	ctx, cancel := context.WithCancel(ctx)
	done := make(chan error, 1)
	go func() { done <- n.Start(ctx, nil) }()
	active := func() bool { p, _ := m.Get("p"); return p.Active }
	require.Eventually(t, active, time.Second, time.Millisecond)
	cancel()
	select {
	case err := <-done:
		require.NoError(t, err)
	case <-time.After(time.Second):
		t.Fatal("Start did not return")
	}
	assert.False(t, active())
}
