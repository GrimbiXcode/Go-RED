package command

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

func TestConfig(t *testing.T) {
	for _, path := range []string{"", "  ", "../x"} {
		assert.Error(t, (&Node{}).SetConfig(map[string]any{"path": path}), path)
	}
}

func TestSendsCommandsUntilCancelled(t *testing.T) {
	n := &Node{}
	require.NoError(t, n.SetConfig(map[string]any{"path": " lamp "}))
	m := points.NewManager()
	require.NoError(t, m.Put(points.Definition{Path: "lamp", Name: "Lamp", Control: &points.Control{Kind: points.ControlSwitch}}))
	rec := &nodetest.Recorder{}
	rt := nodetest.Runtime(rec, registry.RuntimeOptions{FlowID: "f", NodeID: "n", Points: m})
	ctx, cancel := context.WithCancel(registry.WithRuntime(context.Background(), rt))
	done := make(chan error, 1)
	go func() { done <- n.Start(ctx, rec) }()
	require.Eventually(t, func() bool { p, _ := m.Get("lamp"); return p.Listening }, time.Second, time.Millisecond)

	_, err := m.Operate("lamp", true, "ada")
	require.NoError(t, err)
	msg := rec.Last()
	assert.Equal(t, true, msg["payload"])
	assert.Equal(t, "lamp", msg["topic"])
	command := msg["command"].(map[string]any)
	assert.Equal(t, "ada", command["user"])
	assert.Equal(t, "Lamp", command["name"])

	cancel()
	select {
	case err := <-done:
		require.NoError(t, err)
	case <-time.After(time.Second):
		t.Fatal("Start did not return")
	}
	_, err = m.Operate("lamp", false, "")
	assert.ErrorIs(t, err, points.ErrNoListener)
	assert.Equal(t, 1, rec.Len())
}
