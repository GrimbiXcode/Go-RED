package notify

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/GrimbiXcode/Go-RED/internal/nodes/nodetest"
	"github.com/GrimbiXcode/Go-RED/internal/notices"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

func TestNoticesEndWithTheNode(t *testing.T) {
	n := &Node{}
	require.NoError(t, n.SetConfig(map[string]any{"title": "Door", "level": "msg", "user": map[string]any{"type": "msg", "value": "who"}}))
	m := notices.NewManager()
	rec := &nodetest.Recorder{}
	ctx, cancel := context.WithCancel(registry.WithRuntime(context.Background(), nodetest.Runtime(rec, registry.RuntimeOptions{FlowID: "f", NodeID: "n", Notices: m})))
	done := make(chan error, 1)
	go func() { done <- n.Start(ctx, rec) }()

	require.NoError(t, n.Receive(ctx, registry.Msg{"payload": "open", "topic": "door", "level": "warning"}, rec))
	require.NoError(t, n.Receive(ctx, registry.Msg{"payload": 21.5, "who": "ada"}, rec))
	assert.Error(t, n.Receive(ctx, registry.Msg{"payload": "x", "level": "loud"}, rec))
	list := m.List("home", "ada", false)
	require.Len(t, list, 2)
	assert.Equal(t, "Door", list[0].Title)
	assert.Equal(t, notices.LevelWarning, list[0].Level)
	assert.Equal(t, "21.5", list[1].Text)
	assert.Len(t, m.List("home", "", false), 1)

	// An empty text takes the notice of its topic back.
	require.NoError(t, n.Receive(ctx, registry.Msg{"payload": "", "topic": "door"}, rec))
	assert.Len(t, m.List("home", "ada", false), 1)

	cancel()
	select {
	case err := <-done:
		require.NoError(t, err)
	case <-time.After(time.Second):
		t.Fatal("Start did not return")
	}
	assert.Empty(t, m.List("home", "ada", false))
}

func TestConfig(t *testing.T) {
	for _, c := range []map[string]any{{"level": "loud"}, {"seconds": -1.0}} {
		assert.Error(t, (&Node{}).SetConfig(c))
	}
	n := &Node{}
	require.NoError(t, n.SetConfig(map[string]any{}))
	assert.Equal(t, 60.0, n.Seconds)
}
