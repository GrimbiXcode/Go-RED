package complete

import (
	"testing"

	"github.com/GrimbiXcode/Go-RED/internal/nodes/nodetest"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestNode_SetConfig(t *testing.T) {
	n := &Node{}
	require.NoError(t, n.SetConfig(map[string]interface{}{"scope": []interface{}{"a"}}))
	assert.Equal(t, []string{"a"}, n.Scope)
}

func TestNode_InScope(t *testing.T) {
	assert.True(t, (&Node{}).inScope("anything"), "empty scope matches every node")
	n := &Node{Scope: []string{"a"}}
	assert.True(t, n.inScope("a"))
	assert.False(t, n.inScope("b"))
}

func start(t *testing.T, n *Node) (*registry.EventBus, *nodetest.Recorder) {
	bus := registry.NewEventBus()
	rec := &nodetest.Recorder{}
	rt := registry.NewNodeRuntime(registry.RuntimeOptions{FlowID: "flow-1", NodeID: "complete-1", NodeType: "complete", Events: bus})
	nodetest.Start(t, n, rt, rec)
	return bus, rec
}

func TestNode_SendsACopyOfTheCompletedMessage(t *testing.T) {
	bus, rec := start(t, &Node{})
	original := registry.Msg{"payload": "done", "topic": "t", "nested": map[string]any{"a": 1}}
	bus.PublishComplete(registry.NodeCompleteEvent{NodeID: "worker", NodeType: "function", Msg: original})

	require.Equal(t, 1, rec.Len())
	got := rec.Last()
	assert.Equal(t, "done", got["payload"])
	assert.Equal(t, "t", got["topic"], "the whole message is sent, not only the payload")

	// Mutating the sent copy must not affect the original event message.
	got["payload"] = "mutated"
	got["nested"].(map[string]any)["a"] = 2
	assert.Equal(t, "done", original["payload"])
	assert.Equal(t, 1, original["nested"].(map[string]any)["a"])
}

func TestNode_CompletionWithoutAMessage(t *testing.T) {
	bus, rec := start(t, &Node{})
	bus.PublishComplete(registry.NodeCompleteEvent{NodeID: "worker"})
	require.Equal(t, 1, rec.Len())
	assert.Equal(t, registry.Msg{}, rec.Last())
}

func TestNode_IgnoresOutOfScopeAndOwnCompletions(t *testing.T) {
	bus, rec := start(t, &Node{Scope: []string{"only-this-one"}})
	bus.PublishComplete(registry.NodeCompleteEvent{NodeID: "someone-else", Msg: registry.Msg{}})
	bus.PublishComplete(registry.NodeCompleteEvent{NodeID: "complete-1", Msg: registry.Msg{}})
	assert.Zero(t, rec.Len())
}

func TestNode_StartWithoutRuntimeReturnsOnCancel(t *testing.T) {
	stop := nodetest.Start(t, &Node{}, nil, &nodetest.Recorder{})
	stop()
}
