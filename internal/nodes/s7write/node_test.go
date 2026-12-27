package s7write

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/GrimbiXcode/Go-RED/internal/nodes/nodetest"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/s7plc"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
	"github.com/GrimbiXcode/Go-RED/internal/s7/s7test"
)

func setUp(t *testing.T, writes string, config map[string]any) (*s7test.PLC, *Node, context.Context) {
	plc, device, n := s7test.New(t, 240), &s7plc.Node{}, &Node{}
	plc.SetBlock(1, append(make([]byte, 20), 10, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0))
	require.NoError(t, device.SetConfig(map[string]any{"host": "127.0.0.1", "port": float64(plc.Port()), "writes": writes, "timeoutMs": 200.0, "tags": []any{
		map[string]any{"name": "speed", "address": "DB1.DBW0", "type": "int", "scale": 0.1},
		map[string]any{"name": "run", "address": "DB1.DBX2.1"},
		map[string]any{"name": "id", "address": "DB1.4", "type": "lint"},
		map[string]any{"name": "order", "address": "DB1.20", "type": "string", "length": 10.0},
	}}))
	require.NoError(t, device.Open(nil))
	t.Cleanup(func() { _ = device.Close() })
	config["plc"] = "p"
	require.NoError(t, n.SetConfig(config))
	rt := nodetest.Runtime(nil, registry.RuntimeOptions{NodeID: "n", Events: registry.NewEventBus(), GetNode: func(id string) (registry.Node, bool) { return device, id == "p" }})
	return plc, n, nodetest.Context(rt)
}

func TestWriteValues(t *testing.T) {
	plc, n, ctx := setUp(t, "tags", map[string]any{})
	in := registry.Msg{"payload": map[string]any{"speed": 12.3, "run": 1.0, "id": int64(1<<60 + 1), "order": "A-1"}, "keep": 1.0}
	msg, err := nodetest.Single(t, ctx, n, in)
	require.NoError(t, err)
	assert.Equal(t, 1.0, msg["keep"])
	assert.Equal(t, []byte{0, 123, 2, 0, 0x10, 0, 0, 0, 0, 0, 0, 1}, plc.Block(1)[:12])
	assert.Equal(t, []byte{10, 3, 'A', '-', '1'}, plc.Block(1)[20:25])

	_, err = nodetest.Single(t, ctx, n, registry.Msg{"topic": "speed", "payload": "-1.5"})
	require.NoError(t, err)
	assert.Equal(t, []byte{0xff, 0xf1}, plc.Block(1)[:2])

	before := plc.Block(1)
	plc.Requests()
	for _, bad := range []registry.Msg{
		{"payload": 5.0}, {"payload": map[string]any{}}, {"topic": "nix", "payload": 1.0}, {"topic": "run", "payload": 2.0}, {"topic": "speed", "payload": "fast"},
		{"payload": map[string]any{"speed": 1.0, "order": "much too long"}}, {"payload": map[string]any{"run": true, "speed": 1e9}}, {"topic": "order", "payload": 5.0},
	} {
		_, err = nodetest.Run(ctx, n, bad)
		assert.Error(t, err, "%v", bad)
	}
	assert.Equal(t, before, plc.Block(1))
	assert.Empty(t, plc.Requests(), "everything is checked before")
}

func TestOnlyTheNamesOfTheNode(t *testing.T) {
	plc, n, ctx := setUp(t, "tags", map[string]any{"tags": []any{"run"}})
	_, err := nodetest.Run(ctx, n, registry.Msg{"topic": "speed", "payload": true})
	require.NoError(t, err, "the only name counts")
	assert.EqualValues(t, 2, plc.Block(1)[2])
	_, err = nodetest.Run(ctx, n, registry.Msg{"payload": map[string]any{"speed": 1.0}})
	assert.ErrorContains(t, err, "not a value this node writes")
}

func TestPermissions(t *testing.T) {
	plc, n, ctx := setUp(t, "off", map[string]any{})
	_, err := nodetest.Run(ctx, n, registry.Msg{"topic": "speed", "payload": 1.0})
	assert.ErrorIs(t, err, s7plc.ErrReadOnly)
	assert.Zero(t, plc.Accepted())
	_, n, ctx = setUp(t, "tags", map[string]any{"what": "range", "address": "DB1.DBB0"})
	_, err = nodetest.Run(ctx, n, registry.Msg{"payload": []byte{1}})
	assert.ErrorContains(t, err, "named values only")
	plc, n, ctx = setUp(t, "all", map[string]any{"what": "range", "address": "DB1.DBB3"})
	_, err = nodetest.Run(ctx, n, registry.Msg{"payload": []byte{7, 8}})
	require.NoError(t, err)
	assert.Equal(t, []byte{0, 7, 8, 0}, plc.Block(1)[2:6])
	_, err = nodetest.Run(ctx, n, registry.Msg{"payload": "text"})
	assert.ErrorContains(t, err, "buffer")
}

func TestConfig(t *testing.T) {
	for _, config := range []map[string]any{{}, {"plc": "p", "what": "x"}, {"plc": "p", "what": "range"}} {
		assert.Error(t, (&Node{}).SetConfig(config), "%v", config)
	}
}

func TestCancellation(t *testing.T) {
	plc, n, ctx := setUp(t, "tags", map[string]any{})
	plc.OnRequest(func(s7test.Request) s7test.Answer { return s7test.Answer{Silent: true} })
	ctx, cancel := context.WithTimeout(ctx, 30*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, err := nodetest.Run(ctx, n, registry.Msg{"topic": "speed", "payload": 1.0})
	assert.ErrorIs(t, err, context.DeadlineExceeded)
	assert.ErrorContains(t, err, "may have carried out")
	assert.Less(t, time.Since(start), 150*time.Millisecond)
}
