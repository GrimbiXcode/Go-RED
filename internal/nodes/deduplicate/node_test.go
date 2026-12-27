package deduplicate

import (
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/GrimbiXcode/Go-RED/internal/nodes/nodetest"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

type flow struct {
	t     *testing.T
	node  *Node
	rec   *nodetest.Recorder
	rt    *registry.NodeRuntime
	clock time.Time
	done  []func(error)
}

func run(t *testing.T, store registry.ContextStore, config map[string]any) *flow {
	t.Helper()
	f := &flow{t: t, rec: &nodetest.Recorder{}, clock: time.UnixMilli(1_000_000)}
	f.node = &Node{now: func() time.Time { return f.clock }}
	require.NoError(t, f.node.SetConfig(config))
	f.rt = nodetest.Runtime(f.rec, registry.RuntimeOptions{
		NodeID: "d", NodeContext: store,
		ForwardTracked: func(port int, msg registry.Msg, tr registry.Tracking) error {
			f.rec.Send(port, msg)
			f.done = append(f.done, tr.Done)
			return nil
		},
	})
	require.NoError(t, f.node.Open(f.rt))
	return f
}

// passes sends a message and reports whether it left at the first output.
func (f *flow) passes(msg registry.Msg) bool {
	f.t.Helper()
	f.rec.Reset()
	require.NoError(f.t, f.node.Receive(nodetest.Context(f.rt), msg, f.rec))
	all := f.rec.All()
	require.Len(f.t, all, 1)
	return all[0].Port == portNew
}

func payload(v any) registry.Msg { return registry.Msg{"payload": v} }

func TestDeduplicate(t *testing.T) {
	f := run(t, registry.NewMemoryContext(), map[string]any{"windowMs": 1000.0})
	assert.True(t, f.passes(payload("a")))
	assert.True(t, f.passes(payload(1.0)))
	assert.True(t, f.passes(payload("1")), "a text is no number")
	f.clock = f.clock.Add(999 * time.Millisecond)
	assert.False(t, f.passes(payload("a")))
	assert.Equal(t, map[string]any{"first": 1_000_000.0, "count": 2.0}, f.rec.Last()["duplicate"])
	f.clock = f.clock.Add(time.Millisecond)
	assert.True(t, f.passes(payload("a")), "the time counts from the first")

	require.NoError(t, f.node.Receive(nodetest.Context(f.rt), registry.Msg{"reset": true}, f.rec))
	assert.True(t, f.passes(payload("a")))
	f.clock = f.clock.Add(-time.Hour)
	assert.True(t, f.passes(payload("a")), "the clock was set back")
}

func TestDeduplicate_Extend(t *testing.T) {
	f := run(t, registry.NewMemoryContext(), map[string]any{"windowMs": 1000.0, "extend": true})
	assert.True(t, f.passes(payload("a")))
	for range 5 {
		f.clock = f.clock.Add(900 * time.Millisecond)
		assert.False(t, f.passes(payload("a")))
	}
	f.clock = f.clock.Add(time.Second)
	assert.True(t, f.passes(payload("a")))
}

func TestDeduplicate_LimitForgetsTheOldest(t *testing.T) {
	f := run(t, registry.NewMemoryContext(), map[string]any{"limit": 2.0})
	for _, v := range []string{"a", "b", "c"} {
		assert.True(t, f.passes(payload(v)))
	}
	assert.False(t, f.passes(payload("c")))
	assert.False(t, f.passes(payload("b")))
	assert.True(t, f.passes(payload("a")))
}

func TestDeduplicate_Key(t *testing.T) {
	f := run(t, registry.NewMemoryContext(), map[string]any{"key": map[string]any{"type": "jsonata", "value": `topic & "/" & payload.id`}})
	assert.True(t, f.passes(registry.Msg{"topic": "x", "payload": map[string]any{"id": 1.0, "n": 1.0}}))
	assert.False(t, f.passes(registry.Msg{"topic": "x", "payload": map[string]any{"id": 1.0, "n": 2.0}}))

	f = run(t, registry.NewMemoryContext(), map[string]any{"key": map[string]any{"type": "msg", "value": "id"}})
	assert.ErrorContains(t, f.node.Receive(nodetest.Context(f.rt), payload(1.0), f.rec), "has no key")
	assert.Zero(t, f.rec.Len())
}

func TestDeduplicate_AFailedMessageMayComeAgain(t *testing.T) {
	f := run(t, registry.NewMemoryContext(), nil)
	assert.True(t, f.passes(payload("a")))
	f.done[0](errors.New("x"))
	assert.True(t, f.passes(payload("a")))
	f.done[0](errors.New("late")) // of a message whose key was forgotten
	f.done[1](nil)
	assert.False(t, f.passes(payload("a")))
}

func TestDeduplicate_WhatIsSentAgainPasses(t *testing.T) {
	msg := func(id string, attempt float64) registry.Msg {
		return registry.Msg{"_msgid": id, "payload": "a", "retry": map[string]any{"attempt": attempt}}
	}
	f := run(t, registry.NewMemoryContext(), nil)
	assert.True(t, f.passes(msg("1", 1)))
	assert.False(t, f.passes(msg("1", 1)), "it came on two ways")
	assert.True(t, f.passes(msg("1", 2)))
	assert.False(t, f.passes(msg("2", 2)), "another message")
}

func TestDeduplicate_KeepsTheKeys(t *testing.T) {
	store := registry.NewMemoryContext()
	f := run(t, store, nil)
	stop := nodetest.Start(t, f.node, f.rt, f.rec)
	first := registry.Msg{"_msgid": "1", "payload": "a"}
	assert.True(t, f.passes(first))
	assert.True(t, f.passes(payload("b")))
	stop()
	f.done[1](errors.New("lost at the stop"))

	f = run(t, store, nil)
	assert.False(t, f.passes(payload("a")))
	assert.True(t, f.passes(payload("b")))
	assert.True(t, f.passes(registry.Msg{"_msgid": "1", "payload": "a"}), "a queue sends it again after a crash")
	assert.False(t, f.passes(registry.Msg{"_msgid": "1", "payload": "a"}))
}

func TestDeduplicate_Config(t *testing.T) {
	for _, config := range []map[string]any{
		{"windowMs": 0.0}, {"limit": 0.0}, {"limit": 1e6}, {"key": map[string]any{"type": "str", "value": "x"}},
		{"key": map[string]any{"type": "jsonata", "value": "("}},
	} {
		assert.Error(t, (&Node{}).SetConfig(config), "%v", config)
	}
}
