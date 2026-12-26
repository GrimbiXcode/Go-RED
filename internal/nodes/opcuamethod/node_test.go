package opcuamethod

import (
	"sync/atomic"
	"testing"

	"github.com/gopcua/opcua/ua"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/GrimbiXcode/Go-RED/internal/nodes/nodetest"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/opcuaendpoint/endpointtest"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

func node(t *testing.T) *Node {
	n := &Node{}
	require.NoError(t, n.SetConfig(map[string]any{"endpoint": "plc", "nodeId": endpointtest.ID("Add")}))
	return n
}

func TestCall(t *testing.T) {
	f := endpointtest.New(t, map[string]any{"methods": true})
	msg, err := nodetest.Single(t, f.Context(), node(t), registry.Msg{"payload": map[string]any{"a": 1.0, "b": 2.0}})
	require.NoError(t, err)
	assert.Equal(t, 3.0, msg["payload"], "the only result")
	assert.Equal(t, []string{"green called"}, f.Statuses())
	_, err = nodetest.Single(t, f.Context(), node(t), registry.Msg{"payload": 1.0})
	assert.EqualError(t, err, "opcua method: the method takes 2 arguments: a, b")
	f.OnCall(func(float64, float64) (float64, ua.StatusCode) { return 0, ua.StatusBadNotExecutable })
	_, err = nodetest.Single(t, f.Context(), node(t), registry.Msg{"payload": []any{1.0, 2.0}})
	assert.ErrorContains(t, err, "the method cannot be called now")

	// Whether the server did it is not known, so nothing may repeat it.
	var calls atomic.Int32
	f.OnCall(func(float64, float64) (float64, ua.StatusCode) {
		calls.Add(1)
		f.Stop()
		return 0, ua.StatusOK
	})
	_, err = nodetest.Single(t, f.Context(), node(t), registry.Msg{"payload": []any{1.0, 2.0}})
	assert.ErrorContains(t, err, "may have carried it out")
	assert.True(t, registry.IsPermanent(err))
	assert.EqualValues(t, 1, calls.Load())
}

func TestCallIsOffAtFirst(t *testing.T) {
	f := endpointtest.New(t, nil)
	f.OnCall(func(float64, float64) (float64, ua.StatusCode) { t.Error("called"); return 0, ua.StatusOK })
	_, err := nodetest.Single(t, f.Context(), node(t), registry.Msg{"payload": []any{1.0, 2.0}})
	assert.ErrorContains(t, err, "switched off")
	require.NoError(t, node(t).Start(f.Context(), nil))
	assert.Equal(t, []string{"red calling is not allowed"}, f.Statuses())
	assert.ErrorContains(t, (&Node{}).SetConfig(map[string]any{"endpoint": "p"}), "a node ID is missing")
}
