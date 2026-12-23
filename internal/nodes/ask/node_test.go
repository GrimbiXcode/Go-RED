package ask

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/GrimbiXcode/Go-RED/internal/nodes/nodetest"
	"github.com/GrimbiXcode/Go-RED/internal/notices"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

// setup returns a node, its manager and a Receive that reports completions.
func setup(t *testing.T, config map[string]any) (*Node, *notices.Manager, *nodetest.Recorder, chan error, func(registry.Msg) error) {
	t.Helper()
	n := &Node{}
	require.NoError(t, n.SetConfig(config))
	m := notices.NewManager()
	rec := &nodetest.Recorder{}
	completed := make(chan error, 10)
	ctx := registry.WithRuntime(context.Background(), nodetest.Runtime(rec, registry.RuntimeOptions{FlowID: "f", NodeID: "n", Notices: m}))
	ctx = registry.WithExecution(ctx, registry.Execution{Defer: func() func(error) { return func(err error) { completed <- err } }})
	return n, m, rec, completed, func(msg registry.Msg) error { return n.Receive(ctx, msg, rec) }
}

func TestAnswer(t *testing.T) {
	_, m, rec, completed, receive := setup(t, map[string]any{"kind": "form", "fields": []any{map[string]any{"name": "count", "kind": "number", "required": true}}})
	require.NoError(t, receive(registry.Msg{"payload": "How many?", "order": 7}))
	assert.Empty(t, completed)
	q := m.List("home", "ada", true)[0]
	assert.Equal(t, "How many?", q.Text)
	require.NoError(t, m.Answer(q.ID, "home", "ada", map[string]any{"count": 3.0, "extra": true}))
	require.NoError(t, <-completed)
	msg := rec.Port(outAnswer)[0]
	assert.Equal(t, map[string]any{"count": 3.0}, msg["payload"])
	assert.Equal(t, "ada", msg["answer"].(map[string]any)["user"])
	assert.Equal(t, 7, msg["order"])
}

func TestTimeout(t *testing.T) {
	_, _, rec, completed, receive := setup(t, map[string]any{"timeout": 1.0})
	require.NoError(t, receive(registry.Msg{"payload": "?"}))
	require.NoError(t, <-completed)
	assert.Equal(t, "?", rec.Port(outTimeout)[0]["payload"])
	assert.Empty(t, rec.Port(outAnswer))
}

func TestResetAndClose(t *testing.T) {
	n, m, rec, completed, receive := setup(t, map[string]any{})
	require.NoError(t, receive(registry.Msg{"payload": "a"}))
	require.NoError(t, receive(registry.Msg{"payload": "b"}))
	require.NoError(t, receive(registry.Msg{"reset": true}))
	assert.Empty(t, m.List("home", "", true))
	assert.NoError(t, <-completed)
	assert.NoError(t, <-completed)

	require.NoError(t, receive(registry.Msg{"payload": "c"}))
	require.NoError(t, n.Close())
	assert.Empty(t, m.List("home", "", true))
	assert.ErrorIs(t, <-completed, errStopped)
	assert.ErrorIs(t, receive(registry.Msg{"payload": "d"}), errStopped)
	assert.Zero(t, rec.Len())
}

func TestConfig(t *testing.T) {
	for _, c := range []map[string]any{{"kind": "essay"}, {"kind": "choice"}, {"kind": "form"}, {"timeout": 0.0}, {"timeout": 1e9}} {
		assert.Error(t, (&Node{}).SetConfig(c), "%v", c)
	}
}
