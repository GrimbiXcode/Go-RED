package catch

import (
	"errors"
	"testing"

	"github.com/GrimbiXcode/Go-RED/internal/nodes/nodetest"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestNode_SetConfig(t *testing.T) {
	n := &Node{}
	require.NoError(t, n.SetConfig(map[string]interface{}{"scope": []interface{}{"a", "b"}}))
	assert.Equal(t, []string{"a", "b"}, n.Scope)
}

func TestNode_InScope(t *testing.T) {
	assert.True(t, (&Node{}).inScope("anything"), "empty scope matches every node")
	n := &Node{Scope: []string{"a", "b"}}
	assert.True(t, n.inScope("a"))
	assert.False(t, n.inScope("c"))
}

func start(t *testing.T, n *Node) (*registry.EventBus, *nodetest.Recorder) {
	bus := registry.NewEventBus()
	rec := &nodetest.Recorder{}
	rt := registry.NewNodeRuntime(registry.RuntimeOptions{FlowID: "flow-1", NodeID: "catch-1", NodeType: "catch", Events: bus})
	nodetest.Start(t, n, rt, rec)
	return bus, rec
}

func TestNode_SendsAnErrorAugmentedCopy(t *testing.T) {
	bus, rec := start(t, &Node{})
	original := registry.Msg{"payload": "original"}
	bus.PublishError(registry.NodeErrorEvent{NodeID: "failing-node", NodeType: "some-type", Err: errors.New("boom"), Msg: original})

	require.Equal(t, 1, rec.Len())
	got := rec.Last()
	assert.Equal(t, "original", got["payload"])
	errInfo := got["error"].(map[string]interface{})
	assert.Equal(t, "boom", errInfo["message"])
	source := errInfo["source"].(map[string]interface{})
	assert.Equal(t, "failing-node", source["id"])
	assert.Equal(t, "some-type", source["type"])
	assert.NotContains(t, original, "error", "the failing message itself is not modified")
}

func TestNode_ErrorWithoutAMessage(t *testing.T) {
	bus, rec := start(t, &Node{})
	bus.PublishError(registry.NodeErrorEvent{NodeID: "n", Err: errors.New("boom")})
	require.Equal(t, 1, rec.Len())
	assert.Contains(t, rec.Last(), "error")
}

func TestNode_IgnoresOutOfScopeAndOwnErrors(t *testing.T) {
	bus, rec := start(t, &Node{Scope: []string{"only-this-one"}})
	bus.PublishError(registry.NodeErrorEvent{NodeID: "someone-else", Err: errors.New("boom")})
	bus.PublishError(registry.NodeErrorEvent{NodeID: "catch-1", Err: errors.New("own")})
	assert.Zero(t, rec.Len())
}

func TestNode_StartWithoutRuntimeReturnsOnCancel(t *testing.T) {
	stop := nodetest.Start(t, &Node{}, nil, &nodetest.Recorder{})
	stop()
}

func TestNode_Uncaught(t *testing.T) {
	bus, rest := start(t, &Node{Uncaught: true}) // subscribes first: the order must not matter
	alsoRest, some := &nodetest.Recorder{}, &nodetest.Recorder{}
	for n, rec := range map[*Node]*nodetest.Recorder{{Uncaught: true}: alsoRest, {Scope: []string{"a"}}: some} {
		nodetest.Start(t, n, registry.NewNodeRuntime(registry.RuntimeOptions{NodeID: "catch-x", Events: bus}), rec)
	}

	assert.Equal(t, registry.Caught, bus.PublishError(registry.NodeErrorEvent{NodeID: "a", Err: errors.New("boom")}))
	assert.Equal(t, 1, some.Len())
	assert.Zero(t, rest.Len())

	assert.Equal(t, registry.Caught, bus.PublishError(registry.NodeErrorEvent{NodeID: "b", Err: errors.New("boom")}))
	assert.Equal(t, 1, some.Len())
	assert.Equal(t, 1, rest.Len())
	assert.Equal(t, 1, alsoRest.Len(), "every such node gets it")
}
