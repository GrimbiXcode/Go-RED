package typedvalue

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestParsePath(t *testing.T) {
	cases := map[string][]Segment{
		"":                      nil,
		"payload":               {{Key: "payload"}},
		"payload.a.b":           {{Key: "payload"}, {Key: "a"}, {Key: "b"}},
		"payload.items[0].name": {{Key: "payload"}, {Key: "items"}, {Index: 0, IsIndex: true}, {Key: "name"}},
		`a["b c"]['d.e'][12]`:   {{Key: "a"}, {Key: "b c"}, {Key: "d.e"}, {Index: 12, IsIndex: true}},
		`a["q\"x"]`:             {{Key: "a"}, {Key: `q"x`}},
		"my-key":                {{Key: "my-key"}},
	}
	for in, want := range cases {
		got, err := ParsePath(in)
		require.NoError(t, err, in)
		assert.Equal(t, want, got, in)
	}
	for _, bad := range []string{"a..b", ".a", "a.", "[0]", "a[", "a[x]", "a[-1]", `a["x]`, "a.[0]", "a[0]b", `a"b`} {
		_, err := ParsePath(bad)
		assert.Error(t, err, bad)
	}
}

func TestMessagePathsWithIndexes(t *testing.T) {
	msg := map[string]interface{}{
		"payload": map[string]interface{}{
			"items": []interface{}{map[string]interface{}{"name": "a"}, "b"},
		},
	}
	r := PropertyResolver{Message: msg}

	v, ok := PropertyRef{Type: TypeMsg, Path: "payload.items[0].name"}.Get(r)
	assert.True(t, ok)
	assert.Equal(t, "a", v)
	_, ok = PropertyRef{Type: TypeMsg, Path: "payload.items[5]"}.Get(r)
	assert.False(t, ok)
	_, ok = PropertyRef{Type: TypeMsg, Path: "payload.items.name"}.Get(r)
	assert.False(t, ok)

	require.NoError(t, PropertyRef{Type: TypeMsg, Path: "payload.items[1]"}.Set(r, "B"))
	require.NoError(t, PropertyRef{Type: TypeMsg, Path: "payload.items[3].x"}.Set(r, 1))
	require.NoError(t, PropertyRef{Type: TypeMsg, Path: `out["a b"][1]`}.Set(r, true))
	assert.Equal(t, []interface{}{map[string]interface{}{"name": "a"}, "B", nil, map[string]interface{}{"x": 1}}, msg["payload"].(map[string]interface{})["items"])
	assert.Equal(t, map[string]interface{}{"a b": []interface{}{nil, true}}, msg["out"])

	require.NoError(t, PropertyRef{Type: TypeMsg, Path: "payload.items[0]"}.Delete(r))
	assert.Len(t, msg["payload"].(map[string]interface{})["items"], 3)

	assert.Error(t, PropertyRef{Type: TypeMsg, Path: ""}.Set(r, 1))
	assert.Error(t, PropertyRef{Type: TypeMsg, Path: "a..b"}.Set(r, 1))
}

func TestContextKeysWithIndexesCopyOnWrite(t *testing.T) {
	store := mapStore{}
	r := PropertyResolver{FlowContext: store}
	shared := []interface{}{1.0, 2.0}
	store["list"] = shared

	require.NoError(t, PropertyRef{Type: TypeFlow, Path: "list[1]"}.Set(r, 20.0))
	assert.Equal(t, []interface{}{1.0, 2.0}, shared, "the old value is not changed")
	assert.Equal(t, []interface{}{1.0, 20.0}, store["list"])

	v, ok := PropertyRef{Type: TypeFlow, Path: "list[1]"}.Get(r)
	assert.True(t, ok)
	assert.Equal(t, 20.0, v)

	before := store["list"]
	require.NoError(t, PropertyRef{Type: TypeFlow, Path: "list[0]"}.Delete(r))
	assert.Equal(t, []interface{}{20.0}, store["list"])
	assert.Equal(t, []interface{}{1.0, 20.0}, before)

	require.NoError(t, PropertyRef{Type: TypeFlow, Path: "list[9]"}.Delete(r))
	assert.Equal(t, []interface{}{20.0}, store["list"])
}
