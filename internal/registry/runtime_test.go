package registry

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRuntimeContextRoundTrip(t *testing.T) {
	_, ok := RuntimeFromContext(context.Background())
	assert.False(t, ok)

	rt := NewNodeRuntime(RuntimeOptions{FlowID: "f1", NodeID: "n1"})
	got, ok := RuntimeFromContext(WithRuntime(context.Background(), rt))
	require.True(t, ok)
	assert.Same(t, rt, got)

	_, ok = RuntimeFromContext(WithRuntime(context.Background(), nil))
	assert.False(t, ok, "a nil runtime is no runtime")
}

func TestNodeRuntimeIsNilSafe(t *testing.T) {
	for name, rt := range map[string]*NodeRuntime{
		"nil runtime":      nil,
		"without services": NewNodeRuntime(RuntimeOptions{}),
	} {
		t.Run(name, func(t *testing.T) {
			assert.NotPanics(t, func() {
				rt.Send(0, Msg{})
				assert.False(t, rt.Deliver("other", Msg{}))
				_, ok := rt.GetNode("other")
				assert.False(t, ok)
				rt.Debug(DebugOutput{Payload: "x"})
				rt.Warn("w")
				rt.Error(errors.New("boom"), Msg{})
				rt.Status(Status{Text: "ok"})
				rt.OnError(func(NodeErrorEvent) {})
				rt.OnStatus(func(NodeStatusEvent) {})
				rt.OnComplete(func(NodeCompleteEvent) {})
			})
		})
	}
}

func TestNodeRuntimeServices(t *testing.T) {
	bus := NewEventBus()
	var sent []int
	var delivered string
	var debug []DebugOutput
	var status NodeStatusEvent
	var errEvt NodeErrorEvent
	bus.OnStatus(func(e NodeStatusEvent) { status = e })
	bus.OnError(func(e NodeErrorEvent) { errEvt = e })
	other := &configNode{}

	rt := NewNodeRuntime(RuntimeOptions{
		FlowID: "f1", NodeID: "n1", NodeType: "t1",
		Events:  bus,
		Send:    func(port int, _ Msg) { sent = append(sent, port) },
		Deliver: func(id string, _ Msg) bool { delivered = id; return true },
		GetNode: func(id string) (Node, bool) { return other, id == "cfg" },
		Debug:   func(o DebugOutput) { debug = append(debug, o) },
		Env:     func(name string) (string, bool) { return "flow-" + name, true },
	})

	rt.Send(1, Msg{})
	assert.Equal(t, []int{1}, sent)
	assert.True(t, rt.Deliver("link-in", Msg{}))
	assert.Equal(t, "link-in", delivered)
	n, ok := rt.GetNode("cfg")
	require.True(t, ok)
	assert.Same(t, other, n)

	rt.Warn("careful")
	require.Len(t, debug, 1)
	assert.Equal(t, DebugOutput{Payload: "careful", Level: "warn"}, debug[0])

	rt.Status(Status{Fill: "green", Shape: "dot", Text: "connected"})
	assert.Equal(t, "n1", status.NodeID)
	assert.Equal(t, Status{Fill: "green", Shape: "dot", Text: "connected"}, status.Status)

	// Without an Error service the error goes straight to the bus.
	rt.Error(errors.New("boom"), Msg{"payload": 1})
	assert.EqualError(t, errEvt.Err, "boom")
	assert.Equal(t, Msg{"payload": 1}, errEvt.Msg)

	v, ok := rt.Env("HOST")
	assert.True(t, ok)
	assert.Equal(t, "flow-HOST", v)
}

func TestNodeRuntimeErrorPrefersTheEngine(t *testing.T) {
	bus := NewEventBus()
	published := false
	bus.OnError(func(NodeErrorEvent) { published = true })
	var reported error
	rt := NewNodeRuntime(RuntimeOptions{Events: bus, Error: func(err error, _ Msg) { reported = err }})

	rt.Error(errors.New("boom"), nil)
	assert.EqualError(t, reported, "boom")
	assert.False(t, published, "the engine publishes, not the runtime")

	rt.Error(nil, nil)
	assert.EqualError(t, reported, "boom", "a nil error is ignored")
}

func TestNodeRuntimeEnvFallsBackToProcess(t *testing.T) {
	t.Setenv("RUNTIME_TEST", "process")
	v, ok := NewNodeRuntime(RuntimeOptions{}).Env("RUNTIME_TEST")
	assert.True(t, ok)
	assert.Equal(t, "process", v)
}

func TestNodeRuntimeContextStores(t *testing.T) {
	node, flow, global := NewMemoryContext(), NewMemoryContext(), NewMemoryContext()
	named := NewMemoryContext()
	rt := NewNodeRuntime(RuntimeOptions{
		NodeContext: node, FlowContext: flow, GlobalContext: global,
		Context: func(scope ContextScope, store string) ContextStore {
			if store == "file" && scope == ContextScopeFlow {
				return named
			}
			return nil
		},
	})
	assert.Same(t, flow, rt.Context(ContextScopeFlow, ""))
	assert.Same(t, named, rt.Context(ContextScopeFlow, "file"))
	assert.Same(t, global, rt.Context(ContextScopeGlobal, "unknown"), "unknown stores fall back to the default")
	assert.Same(t, node, rt.Context(ContextScopeNode, "file"))

	var nilRT *NodeRuntime
	assert.Nil(t, nilRT.Context(ContextScopeFlow, ""))
	assert.Nil(t, NewNodeRuntime(RuntimeOptions{}).Context(ContextScopeFlow, "x"))
}

func TestNodeRuntimeEnvHidesServerSettings(t *testing.T) {
	t.Setenv("GORED_AUTH_TOKEN", "secret")
	v, ok := NewNodeRuntime(RuntimeOptions{}).Env("GORED_AUTH_TOKEN")
	assert.False(t, ok)
	assert.Empty(t, v)
}
