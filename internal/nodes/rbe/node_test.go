package rbe

import (
	"context"
	"sync"
	"testing"

	"github.com/GrimbiXcode/Go-RED/internal/nodes/nodetest"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
	"github.com/GrimbiXcode/Go-RED/internal/typedvalue"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func newRBENode() *Node {
	return &Node{Mode: "rbe", Property: typedvalue.PropertyRef{Type: typedvalue.TypeMsg, Path: "payload"}}
}

func TestNode_SetConfig(t *testing.T) {
	n := &Node{}
	require.NoError(t, n.SetConfig(map[string]interface{}{
		"mode": "deadband", "gap": float64(5), "separateTopics": true,
	}))
	assert.Equal(t, "deadband", n.Mode)
	assert.Equal(t, float64(5), n.Gap)
	assert.True(t, n.SeparateTopics)
}

func TestNode_SetConfig_Defaults(t *testing.T) {
	n := &Node{}
	require.NoError(t, n.SetConfig(map[string]interface{}{}))
	assert.Equal(t, "rbe", n.Mode)
	assert.Equal(t, typedvalue.PropertyRef{Type: typedvalue.TypeMsg, Path: "payload"}, n.Property)
}

func TestNode_Validate(t *testing.T) {
	n := &Node{Mode: "bogus"}
	assert.Error(t, n.Validate())
	n.Mode = "deadband"
	assert.NoError(t, n.Validate())
}

func TestNode_Receive_RBEMode(t *testing.T) {
	n := newRBENode()

	t.Run("first message always passes", func(t *testing.T) {
		outputs, err := nodetest.Ports(context.Background(), n, map[string]interface{}{"payload": float64(1)})
		require.NoError(t, err)
		assert.Contains(t, outputs, "0")
	})

	t.Run("same value again is suppressed", func(t *testing.T) {
		outputs, err := nodetest.Ports(context.Background(), n, map[string]interface{}{"payload": float64(1)})
		require.NoError(t, err)
		assert.Empty(t, outputs)
	})

	t.Run("a changed value passes again", func(t *testing.T) {
		outputs, err := nodetest.Ports(context.Background(), n, map[string]interface{}{"payload": float64(2)})
		require.NoError(t, err)
		assert.Contains(t, outputs, "0")
	})

	t.Run("missing property is suppressed", func(t *testing.T) {
		outputs, err := nodetest.Ports(context.Background(), n, map[string]interface{}{})
		require.NoError(t, err)
		assert.Empty(t, outputs)
	})
}

func TestNode_Receive_DeadbandMode(t *testing.T) {
	n := &Node{Mode: "deadband", Gap: 5, Property: typedvalue.PropertyRef{Type: typedvalue.TypeMsg, Path: "payload"}}

	outputs, err := nodetest.Ports(context.Background(), n, map[string]interface{}{"payload": float64(10)})
	require.NoError(t, err)
	assert.Contains(t, outputs, "0")

	t.Run("a small change under the gap is suppressed", func(t *testing.T) {
		outputs, err := nodetest.Ports(context.Background(), n, map[string]interface{}{"payload": float64(12)})
		require.NoError(t, err)
		assert.Empty(t, outputs)
	})

	t.Run("a change meeting the gap passes", func(t *testing.T) {
		outputs, err := nodetest.Ports(context.Background(), n, map[string]interface{}{"payload": float64(15)})
		require.NoError(t, err)
		assert.Contains(t, outputs, "0")
	})

	t.Run("non-numeric property errors", func(t *testing.T) {
		_, err := nodetest.Ports(context.Background(), n, map[string]interface{}{"payload": "not a number"})
		assert.Error(t, err)
	})
}

func TestNode_Receive_SeparateTopics(t *testing.T) {
	n := &Node{Mode: "rbe", SeparateTopics: true, Property: typedvalue.PropertyRef{Type: typedvalue.TypeMsg, Path: "payload"}}

	outputs, err := nodetest.Ports(context.Background(), n, map[string]interface{}{"payload": float64(1), "topic": "a"})
	require.NoError(t, err)
	assert.Contains(t, outputs, "0")

	t.Run("a different topic with the same value still passes", func(t *testing.T) {
		outputs, err := nodetest.Ports(context.Background(), n, map[string]interface{}{"payload": float64(1), "topic": "b"})
		require.NoError(t, err)
		assert.Contains(t, outputs, "0")
	})

	t.Run("repeating the same topic and value is suppressed", func(t *testing.T) {
		outputs, err := nodetest.Ports(context.Background(), n, map[string]interface{}{"payload": float64(1), "topic": "a"})
		require.NoError(t, err)
		assert.Empty(t, outputs)
	})
}

func TestNode_Receive_ConcurrentAccessIsSafe(t *testing.T) {
	n := newRBENode()
	var wg sync.WaitGroup
	for i := 0; i < 50; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			_, _ = nodetest.Ports(context.Background(), n, map[string]interface{}{"payload": float64(i % 5)})
		}(i)
	}
	wg.Wait()
}

// passed runs values through a node and returns those that pass.
func passed(t *testing.T, config map[string]any, values ...any) []any {
	t.Helper()
	n := &Node{}
	require.NoError(t, n.SetConfig(config))
	out := []any{}
	for _, v := range values {
		msg := registry.Msg{"payload": v}
		if v == "reset" {
			msg = registry.Msg{"reset": true}
		}
		got, err := nodetest.Single(t, context.Background(), n, msg)
		require.NoError(t, err)
		if got != nil {
			out = append(out, got["payload"])
		}
	}
	return out
}

func TestNode_Bands(t *testing.T) {
	for _, tt := range []struct {
		name       string
		config     map[string]any
		values, by []any
	}{
		{"percent of the last that passed", map[string]any{"mode": "deadband", "gap": 10.0, "gapUnit": "percent"},
			[]any{100.0, 109.0, 110.0, 120.0, 121.0, -121.0}, []any{100.0, 110.0, 121.0, -121.0}},
		{"percent of a negative value", map[string]any{"mode": "deadband", "gap": 10.0, "gapUnit": "percent"},
			[]any{-100.0, -95.0, -90.0}, []any{-100.0, -90.0}},
		{"exactly the minimum is blocked", map[string]any{"mode": "deadband", "gap": 2.0, "exclusive": true},
			[]any{1.0, 3.0, 3.5}, []any{1.0, 3.5}},
		{"any change of a number", map[string]any{"mode": "deadband", "gap": 0.0, "exclusive": true},
			[]any{1.0, 1.0, 1.1}, []any{1.0, 1.1}},
		{"a drift does not pass from value to value", map[string]any{"mode": "deadband", "gap": 2.0, "compareWith": "last"},
			[]any{1.0, 2.0, 3.0, 4.0, 6.0}, []any{1.0, 6.0}},
		{"outliers", map[string]any{"mode": "narrowband", "gap": 5.0},
			[]any{20.0, 25.0, 90.0, 24.0, 90.0, 91.0}, []any{20.0, 25.0, 24.0}},
		{"outliers, exactly the maximum is blocked", map[string]any{"mode": "narrowband", "gap": 5.0, "exclusive": true},
			[]any{20.0, 25.0, 24.0}, []any{20.0, 24.0}},
		{"outliers, a jump that lasts", map[string]any{"mode": "narrowband", "gap": 5.0, "compareWith": "last"},
			[]any{20.0, 90.0, 91.0}, []any{20.0, 91.0}},
		{"the first value too", map[string]any{"skipFirst": true},
			[]any{"a", "a", "b", "b", "a"}, []any{"b", "a"}},
		{"the first number too", map[string]any{"mode": "deadband", "gap": 2.0, "skipFirst": true},
			[]any{1.0, 2.0, 3.0}, []any{3.0}},
		{"reset", map[string]any{}, []any{"a", "a", "reset", "a", "a"}, []any{"a", "a"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.by, passed(t, tt.config, tt.values...))
		})
	}
}

func TestNode_ResetOfOneTopic(t *testing.T) {
	n := &Node{}
	require.NoError(t, n.SetConfig(map[string]any{"separateTopics": true}))
	pass := func(msg registry.Msg) bool {
		got, err := nodetest.Single(t, context.Background(), n, msg)
		require.NoError(t, err)
		return got != nil
	}
	assert.True(t, pass(registry.Msg{"topic": "a", "payload": 1.0}))
	assert.True(t, pass(registry.Msg{"topic": "b", "payload": 1.0}))
	assert.False(t, pass(registry.Msg{"topic": "a", "reset": true}))
	assert.True(t, pass(registry.Msg{"topic": "a", "payload": 1.0}))
	assert.False(t, pass(registry.Msg{"topic": "b", "payload": 1.0}))
	assert.True(t, pass(registry.Msg{"topic": "b", "payload": 1.0, "reset": true}))
	assert.False(t, pass(registry.Msg{"reset": true}), "all of them")
	assert.True(t, pass(registry.Msg{"topic": "a", "payload": 1.0}))
}

// What passed belongs to the next node, which may change it.
func TestNode_ComparesWithTheValueAsItWas(t *testing.T) {
	n := &Node{}
	require.NoError(t, n.SetConfig(map[string]any{}))
	got, err := nodetest.Single(t, context.Background(), n, registry.Msg{"payload": map[string]any{"v": 1.0}})
	require.NoError(t, err)
	got["payload"].(map[string]any)["v"] = 2.0
	got, err = nodetest.Single(t, context.Background(), n, registry.Msg{"payload": map[string]any{"v": 1.0}})
	require.NoError(t, err)
	assert.Nil(t, got)
}
