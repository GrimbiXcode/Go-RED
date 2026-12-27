package s7plc

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/GrimbiXcode/Go-RED/internal/registry"
	"github.com/GrimbiXcode/Go-RED/internal/s7"
	"github.com/GrimbiXcode/Go-RED/internal/s7/s7test"
)

func TestConfig(t *testing.T) {
	tag := func(fields map[string]any) map[string]any {
		return map[string]any{"host": "plc", "tags": []any{fields}}
	}
	for name, config := range map[string]map[string]any{
		"no host":         {},
		"port":            {"host": "plc", "port": 70000.0},
		"rack":            {"host": "plc", "rack": 8.0},
		"slot":            {"host": "plc", "slot": -1.0},
		"kind":            {"host": "plc", "connectAs": "x"},
		"tsap":            {"host": "plc", "cpu": "tsap", "localTSAP": "01.00", "remoteTSAP": "2"},
		"cpu":             {"host": "plc", "cpu": "x"},
		"writes":          {"host": "plc", "writes": "x"},
		"timeout":         {"host": "plc", "timeoutMs": -1.0},
		"value":           {"host": "plc", "tags": []any{"x"}},
		"value: name":     tag(map[string]any{"address": "MB0"}),
		"value: address":  tag(map[string]any{"name": "a", "address": "XB0"}),
		"value: type":     tag(map[string]any{"name": "a", "address": "DB1.DBW0", "type": "real"}),
		"value: factor 0": tag(map[string]any{"name": "a", "address": "DB1.DBW0", "scale": 0.0}),
		"value: twice":    {"host": "plc", "tags": []any{map[string]any{"name": "a", "address": "MB0"}, map[string]any{"name": "a", "address": "MB1"}}},
	} {
		assert.Error(t, (&Node{}).SetConfig(config), name)
	}
	n := &Node{}
	require.NoError(t, n.SetConfig(map[string]any{"host": "plc", "rack": 1.0, "slot": 2.0, "connectAs": "op"}))
	assert.EqualValues(t, 0x0222, n.settings.remote)
	require.NoError(t, n.SetConfig(map[string]any{"host": "plc", "cpu": "tsap", "localTSAP": "10.00", "remoteTSAP": "2001"}))
	assert.EqualValues(t, []uint16{0x1000, 0x2001}, []uint16{n.settings.local, n.settings.remote})
	assert.Equal(t, "plc:102", n.Target())
	_, err := n.Tags(nil)
	assert.Error(t, err)
}

func TestSharedConnectionAndPermissions(t *testing.T) {
	plc := s7test.New(t, 240)
	plc.SetBlock(1, make([]byte, 10))
	open := func(writes string, extra float64) *Node {
		n := &Node{}
		require.NoError(t, n.SetConfig(map[string]any{"host": "127.0.0.1", "port": float64(plc.Port()), "writes": writes, "timeoutMs": 2000 + extra,
			"tags": []any{map[string]any{"name": "a", "address": "DB1.DBW0"}}}))
		require.NoError(t, n.Open(registry.NewNodeRuntime(registry.RuntimeOptions{})))
		t.Cleanup(func() { _ = n.Close() })
		return n
	}
	off, tags, all, other := open("off", 0), open("tags", 0), open("all", 0), open("all", 1)
	r := s7.Range{Area: s7.DataBlock, DB: 1}
	list, err := tags.Tags([]string{"a"})
	require.NoError(t, err)
	w, err := list[0].Prepare(5.0)
	require.NoError(t, err)

	assert.ErrorIs(t, off.Write(t.Context(), []s7.Write{w}), ErrReadOnly)
	assert.ErrorIs(t, off.WriteRange(t.Context(), r, []byte{1}), ErrReadOnly)
	assert.NoError(t, tags.Write(t.Context(), []s7.Write{w}))
	assert.Error(t, tags.WriteRange(t.Context(), r, []byte{1}))
	assert.NoError(t, all.WriteRange(t.Context(), r, []byte{1}))
	assert.Equal(t, 1, plc.Accepted(), "one connection for equal settings")
	assert.NoError(t, other.WriteRange(t.Context(), r, []byte{2}))
	assert.Equal(t, 2, plc.Accepted())

	require.NoError(t, tags.Close())
	_, err = all.Read(t.Context(), list)
	assert.NoError(t, err, "others still use it")
	require.NoError(t, all.Close())
	require.NoError(t, off.Close())
	require.NoError(t, off.Close(), "twice does no harm")
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	_, err = off.Read(ctx, list)
	assert.Error(t, err)
	_, err = ParseStart("M0.1")
	assert.Error(t, err)
}
