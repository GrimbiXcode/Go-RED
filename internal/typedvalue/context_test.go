package typedvalue

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestParseContextKey(t *testing.T) {
	cases := []struct{ in, store, key string }{
		{"counter", "", "counter"},
		{"#:(file)::counter", "file", "counter"},
		{"#:(file)::a.b", "file", "a.b"},
		{"#:(file)counter", "", "#:(file)counter"},
		{"#:()::x", "", "x"},
	}
	for _, tc := range cases {
		store, key := ParseContextKey(tc.in)
		assert.Equal(t, tc.store, store, tc.in)
		assert.Equal(t, tc.key, key, tc.in)
	}
}

func TestNamedStores(t *testing.T) {
	flowDefault, flowFile, global := mapContextAccessor{}, mapContextAccessor{}, mapContextAccessor{}
	stores := func(ty Type, name string) ContextAccessor {
		if name == "file" && ty == TypeFlow {
			return flowFile
		}
		return nil
	}
	pr := PropertyResolver{FlowContext: flowDefault, GlobalContext: global, Stores: stores}

	require.NoError(t, PropertyRef{Type: TypeFlow, Path: "#:(file)::n"}.Set(pr, 1.0))
	require.NoError(t, PropertyRef{Type: TypeFlow, Path: "n"}.Set(pr, 2.0))
	require.NoError(t, PropertyRef{Type: TypeGlobal, Path: "#:(unknown)::g"}.Set(pr, 3.0))
	assert.Equal(t, mapContextAccessor{"n": 1.0}, flowFile)
	assert.Equal(t, mapContextAccessor{"n": 2.0}, flowDefault)
	assert.Equal(t, mapContextAccessor{"g": 3.0}, global, "an unknown store falls back to the default")

	v, ok := PropertyRef{Type: TypeFlow, Path: "#:(file)::n"}.Get(pr)
	assert.True(t, ok)
	assert.Equal(t, 1.0, v)

	r := Resolver{FlowContext: flowDefault, Stores: stores}
	got, err := Value{Type: TypeFlow, Value: "#:(file)::n"}.Resolve(r)
	require.NoError(t, err)
	assert.Equal(t, 1.0, got)

	require.NoError(t, PropertyRef{Type: TypeFlow, Path: "#:(file)::n"}.Delete(pr))
	assert.Empty(t, flowFile)
}

func TestNestedContextKeys(t *testing.T) {
	flow := mapContextAccessor{}
	pr := PropertyResolver{FlowContext: flow}
	ref := PropertyRef{Type: TypeFlow, Path: "cfg.server.port"}

	require.NoError(t, ref.Set(pr, 8080.0))
	first := flow["cfg"]
	assert.Equal(t, map[string]interface{}{"server": map[string]interface{}{"port": 8080.0}}, first)

	require.NoError(t, PropertyRef{Type: TypeFlow, Path: "cfg.server.host"}.Set(pr, "x"))
	assert.Equal(t, map[string]interface{}{"server": map[string]interface{}{"port": 8080.0}}, first, "the old value is not changed in place")

	v, ok := ref.Get(pr)
	assert.True(t, ok)
	assert.Equal(t, 8080.0, v)
	val, err := Value{Type: TypeFlow, Value: "cfg.server.host"}.Resolve(Resolver{FlowContext: flow})
	require.NoError(t, err)
	assert.Equal(t, "x", val)

	require.NoError(t, ref.Delete(pr))
	assert.Equal(t, map[string]interface{}{"server": map[string]interface{}{"host": "x"}}, flow["cfg"])
	require.NoError(t, PropertyRef{Type: TypeFlow, Path: "cfg.missing.deep"}.Delete(pr), "deleting a missing path is a no-op")

	_, ok = PropertyRef{Type: TypeFlow, Path: "cfg.server.host.more"}.Get(pr)
	assert.False(t, ok)
	flow["scalar"] = 1.0
	_, ok = PropertyRef{Type: TypeFlow, Path: "scalar.x"}.Get(pr)
	assert.False(t, ok)
}

func TestReadOnlyGetter(t *testing.T) {
	var g ContextGetter = getterOnly{"k": 1}
	v, err := Value{Type: TypeGlobal, Value: "k"}.Resolve(Resolver{GlobalContext: g})
	require.NoError(t, err)
	assert.Equal(t, 1, v)
	_, err = Value{Type: TypeGlobal, Value: "k"}.Resolve(Resolver{})
	assert.Error(t, err)
}

type getterOnly map[string]interface{}

func (g getterOnly) Get(k string) (interface{}, bool) { v, ok := g[k]; return v, ok }
