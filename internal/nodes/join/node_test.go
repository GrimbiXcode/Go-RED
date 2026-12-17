package join

import (
	"context"
	"sync"
	"testing"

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

func TestNode_ExecuteMulti_MissingPartsErrors(t *testing.T) {
	n := &Node{}
	_, err := n.ExecuteMulti(context.Background(), map[string]interface{}{"payload": "x"})
	assert.Error(t, err)
}

func TestNode_ExecuteMulti_IncompleteGroupSendsNothing(t *testing.T) {
	n := &Node{}
	outputs, err := n.ExecuteMulti(context.Background(), partsMsg("g1", 0, 3, "array", "a", nil))
	require.NoError(t, err)
	assert.Empty(t, outputs)
}

func TestNode_ExecuteMulti_ArrayReassembly(t *testing.T) {
	n := &Node{}
	_, err := n.ExecuteMulti(context.Background(), partsMsg("g1", 0, 3, "array", "a", nil))
	require.NoError(t, err)
	_, err = n.ExecuteMulti(context.Background(), partsMsg("g1", 1, 3, "array", "b", nil))
	require.NoError(t, err)
	outputs, err := n.ExecuteMulti(context.Background(), partsMsg("g1", 2, 3, "array", "c", nil))
	require.NoError(t, err)

	require.Contains(t, outputs, "output")
	assert.Equal(t, []interface{}{"a", "b", "c"}, outputs["output"]["payload"])
	_, hasParts := outputs["output"]["parts"]
	assert.False(t, hasParts, "the reassembled message should not carry parts metadata")
}

func TestNode_ExecuteMulti_ArrayReassembly_OutOfOrderArrival(t *testing.T) {
	n := &Node{}
	_, _ = n.ExecuteMulti(context.Background(), partsMsg("g1", 2, 3, "array", "c", nil))
	_, _ = n.ExecuteMulti(context.Background(), partsMsg("g1", 0, 3, "array", "a", nil))
	outputs, err := n.ExecuteMulti(context.Background(), partsMsg("g1", 1, 3, "array", "b", nil))
	require.NoError(t, err)
	assert.Equal(t, []interface{}{"a", "b", "c"}, outputs["output"]["payload"])
}

func TestNode_ExecuteMulti_StringReassembly(t *testing.T) {
	n := &Node{}
	_, _ = n.ExecuteMulti(context.Background(), partsMsg("g1", 0, 2, "string", "a", map[string]interface{}{"ch": ","}))
	outputs, err := n.ExecuteMulti(context.Background(), partsMsg("g1", 1, 2, "string", "b", map[string]interface{}{"ch": ","}))
	require.NoError(t, err)
	assert.Equal(t, "a,b", outputs["output"]["payload"])
}

func TestNode_ExecuteMulti_ObjectReassembly(t *testing.T) {
	n := &Node{}
	_, _ = n.ExecuteMulti(context.Background(), partsMsg("g1", 0, 2, "object", 1, map[string]interface{}{"key": "a"}))
	outputs, err := n.ExecuteMulti(context.Background(), partsMsg("g1", 1, 2, "object", 2, map[string]interface{}{"key": "b"}))
	require.NoError(t, err)
	assert.Equal(t, map[string]interface{}{"a": 1, "b": 2}, outputs["output"]["payload"])
}

func TestNode_ExecuteMulti_IndependentGroupsDoNotInterfere(t *testing.T) {
	n := &Node{}
	_, err := n.ExecuteMulti(context.Background(), partsMsg("g1", 0, 1, "array", "g1-a", nil))
	require.NoError(t, err)
	outputs, err := n.ExecuteMulti(context.Background(), partsMsg("g2", 0, 1, "array", "g2-a", nil))
	require.NoError(t, err)
	assert.Equal(t, []interface{}{"g2-a"}, outputs["output"]["payload"])
}

func TestNode_ExecuteMulti_GroupIsClearedAfterCompletion(t *testing.T) {
	n := &Node{}
	_, _ = n.ExecuteMulti(context.Background(), partsMsg("g1", 0, 1, "array", "a", nil))
	n.mu.Lock()
	_, exists := n.groups["g1"]
	n.mu.Unlock()
	assert.False(t, exists)
}

func TestNode_Execute_DelegatesToExecuteMulti(t *testing.T) {
	n := &Node{}
	output, err := n.Execute(context.Background(), partsMsg("g1", 0, 1, "array", "a", nil))
	require.NoError(t, err)
	assert.Equal(t, []interface{}{"a"}, output["payload"])
}

func TestNode_ExecuteMulti_ConcurrentAccessIsSafe(t *testing.T) {
	n := &Node{}
	var wg sync.WaitGroup
	for i := 0; i < 10; i++ {
		for p := 0; p < 5; p++ {
			wg.Add(1)
			go func(group string, index int) {
				defer wg.Done()
				_, _ = n.ExecuteMulti(context.Background(), partsMsg(group, index, 5, "array", index, nil))
			}(groupName(i), p)
		}
	}
	wg.Wait()
}

func groupName(i int) string {
	return "concurrent-group-" + string(rune('a'+i))
}

func TestNode_ExecuteMulti_PartsPropertyReadsAndWritesThatProperty(t *testing.T) {
	n := &Node{}
	msg := func(index int, value interface{}) map[string]interface{} {
		return map[string]interface{}{
			"payload": map[string]interface{}{"items": value, "name": "batch"},
			"parts": map[string]interface{}{
				"id": "g1", "index": float64(index), "count": float64(2), "type": "array", "property": "payload.items",
			},
		}
	}
	_, err := n.ExecuteMulti(context.Background(), msg(1, "b"))
	require.NoError(t, err)
	outputs, err := n.ExecuteMulti(context.Background(), msg(0, "a"))
	require.NoError(t, err)

	assert.Equal(t, map[string]interface{}{"items": []interface{}{"a", "b"}, "name": "batch"}, outputs["output"]["payload"])
}

func TestNode_ExecuteMulti_PartsPropertyTopLevelLeavesPayloadAlone(t *testing.T) {
	n := &Node{}
	msg := func(index int, value string) map[string]interface{} {
		return map[string]interface{}{
			"payload": "keep",
			"lines":   value,
			"parts": map[string]interface{}{
				"id": "g1", "index": float64(index), "count": float64(2), "type": "string", "ch": "\n", "property": "lines",
			},
		}
	}
	_, _ = n.ExecuteMulti(context.Background(), msg(0, "x"))
	outputs, err := n.ExecuteMulti(context.Background(), msg(1, "y"))
	require.NoError(t, err)
	assert.Equal(t, "x\ny", outputs["output"]["lines"])
	assert.Equal(t, "keep", outputs["output"]["payload"])
}

func TestNode_ExecuteMulti_ReassemblesWhatSplitProduced(t *testing.T) {
	cases := []struct {
		name  string
		path  string
		input map[string]interface{}
	}{
		{"default payload array", "payload", map[string]interface{}{"payload": []interface{}{1.0, 2.0, 3.0}}},
		{"nested array", "payload.items", map[string]interface{}{"payload": map[string]interface{}{"items": []interface{}{"a", "b"}, "n": 1.0}}},
		{"top-level string", "text", map[string]interface{}{"text": "l1\nl2\nl3", "payload": "keep"}},
		{"nested object", "data.obj", map[string]interface{}{"data": map[string]interface{}{"obj": map[string]interface{}{"x": 1.0, "y": 2.0}}}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var parts []map[string]interface{}
			rt := registry.NewNodeRuntime("f1", "split-1", "split", nil, nil, nil, func(_ string, payload map[string]interface{}) {
				parts = append(parts, payload)
			}, nil)
			s := &split.Node{Property: typedvalue.PropertyRef{Type: typedvalue.TypeMsg, Path: tc.path}}
			out, err := s.ExecuteMulti(registry.WithRuntime(context.Background(), rt), tc.input)
			require.NoError(t, err)
			parts = append([]map[string]interface{}{out["output"]}, parts...)

			j := &Node{}
			var joined map[string]interface{}
			for _, p := range parts {
				res, err := j.ExecuteMulti(context.Background(), p)
				require.NoError(t, err)
				if r, ok := res["output"]; ok {
					joined = r
				}
			}
			require.NotNil(t, joined)
			delete(joined, "topic") // object split sets topic to the key
			assert.Equal(t, tc.input, joined)
		})
	}
}
