package split

import (
	"context"
	"testing"

	"github.com/GrimbiXcode/Go-RED/internal/nodes/nodetest"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
	"github.com/GrimbiXcode/Go-RED/internal/typedvalue"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestNode_ConfigRoundTrip(t *testing.T) {
	n := &Node{}
	require.NoError(t, n.SetConfig(map[string]interface{}{"mode": "array", "separator": ";"}))
	assert.Equal(t, "array", n.Mode)
	assert.Equal(t, ";", n.Separator)
}

func TestNode_SetConfig_Defaults(t *testing.T) {
	n := &Node{}
	require.NoError(t, n.SetConfig(map[string]interface{}{}))
	assert.Equal(t, typedvalue.PropertyRef{Type: typedvalue.TypeMsg, Path: "payload"}, n.Property)
}

func TestNode_Validate(t *testing.T) {
	assert.Error(t, (&Node{Mode: "bogus"}).Validate())
	assert.NoError(t, (&Node{Mode: "array"}).Validate())
}

var payload = typedvalue.PropertyRef{Type: typedvalue.TypeMsg, Path: "payload"}

// run splits msg and returns every message sent, all of which must be on
// port 0.
func run(t *testing.T, n *Node, msg registry.Msg) ([]registry.Msg, error) {
	t.Helper()
	rec, err := nodetest.Run(context.Background(), n, msg)
	for _, s := range rec.All() {
		require.Equal(t, 0, s.Port)
	}
	return rec.Port(0), err
}

func parts(m registry.Msg) map[string]any { return m["parts"].(map[string]any) }

func TestNode_ArrayMode(t *testing.T) {
	out, err := run(t, &Node{Property: payload, Mode: "array"}, registry.Msg{"payload": []any{"a", "b", "c"}, "topic": "t"})
	require.NoError(t, err)
	require.Len(t, out, 3)
	for i, want := range []string{"a", "b", "c"} {
		assert.Equal(t, want, out[i]["payload"])
		assert.Equal(t, "t", out[i]["topic"])
		assert.Equal(t, float64(i), parts(out[i])["index"])
		assert.Equal(t, float64(3), parts(out[i])["count"])
		assert.Equal(t, "array", parts(out[i])["type"])
		assert.Equal(t, parts(out[0])["id"], parts(out[i])["id"], "all parts share the group id")
	}
}

func TestNode_StringMode(t *testing.T) {
	out, err := run(t, &Node{Property: payload, Mode: "string", Separator: ","}, registry.Msg{"payload": "a,b,c"})
	require.NoError(t, err)
	require.Len(t, out, 3)
	assert.Equal(t, "c", out[2]["payload"])
	assert.Equal(t, ",", parts(out[0])["ch"])

	out, err = run(t, &Node{Property: payload, Mode: "string"}, registry.Msg{"payload": "a\nb"})
	require.NoError(t, err)
	require.Len(t, out, 2, "newline is the default separator")
	assert.Equal(t, "b", out[1]["payload"])
}

func TestNode_ObjectMode(t *testing.T) {
	out, err := run(t, &Node{Property: payload, Mode: "object"}, registry.Msg{"payload": map[string]any{"a": 1, "b": 2}})
	require.NoError(t, err)
	require.Len(t, out, 2)
	assert.Equal(t, "a", out[0]["topic"])
	assert.Equal(t, 1, out[0]["payload"])
	assert.Equal(t, "b", out[1]["topic"])
	assert.Equal(t, "a", parts(out[0])["key"])
}

func TestNode_AutoDetectMode(t *testing.T) {
	out, err := run(t, &Node{Property: payload}, registry.Msg{"payload": []any{"x"}})
	require.NoError(t, err)
	require.Len(t, out, 1)
	assert.Equal(t, "array", parts(out[0])["type"])

	_, err = run(t, &Node{Property: payload}, registry.Msg{"payload": 1.0})
	assert.Error(t, err, "a number cannot be split")
}

func TestNode_EdgeCases(t *testing.T) {
	out, err := run(t, &Node{Property: payload, Mode: "array"}, registry.Msg{"payload": []any{}})
	require.NoError(t, err)
	assert.Empty(t, out, "an empty array sends nothing")

	_, err = run(t, &Node{Property: payload, Mode: "array"}, registry.Msg{})
	assert.Error(t, err, "missing property")

	_, err = run(t, &Node{Property: payload, Mode: "array"}, registry.Msg{"payload": "not an array"})
	assert.Error(t, err, "type mismatch")
}

func TestNode_PartsDoNotShareNestedValues(t *testing.T) {
	out, err := run(t, &Node{Property: payload, Mode: "array"}, registry.Msg{"payload": []any{1.0, 2.0}, "meta": map[string]any{"k": "v"}})
	require.NoError(t, err)
	out[0]["meta"].(map[string]any)["k"] = "changed"
	assert.Equal(t, "v", out[1]["meta"].(map[string]any)["k"])
}

func TestNode_StringMode_EscapedSeparator(t *testing.T) {
	for _, separator := range []string{`\n`, "\n", ""} {
		out, err := run(t, &Node{Property: payload, Separator: separator}, registry.Msg{"payload": "a\nb"})
		require.NoError(t, err)
		require.Len(t, out, 2, "separator %q", separator)
		assert.Equal(t, "b", out[1]["payload"])
	}
}

func TestNode_WritesElementsBackIntoTheProperty(t *testing.T) {
	ref := func(path string) typedvalue.PropertyRef {
		return typedvalue.PropertyRef{Type: typedvalue.TypeMsg, Path: path}
	}
	t.Run("nested", func(t *testing.T) {
		sent, err := run(t, &Node{Property: ref("payload.items")}, registry.Msg{
			"payload": map[string]any{"items": []any{1, 2, 3}, "name": "batch"}, "topic": "t"})
		require.NoError(t, err)
		require.Len(t, sent, 3)
		for i, msg := range sent {
			assert.Equal(t, map[string]any{"items": i + 1, "name": "batch"}, msg["payload"], "part %d", i)
			assert.Equal(t, "t", msg["topic"])
			assert.Equal(t, "payload.items", parts(msg)["property"])
		}
	})
	t.Run("another top-level property leaves the payload alone", func(t *testing.T) {
		sent, err := run(t, &Node{Property: ref("lines"), Separator: ","}, registry.Msg{"lines": "x,y", "payload": "keep"})
		require.NoError(t, err)
		require.Len(t, sent, 2)
		assert.Equal(t, "y", sent[1]["lines"])
		assert.Equal(t, "keep", sent[1]["payload"])
	})
	t.Run("object", func(t *testing.T) {
		sent, err := run(t, &Node{Property: ref("data")}, registry.Msg{"data": map[string]any{"a": 1, "b": 2}})
		require.NoError(t, err)
		require.Len(t, sent, 2)
		assert.Equal(t, 2, sent[1]["data"])
		assert.Equal(t, "b", parts(sent[1])["key"])
	})
	t.Run("a context property goes to the payload", func(t *testing.T) {
		flow := registry.NewMemoryContext()
		flow.Set("list", []any{"a", "b"})
		rec := &nodetest.Recorder{}
		ctx := nodetest.Context(nodetest.Runtime(rec, registry.RuntimeOptions{FlowContext: flow}))
		n := &Node{Property: typedvalue.PropertyRef{Type: typedvalue.TypeFlow, Path: "list"}}
		require.NoError(t, n.Receive(ctx, registry.Msg{}, rec))
		sent := rec.Port(0)
		require.Len(t, sent, 2)
		assert.Equal(t, "b", sent[1]["payload"])
		assert.Equal(t, "payload", parts(sent[1])["property"])
		list, _ := flow.Get("list")
		assert.Equal(t, []any{"a", "b"}, list)
	})
}
