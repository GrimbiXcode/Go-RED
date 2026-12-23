package function_test

import (
	"context"
	"testing"
	"time"

	"github.com/GrimbiXcode/Go-RED/internal/engine"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/function"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
	"github.com/stretchr/testify/require"
)

// sinkNode forwards every message it receives, with its node ID.
type sinkNode struct {
	id  string
	got chan<- [2]any
}

func (s *sinkNode) SetConfig(config map[string]any) error {
	s.id, _ = config["id"].(string)
	return nil
}

func (s *sinkNode) Receive(_ context.Context, msg registry.Msg, _ registry.Output) error {
	s.got <- [2]any{s.id, msg["payload"]}
	return nil
}

// The Function node in a deployed flow: numbered ports route to their
// wires, node.send from a timer reaches the flow after Receive returned.
func TestFunctionInARunningFlow(t *testing.T) {
	got := make(chan [2]any, 16)
	reg := registry.NewNodeRegistry()
	fnMeta, err := registry.GetGlobalRegistry().GetMetadata("function")
	require.NoError(t, err)
	require.NoError(t, reg.RegisterFactory("function", func() registry.Node { return function.New() }, fnMeta))
	require.NoError(t, reg.RegisterFactory("sink", func() registry.Node { return &sinkNode{got: got} },
		registry.NodeMetadata{Type: "sink", Inputs: []registry.Port{{ID: "input"}}}))

	e := engine.NewFlowEngine(engine.EngineConfig{MessageBufferSize: 64, DefaultTimeout: 5 * time.Second}, reg)
	require.NoError(t, e.Start())
	defer e.Stop()

	flow := engine.NewFlow("fn-flow", "fn")
	flow.Nodes["fn"] = &engine.Node{ID: "fn", Type: "function", Config: map[string]any{
		"outputs": 2.0,
		"code": `if (msg.payload === 'later') {
  setTimeout(function () { node.send([null, {payload: 'from timer'}]); }, 5);
  return null;
}
return [{payload: 'first'}, {payload: 'second'}];`,
	}}
	flow.Nodes["a"] = &engine.Node{ID: "a", Type: "sink", Config: map[string]any{"id": "a"}}
	flow.Nodes["b"] = &engine.Node{ID: "b", Type: "sink", Config: map[string]any{"id": "b"}}
	flow.Connections = []engine.NodeConnection{
		{ID: "c1", SourceNode: "fn", SourcePort: "0", TargetNode: "a", TargetPort: "input"},
		{ID: "c2", SourceNode: "fn", SourcePort: "1", TargetNode: "b", TargetPort: "input"},
	}
	require.NoError(t, e.Deploy(flow))

	receive := func() [2]any {
		t.Helper()
		select {
		case m := <-got:
			return m
		case <-time.After(2 * time.Second):
			t.Fatal("no message reached a sink")
			return [2]any{}
		}
	}

	require.NoError(t, e.InjectMessage(flow.ID, "fn", map[string]any{"payload": "now"}))
	seen := map[[2]any]bool{receive(): true, receive(): true}
	require.Equal(t, map[[2]any]bool{{"a", "first"}: true, {"b", "second"}: true}, seen)

	require.NoError(t, e.InjectMessage(flow.ID, "fn", map[string]any{"payload": "later"}))
	require.Equal(t, [2]any{"b", "from timer"}, receive())

	require.NoError(t, e.Undeploy(flow.ID))
}

// deployFunction starts an engine with one Function node and returns the
// engine and the flow's ID. A message's timeout is short, so a stuck node
// is given up on quickly.
func deployFunction(t *testing.T, config map[string]any) (*engine.FlowEngine, string) {
	t.Helper()
	reg := registry.NewNodeRegistry()
	meta, err := registry.GetGlobalRegistry().GetMetadata("function")
	require.NoError(t, err)
	require.NoError(t, reg.RegisterFactory("function", func() registry.Node { return function.New() }, meta))
	e := engine.NewFlowEngine(engine.EngineConfig{MessageBufferSize: 8, DefaultTimeout: 100 * time.Millisecond}, reg)
	require.NoError(t, e.Start())
	flow := engine.NewFlow("stuck", "stuck")
	flow.Nodes["fn"] = &engine.Node{ID: "fn", Type: "function", Config: config}
	require.NoError(t, e.Deploy(flow))
	return e, flow.ID
}

// requireStops fails when the flow cannot be undeployed, or the engine not
// be stopped, within a few seconds.
func requireStops(t *testing.T, e *engine.FlowEngine, flowID string) {
	t.Helper()
	done := make(chan error, 1)
	go func() {
		err := e.Undeploy(flowID)
		_ = e.Stop()
		done <- err
	}()
	select {
	case err := <-done:
		require.NoError(t, err)
	case <-time.After(5 * time.Second):
		t.Fatal("a stuck Function node blocks undeploy and shutdown")
	}
}

// A regular expression that backtracks forever cannot be interrupted by
// goja; it must not keep the flow or the server from stopping.
func TestStuckRegularExpressionDoesNotBlockUndeploy(t *testing.T) {
	e, id := deployFunction(t, map[string]any{
		"code":     "return {payload: /^(?=a)(a+)+$/.test('a'.repeat(60) + 'b')};",
		"finalize": "node.log('stopped');",
	})
	require.NoError(t, e.InjectMessage(id, "fn", map[string]any{"payload": 1}))
	time.Sleep(50 * time.Millisecond)
	requireStops(t, e, id)
}

// Code in On Start that never returns is interrupted by undeploy.
func TestStuckOnStartDoesNotBlockUndeploy(t *testing.T) {
	e, id := deployFunction(t, map[string]any{"initialize": "while (true) {}", "code": "return msg;"})
	time.Sleep(50 * time.Millisecond)
	requireStops(t, e, id)
}

// The same with a regular expression, which no interrupt reaches.
func TestStuckRegularExpressionInOnStartDoesNotBlockUndeploy(t *testing.T) {
	e, id := deployFunction(t, map[string]any{
		"initialize": "/^(?=a)(a+)+$/.test('a'.repeat(60) + 'b');", "code": "return msg;",
	})
	time.Sleep(50 * time.Millisecond)
	requireStops(t, e, id)
}
