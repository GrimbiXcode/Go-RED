package status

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
	rt := registry.NewNodeRuntime(registry.RuntimeOptions{FlowID: "flow-1", NodeID: "status-1", NodeType: "status", Events: bus})
	nodetest.Start(t, n, rt, rec)
	return bus, rec
}

func TestNode_SendsNodeRedShapedStatus(t *testing.T) {
	bus, rec := start(t, &Node{})
	bus.PublishStatus(registry.NodeStatusEvent{
		NodeID:   "mqtt-1",
		NodeType: "mqtt in",
		Status:   registry.Status{Fill: "green", Shape: "dot", Text: "connected broker.local:1883"},
	})

	require.Equal(t, 1, rec.Len())
	assert.Equal(t, registry.Msg{
		"status": map[string]any{
			"fill":  "green",
			"shape": "dot",
			"text":  "connected broker.local:1883",
			"source": map[string]any{
				"id":   "mqtt-1",
				"type": "mqtt in",
			},
		},
	}, rec.Last())
}

func TestNode_ClearedStatus(t *testing.T) {
	bus, rec := start(t, &Node{})
	bus.PublishStatus(registry.NodeStatusEvent{NodeID: "n", NodeType: "t"})
	require.Equal(t, 1, rec.Len())
	st := rec.Last()["status"].(map[string]any)
	assert.Equal(t, "", st["fill"])
	assert.Equal(t, "", st["text"])
}

func TestNode_IgnoresOutOfScopeAndOwnStatus(t *testing.T) {
	bus, rec := start(t, &Node{Scope: []string{"only-this-one"}})
	bus.PublishStatus(registry.NodeStatusEvent{NodeID: "someone-else", Status: registry.Status{Fill: "green", Text: "ok"}})
	bus.PublishStatus(registry.NodeStatusEvent{NodeID: "status-1", Status: registry.Status{Text: "own"}})
	assert.Zero(t, rec.Len())
}

func TestNode_StartWithoutRuntimeReturnsOnCancel(t *testing.T) {
	stop := nodetest.Start(t, &Node{}, nil, &nodetest.Recorder{})
	stop()
}
