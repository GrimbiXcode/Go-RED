package registry

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestOutputPortIDs(t *testing.T) {
	in := []Port{{ID: "input"}}
	cases := map[string]struct {
		meta   NodeMetadata
		config map[string]any
		want   []string
	}{
		"declared outputs in order": {
			NodeMetadata{Inputs: in, Outputs: []Port{{ID: "output"}, {ID: "error"}}}, nil,
			[]string{"output", "error"},
		},
		"sink without outputs": {NodeMetadata{Inputs: in}, nil, []string{}},
		"no ports at all":      {NodeMetadata{}, nil, []string{"output"}},
		"outputsFrom array": {
			NodeMetadata{Inputs: in, OutputsFrom: &OutputsFrom{Property: "rules"}},
			map[string]any{"rules": []any{"a", "b", "c"}},
			[]string{"0", "1", "2"},
		},
		"outputsFrom number": {
			NodeMetadata{Inputs: in, OutputsFrom: &OutputsFrom{Property: "outputs", Min: 1}},
			map[string]any{"outputs": float64(3)},
			[]string{"0", "1", "2"},
		},
		"outputsFrom number missing uses min": {
			NodeMetadata{Inputs: in, OutputsFrom: &OutputsFrom{Property: "outputs", Min: 1}},
			map[string]any{},
			[]string{"0"},
		},
		"outputsFrom number zero wins over min": {
			NodeMetadata{Inputs: in, OutputsFrom: &OutputsFrom{Property: "outputs", Min: 1}},
			map[string]any{"outputs": float64(0)},
			[]string{},
		},
		"outputsFrom below min": {
			NodeMetadata{Inputs: in, OutputsFrom: &OutputsFrom{Property: "rules", Min: 2}},
			map[string]any{},
			[]string{"0", "1"},
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			assert.Equal(t, tc.want, OutputPortIDs(tc.meta, tc.config))
		})
	}
}

func TestCloneMsgIsDeep(t *testing.T) {
	handle := &struct{ n int }{1}
	msg := Msg{
		"payload": map[string]any{"list": []any{1.0, map[string]any{"x": "y"}}},
		"bytes":   []byte("abc"),
		"handle":  handle,
		"strings": []string{"a"},
		"headers": map[string]string{"k": "v"},
	}
	c := CloneMsg(msg)
	require.Equal(t, msg, c)

	c["payload"].(map[string]any)["list"].([]any)[1].(map[string]any)["x"] = "changed"
	c["bytes"].([]byte)[0] = 'X'
	c["strings"].([]string)[0] = "b"
	c["headers"].(map[string]string)["k"] = "w"

	assert.Equal(t, "y", msg["payload"].(map[string]any)["list"].([]any)[1].(map[string]any)["x"])
	assert.Equal(t, []byte("abc"), msg["bytes"])
	assert.Equal(t, []string{"a"}, msg["strings"])
	assert.Equal(t, "v", msg["headers"].(map[string]string)["k"])
	assert.Same(t, handle, c["handle"])
	assert.Nil(t, CloneMsg(nil))
}

func TestDefer(t *testing.T) {
	t.Run("without an engine it is a no-op", func(t *testing.T) {
		done := Defer(context.Background())
		assert.NotPanics(t, func() { done(errors.New("x")) })
	})

	t.Run("with an execution it returns the engine's completion", func(t *testing.T) {
		var got error
		calls := 0
		ctx := WithExecution(context.Background(), Execution{Defer: func() func(error) {
			calls++
			return func(err error) { got = err }
		}})
		done := Defer(ctx)
		done(errors.New("late"))
		assert.EqualError(t, got, "late")
		assert.Equal(t, 1, calls)
	})
}
