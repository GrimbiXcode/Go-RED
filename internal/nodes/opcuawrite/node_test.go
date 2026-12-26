package opcuawrite

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/GrimbiXcode/Go-RED/internal/nodes/nodetest"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/opcuaendpoint"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/opcuaendpoint/endpointtest"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

func node(t *testing.T, config map[string]any) *Node {
	n := &Node{}
	config["endpoint"] = "plc"
	require.NoError(t, n.SetConfig(config))
	return n
}

func TestWrite(t *testing.T) {
	f := endpointtest.New(t, map[string]any{"writes": "values"})
	write := func(config map[string]any, msg registry.Msg) error {
		rec, err := nodetest.Run(f.Context(), node(t, config), msg)
		assert.Equal(t, err == nil, rec.Len() == 1, "sent on once it is written")
		return err
	}
	require.NoError(t, write(map[string]any{}, registry.Msg{"payload": map[string]any{"speed": 2.5, "count": 8.0}}))
	assert.Equal(t, float32(2.5), f.Get("Speed"))
	assert.Equal(t, int32(8), f.Get("Count"))
	require.NoError(t, write(map[string]any{}, registry.Msg{"payload": 9.0, "topic": "count"}))
	assert.Equal(t, int32(9), f.Get("Count"))
	require.NoError(t, write(map[string]any{"names": []any{"speed"}}, registry.Msg{"payload": 3.0, "topic": "anything"}))
	assert.Equal(t, float32(3), f.Get("Speed"))

	for text, c := range map[string]struct {
		config map[string]any
		msg    registry.Msg
	}{
		"count: needs a whole number":             {map[string]any{}, registry.Msg{"payload": map[string]any{"speed": 5.0, "count": 1.5}}},
		`"door" is not a value this node writes`:  {map[string]any{}, registry.Msg{"payload": map[string]any{"speed": 5.0, "door": 1.0}}},
		`"count" is not a value this node writes`: {map[string]any{"names": []any{"speed"}}, registry.Msg{"payload": map[string]any{"count": 1.0}}},
		"or msg.topic the name of the value":      {map[string]any{}, registry.Msg{"payload": 5.0}},
		"msg.payload has no values":               {map[string]any{}, registry.Msg{"payload": map[string]any{}}},
		"lets flows write its named values only":  {map[string]any{"what": "node", "nodeId": endpointtest.ID("Text")}, registry.Msg{"payload": "x"}},
	} {
		assert.ErrorContains(t, write(c.config, c.msg), text)
	}
	assert.Equal(t, float32(3), f.Get("Speed"), "nothing was written")
	assert.Equal(t, "hello", f.Get("Text"))
}

func TestWriteAnyNode(t *testing.T) {
	f := endpointtest.New(t, map[string]any{"writes": "all"})
	n := node(t, map[string]any{"what": "node", "nodeId": endpointtest.ID("Text")})
	_, err := nodetest.Run(f.Context(), n, registry.Msg{"payload": "x"})
	require.NoError(t, err)
	assert.Equal(t, "x", f.Get("Text"))
	_, err = nodetest.Run(f.Context(), n, registry.Msg{"payload": 5.0, "nodeId": endpointtest.ID("Fixed")})
	assert.ErrorContains(t, err, "BadNotWritable")
}

// Nothing may be written until somebody allows it.
func TestWriteIsOffAtFirst(t *testing.T) {
	f := endpointtest.New(t, nil)
	_, err := nodetest.Run(f.Context(), node(t, map[string]any{}), registry.Msg{"payload": map[string]any{"speed": 2.0}})
	assert.ErrorIs(t, err, opcuaendpoint.ErrReadOnly)
	assert.Equal(t, float32(1.5), f.Get("Speed"))
	require.NoError(t, node(t, map[string]any{}).Start(f.Context(), nil))
	assert.Equal(t, []string{"red writing is not allowed"}, f.Statuses())
}
