package base

import (
	"context"
	"testing"

	"github.com/GrimbiXcode/Go-RED/internal/registry"
	"github.com/GrimbiXcode/Go-RED/internal/typedvalue"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRuntime(t *testing.T) {
	rt := registry.NewNodeRuntime(registry.RuntimeOptions{FlowID: "f1", NodeID: "n1"})

	t.Run("finds the embedded runtime", func(t *testing.T) {
		got, ok := Runtime(registry.WithRuntime(context.Background(), rt))
		require.True(t, ok)
		assert.Same(t, rt, got)
	})
	t.Run("plain context has no runtime", func(t *testing.T) {
		got, ok := Runtime(context.Background())
		assert.False(t, ok)
		assert.Nil(t, got)
	})
	t.Run("nil has no runtime", func(t *testing.T) {
		got, ok := Runtime(nil) //nolint:staticcheck // nil is what a careless caller passes
		assert.False(t, ok)
		assert.Nil(t, got)
	})
}

func TestResolvers(t *testing.T) {
	msg := map[string]interface{}{"payload": "hi"}

	t.Run("without a runtime only the message is available", func(t *testing.T) {
		vr, pr := Resolvers(context.Background(), msg)
		assert.Equal(t, msg, vr.Message)
		assert.Nil(t, vr.FlowContext)
		assert.Nil(t, vr.GlobalContext)
		assert.Equal(t, msg, pr.Message)
		assert.Nil(t, pr.FlowContext)
		assert.Nil(t, pr.GlobalContext)

		_, err := typedvalue.Value{Type: typedvalue.TypeFlow, Value: "k"}.Resolve(vr)
		assert.Error(t, err, "flow context must be reported as unavailable")
	})

	t.Run("with a runtime the stores are wired in", func(t *testing.T) {
		flow := registry.NewMemoryContext()
		global := registry.NewMemoryContext()
		flow.Set("k", "flow-value")
		global.Set("k", "global-value")
		rt := registry.NewNodeRuntime(registry.RuntimeOptions{FlowContext: flow, GlobalContext: global})
		ctx := registry.WithRuntime(context.Background(), rt)

		vr, pr := Resolvers(ctx, msg)
		got, err := typedvalue.Value{Type: typedvalue.TypeFlow, Value: "k"}.Resolve(vr)
		require.NoError(t, err)
		assert.Equal(t, "flow-value", got)
		got, err = typedvalue.Value{Type: typedvalue.TypeGlobal, Value: "k"}.Resolve(vr)
		require.NoError(t, err)
		assert.Equal(t, "global-value", got)

		require.NoError(t, typedvalue.PropertyRef{Type: typedvalue.TypeFlow, Path: "w"}.Set(pr, 1))
		v, ok := flow.Get("w")
		require.True(t, ok)
		assert.Equal(t, 1, v)
	})

	t.Run("nil stores on the runtime stay nil interfaces", func(t *testing.T) {
		rt := registry.NewNodeRuntime(registry.RuntimeOptions{FlowID: "f1", NodeID: "n1"})
		vr, pr := Resolvers(registry.WithRuntime(context.Background(), rt), msg)
		assert.Nil(t, vr.FlowContext)
		assert.Nil(t, vr.GlobalContext)
		assert.Nil(t, pr.FlowContext)
		assert.Nil(t, pr.GlobalContext)
		assert.Error(t, typedvalue.PropertyRef{Type: typedvalue.TypeGlobal, Path: "w"}.Set(pr, 1))
	})

	t.Run("env values use the runtime's environment", func(t *testing.T) {
		rt := registry.NewNodeRuntime(registry.RuntimeOptions{Env: func(name string) (string, bool) {
			return "flow:" + name, true
		}})
		r := Resolver(registry.WithRuntime(context.Background(), rt), msg)
		got, err := typedvalue.Value{Type: typedvalue.TypeEnv, Value: "HOST"}.Resolve(r)
		require.NoError(t, err)
		assert.Equal(t, "flow:HOST", got)
	})

	t.Run("Resolver returns the value resolver alone", func(t *testing.T) {
		flow := registry.NewMemoryContext()
		flow.Set("k", "v")
		rt := registry.NewNodeRuntime(registry.RuntimeOptions{FlowContext: flow})
		r := Resolver(registry.WithRuntime(context.Background(), rt), msg)
		got, err := typedvalue.Value{Type: typedvalue.TypeFlow, Value: "k"}.Resolve(r)
		require.NoError(t, err)
		assert.Equal(t, "v", got)
		assert.Nil(t, r.GlobalContext)
	})
}

func TestResolversNamedStores(t *testing.T) {
	flow, file := registry.NewMemoryContext(), registry.NewMemoryContext()
	rt := registry.NewNodeRuntime(registry.RuntimeOptions{
		FlowContext: flow,
		Context: func(scope registry.ContextScope, store string) registry.ContextStore {
			if store == "file" && scope == registry.ContextScopeFlow {
				return file
			}
			return nil
		},
	})
	vr, pr := Resolvers(registry.WithRuntime(context.Background(), rt), map[string]interface{}{})
	require.NoError(t, typedvalue.PropertyRef{Type: typedvalue.TypeFlow, Path: "#:(file)::n"}.Set(pr, 1.0))
	v, ok := file.Get("n")
	assert.True(t, ok)
	assert.Equal(t, 1.0, v)
	got, err := typedvalue.Value{Type: typedvalue.TypeFlow, Value: "#:(file)::n"}.Resolve(vr)
	require.NoError(t, err)
	assert.Equal(t, 1.0, got)
	assert.Empty(t, flow.Keys())
}
