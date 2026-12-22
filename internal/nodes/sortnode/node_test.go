package sortnode

import (
	"context"
	"sync"
	"testing"

	"github.com/GrimbiXcode/Go-RED/internal/nodes/join"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/nodetest"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/split"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
	"github.com/GrimbiXcode/Go-RED/internal/typedvalue"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func partsMsg(id string, index, count int, payload interface{}) registry.Msg {
	return registry.Msg{
		"payload": payload,
		"parts":   map[string]interface{}{"id": id, "index": float64(index), "count": float64(count), "type": "array"},
	}
}

func payloadNode() *Node {
	return &Node{Property: typedvalue.PropertyRef{Type: typedvalue.TypeMsg, Path: "payload"}}
}

func TestNode_SetConfig_Descending(t *testing.T) {
	n := &Node{}
	require.NoError(t, n.SetConfig(map[string]interface{}{"descending": true}))
	assert.True(t, n.Descending)
}

func TestNode_Receive_MissingPartsErrors(t *testing.T) {
	n := &Node{}
	_, err := nodetest.Run(nil, n, registry.Msg{"payload": "x"})
	assert.Error(t, err)
}

func TestNode_Receive_IncompleteGroupSendsNothing(t *testing.T) {
	n := payloadNode()
	rec, err := nodetest.Run(nil, n, partsMsg("g1", 0, 3, float64(5)))
	require.NoError(t, err)
	assert.Zero(t, rec.Len())
}

func TestNode_Receive_SortsAscendingByDefault(t *testing.T) {
	n := payloadNode()
	rec := &nodetest.Recorder{}
	ctx := nodetest.Context(nodetest.Runtime(rec, registry.RuntimeOptions{FlowID: "f1", NodeID: "sort-1"}))

	// Arrival order 3, 1, 2 (by index 0,1,2) but payload values are
	// unsorted (30, 10, 20) - sort node reorders by payload value, not
	// arrival/index order.
	require.NoError(t, n.Receive(ctx, partsMsg("g1", 0, 3, float64(30)), rec))
	require.NoError(t, n.Receive(ctx, partsMsg("g1", 1, 3, float64(10)), rec))
	assert.Zero(t, rec.Len())
	require.NoError(t, n.Receive(ctx, partsMsg("g1", 2, 3, float64(20)), rec))

	all := rec.Port(0)
	require.Len(t, all, 3)
	assert.Equal(t, 3, rec.Len(), "everything goes out on port 0")
	assert.Equal(t, float64(10), all[0]["payload"])
	assert.Equal(t, float64(20), all[1]["payload"])
	assert.Equal(t, float64(30), all[2]["payload"])

	// parts.index should reflect the new sorted position, not the
	// original arrival index.
	for i, msg := range all {
		parts := msg["parts"].(map[string]interface{})
		assert.Equal(t, float64(i), parts["index"])
		assert.Equal(t, "g1", parts["id"], "group id is preserved so a downstream Join still works")
	}
}

func TestNode_Receive_Descending(t *testing.T) {
	n := payloadNode()
	n.Descending = true
	rec := &nodetest.Recorder{}

	require.NoError(t, n.Receive(t.Context(), partsMsg("g1", 0, 2, float64(1)), rec))
	require.NoError(t, n.Receive(t.Context(), partsMsg("g1", 1, 2, float64(2)), rec))

	all := rec.Port(0)
	require.Len(t, all, 2)
	assert.Equal(t, float64(2), all[0]["payload"])
	assert.Equal(t, float64(1), all[1]["payload"])
}

func TestNode_Receive_StringComparison(t *testing.T) {
	n := payloadNode()
	rec := &nodetest.Recorder{}

	require.NoError(t, n.Receive(t.Context(), partsMsg("g1", 0, 2, "banana"), rec))
	require.NoError(t, n.Receive(t.Context(), partsMsg("g1", 1, 2, "apple"), rec))

	all := rec.Port(0)
	require.Len(t, all, 2)
	assert.Equal(t, "apple", all[0]["payload"])
	assert.Equal(t, "banana", all[1]["payload"])
}

func TestNode_Receive_GroupIsClearedAfterCompletion(t *testing.T) {
	n := payloadNode()
	_, _ = nodetest.Run(nil, n, partsMsg("g1", 0, 1, float64(1)))
	n.mu.Lock()
	_, exists := n.groups["g1"]
	n.mu.Unlock()
	assert.False(t, exists)
}

func TestNode_Receive_NoRuntimeSendsAll(t *testing.T) {
	n := payloadNode()
	rec := &nodetest.Recorder{}
	require.NoError(t, n.Receive(t.Context(), partsMsg("g1", 0, 2, float64(2)), rec))
	require.NoError(t, n.Receive(t.Context(), partsMsg("g1", 1, 2, float64(1)), rec))
	all := rec.Port(0)
	require.Len(t, all, 2)
	assert.Equal(t, float64(1), all[0]["payload"])
}

func TestNode_Receive_ConcurrentAccessIsSafe(t *testing.T) {
	n := payloadNode()
	rec := &nodetest.Recorder{}
	var wg sync.WaitGroup
	for i := 0; i < 10; i++ {
		for p := 0; p < 5; p++ {
			wg.Add(1)
			go func(group string, index int) {
				defer wg.Done()
				_ = n.Receive(t.Context(), partsMsg(group, index, 5, float64(index)), rec)
			}(groupName(i), p)
		}
	}
	wg.Wait()
	assert.Equal(t, 50, rec.Len())
}

func groupName(i int) string {
	return "concurrent-group-" + string(rune('a'+i))
}

// Sort keeps parts.property, so a sequence split from msg.payload.items and
// sorted by it is joined back there.
func TestNode_SplitSortJoin_OnNestedProperty(t *testing.T) {
	items := typedvalue.PropertyRef{Type: typedvalue.TypeMsg, Path: "payload.items"}
	msgs := []registry.Msg{{"payload": map[string]any{"items": []any{3.0, 1.0, 2.0}, "id": "x"}}}
	for _, node := range []registry.InputNode{&split.Node{Property: items}, &Node{Property: items}, &join.Node{}} {
		rec := &nodetest.Recorder{}
		for _, m := range msgs {
			require.NoError(t, node.Receive(context.Background(), m, rec))
		}
		msgs = rec.Port(0)
	}
	require.Len(t, msgs, 1)
	assert.Equal(t, map[string]any{"items": []any{1.0, 2.0, 3.0}, "id": "x"}, msgs[0]["payload"])
}
