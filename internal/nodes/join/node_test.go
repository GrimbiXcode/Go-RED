package join

import (
	"sync"
	"testing"

	"github.com/GrimbiXcode/Go-RED/internal/nodes/nodetest"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/split"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
	"github.com/GrimbiXcode/Go-RED/internal/typedvalue"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func partsMsg(id string, index, count int, partType string, payload interface{}, extra map[string]interface{}) map[string]interface{} {
	parts := map[string]interface{}{"id": id, "index": float64(index), "count": float64(count), "type": partType}
	for k, v := range extra {
		parts[k] = v
	}
	return map[string]interface{}{"payload": payload, "parts": parts}
}

func TestNode_Receive_MissingPartsErrors(t *testing.T) {
	n := &Node{}
	_, err := nodetest.Ports(nil, n, map[string]interface{}{"payload": "x"})
	assert.Error(t, err)
}

func TestNode_Receive_IncompleteGroupSendsNothing(t *testing.T) {
	n := &Node{}
	outputs, err := nodetest.Ports(nil, n, partsMsg("g1", 0, 3, "array", "a", nil))
	require.NoError(t, err)
	assert.Empty(t, outputs)
}

func TestNode_Receive_ArrayReassembly(t *testing.T) {
	n := &Node{}
	_, err := nodetest.Ports(nil, n, partsMsg("g1", 0, 3, "array", "a", nil))
	require.NoError(t, err)
	_, err = nodetest.Ports(nil, n, partsMsg("g1", 1, 3, "array", "b", nil))
	require.NoError(t, err)
	outputs, err := nodetest.Ports(nil, n, partsMsg("g1", 2, 3, "array", "c", nil))
	require.NoError(t, err)

	require.Contains(t, outputs, "0")
	assert.Equal(t, []interface{}{"a", "b", "c"}, outputs["0"]["payload"])
	_, hasParts := outputs["0"]["parts"]
	assert.False(t, hasParts, "the reassembled message should not carry parts metadata")
}

func TestNode_Receive_ArrayReassembly_OutOfOrderArrival(t *testing.T) {
	n := &Node{}
	_, _ = nodetest.Ports(nil, n, partsMsg("g1", 2, 3, "array", "c", nil))
	_, _ = nodetest.Ports(nil, n, partsMsg("g1", 0, 3, "array", "a", nil))
	outputs, err := nodetest.Ports(nil, n, partsMsg("g1", 1, 3, "array", "b", nil))
	require.NoError(t, err)
	assert.Equal(t, []interface{}{"a", "b", "c"}, outputs["0"]["payload"])
}

func TestNode_Receive_StringReassembly(t *testing.T) {
	n := &Node{}
	_, _ = nodetest.Ports(nil, n, partsMsg("g1", 0, 2, "string", "a", map[string]interface{}{"ch": ","}))
	outputs, err := nodetest.Ports(nil, n, partsMsg("g1", 1, 2, "string", "b", map[string]interface{}{"ch": ","}))
	require.NoError(t, err)
	assert.Equal(t, "a,b", outputs["0"]["payload"])
}

func TestNode_Receive_ObjectReassembly(t *testing.T) {
	n := &Node{}
	_, _ = nodetest.Ports(nil, n, partsMsg("g1", 0, 2, "object", 1, map[string]interface{}{"key": "a"}))
	outputs, err := nodetest.Ports(nil, n, partsMsg("g1", 1, 2, "object", 2, map[string]interface{}{"key": "b"}))
	require.NoError(t, err)
	assert.Equal(t, map[string]interface{}{"a": 1, "b": 2}, outputs["0"]["payload"])
}

func TestNode_Receive_IndependentGroupsDoNotInterfere(t *testing.T) {
	n := &Node{}
	_, err := nodetest.Ports(nil, n, partsMsg("g1", 0, 1, "array", "g1-a", nil))
	require.NoError(t, err)
	outputs, err := nodetest.Ports(nil, n, partsMsg("g2", 0, 1, "array", "g2-a", nil))
	require.NoError(t, err)
	assert.Equal(t, []interface{}{"g2-a"}, outputs["0"]["payload"])
}

func TestNode_Receive_GroupIsClearedAfterCompletion(t *testing.T) {
	n := &Node{}
	_, _ = nodetest.Ports(nil, n, partsMsg("g1", 0, 1, "array", "a", nil))
	n.mu.Lock()
	_, exists := n.groups["g1"]
	n.mu.Unlock()
	assert.False(t, exists)
}

func TestNode_Receive_ConcurrentAccessIsSafe(t *testing.T) {
	n := &Node{}
	var wg sync.WaitGroup
	for i := 0; i < 10; i++ {
		for p := 0; p < 5; p++ {
			wg.Add(1)
			go func(group string, index int) {
				defer wg.Done()
				_, _ = nodetest.Ports(nil, n, partsMsg(group, index, 5, "array", index, nil))
			}(groupName(i), p)
		}
	}
	wg.Wait()
}

func groupName(i int) string {
	return "concurrent-group-" + string(rune('a'+i))
}

func TestNode_Receive_ReassemblesWhatSplitProduced(t *testing.T) {
	for path, input := range map[string]registry.Msg{
		"payload":       {"payload": []any{1.0, 2.0, 3.0}},
		"payload.items": {"payload": map[string]any{"items": []any{"a", "b"}, "n": 1.0}},
		"text":          {"text": "l1\nl2\nl3", "payload": "keep"},
		"data.obj":      {"data": map[string]any{"obj": map[string]any{"x": 1.0, "y": 2.0}}},
	} {
		t.Run(path, func(t *testing.T) {
			s := &split.Node{Property: typedvalue.PropertyRef{Type: typedvalue.TypeMsg, Path: path}}
			rec, err := nodetest.Run(nil, s, registry.CloneMsg(input))
			require.NoError(t, err)
			j := &Node{}
			var joined registry.Msg
			for _, p := range rec.Port(0) {
				out, err := nodetest.Single(t, nil, j, p)
				require.NoError(t, err)
				if out != nil {
					joined = out
				}
			}
			assert.Equal(t, input, joined)
		})
	}
}

// A source that reads until there is no more only knows the length with the
// last part, which need not arrive last.
func TestNode_Receive_Buffers(t *testing.T) {
	splitter := &split.Node{}
	require.NoError(t, splitter.SetConfig(map[string]any{"separator": ","}))
	parts := &nodetest.Recorder{}
	require.NoError(t, splitter.Receive(nodetest.Context(nil), registry.Msg{"payload": []byte("\xff,b")}, parts))
	require.Equal(t, 2, parts.Len())
	n, joined := &Node{}, &nodetest.Recorder{}
	for _, part := range parts.All() {
		assert.IsType(t, []byte{}, part.Msg["payload"])
		require.NoError(t, n.Receive(nodetest.Context(nil), part.Msg, joined))
	}
	assert.Equal(t, []byte("\xff,b"), joined.Last()["payload"])
}

func TestNode_Receive_LengthComesWithTheLastPart(t *testing.T) {
	for _, order := range [][3]int{{0, 1, 2}, {2, 0, 1}, {0, 2, 1}} {
		n := &Node{}
		var out map[string]registry.Msg
		for i, index := range order {
			count := 0
			if index == 2 {
				count = 3
			}
			var err error
			out, err = nodetest.Ports(nil, n, partsMsg("g", index, count, "array", float64(index), nil))
			require.NoError(t, err)
			assert.Equal(t, i == 2, len(out) == 1, "%v at %d", order, i)
		}
		assert.Equal(t, []interface{}{0.0, 1.0, 2.0}, out["0"]["payload"], "%v", order)
	}
}
