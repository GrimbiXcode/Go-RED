package logixwrite

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/GrimbiXcode/Go-RED/internal/logix"
	"github.com/GrimbiXcode/Go-RED/internal/logix/logixtest"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/logixplc"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/nodetest"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

func setUp(t *testing.T, writes string, config map[string]any) (*logixtest.PLC, *Node, context.Context) {
	plc, device, n := logixtest.New(t, logixtest.Options{Route: logix.Slot(0)}), &logixplc.Node{}, &Node{}
	plc.Set("Speed", 0xc3, 2, 0, 0)
	plc.Set("Word", 0xc4, 4, 1, 0, 0, 0)
	plc.Set("Id", 0xc5, 8, make([]byte, 8)...)
	plc.Set("List", 0xc2, 1, 0, 0, 0)
	plc.SetStructure("Order", 0x0fce, 88, make([]byte, 88)...)
	require.NoError(t, device.SetConfig(map[string]any{"host": "127.0.0.1", "port": float64(plc.Port()), "writes": writes, "timeoutMs": 200.0, "tags": []any{
		map[string]any{"name": "speed", "address": "Speed", "scale": 0.1},
		map[string]any{"name": "run", "address": "Word.1"},
		map[string]any{"name": "id", "address": "Id"},
		map[string]any{"name": "list", "address": "List[1]", "count": 2.0},
		map[string]any{"name": "order", "address": "Order"},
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
	in := registry.Msg{"payload": map[string]any{"speed": 12.3, "run": 1.0, "id": int64(1<<60 + 1), "order": "A-1", "list": []any{1.0, -1.0}}, "keep": 1.0}
	msg, err := nodetest.Single(t, ctx, n, in)
	require.NoError(t, err)
	assert.Equal(t, 1.0, msg["keep"])
	assert.Equal(t, []byte{123, 0}, plc.Get("Speed"))
	assert.Equal(t, []byte{3, 0, 0, 0}, plc.Get("Word"))
	assert.Equal(t, []byte{1, 0, 0, 0, 0, 0, 0, 0x10}, plc.Get("Id"))
	assert.Equal(t, []byte{0, 1, 0xff}, plc.Get("List"))
	assert.Equal(t, []byte{3, 0, 0, 0, 'A', '-', '1', 0}, plc.Get("Order")[:8])

	_, err = nodetest.Single(t, ctx, n, registry.Msg{"topic": "speed", "payload": "-1.5"})
	require.NoError(t, err)
	assert.Equal(t, []byte{0xf1, 0xff}, plc.Get("Speed"))

	plc.Requests()
	for _, bad := range []registry.Msg{
		{"payload": 5.0}, {"payload": map[string]any{}}, {"topic": "nix", "payload": 1.0}, {"topic": "run", "payload": 2.0}, {"topic": "speed", "payload": "fast"},
		{"payload": map[string]any{"speed": 1.0, "list": []any{1.0}}}, {"payload": map[string]any{"run": true, "speed": 1e9}}, {"topic": "order", "payload": 5.0},
	} {
		_, err = nodetest.Run(ctx, n, bad)
		assert.Error(t, err, "%v", bad)
	}
	assert.Empty(t, plc.Requests(), "everything is checked before")
}

func TestOnlyTheNamesOfTheNode(t *testing.T) {
	plc, n, ctx := setUp(t, "tags", map[string]any{"tags": []any{"run"}})
	_, err := nodetest.Run(ctx, n, registry.Msg{"topic": "speed", "payload": true})
	require.NoError(t, err, "the only name counts")
	assert.EqualValues(t, 3, plc.Get("Word")[0])
	_, err = nodetest.Run(ctx, n, registry.Msg{"payload": map[string]any{"speed": 1.0}})
	assert.ErrorContains(t, err, "not a value this node writes")
}

func TestReadOnly(t *testing.T) {
	plc, n, ctx := setUp(t, "off", map[string]any{})
	_, err := nodetest.Run(ctx, n, registry.Msg{"topic": "speed", "payload": 1.0})
	assert.ErrorIs(t, err, logixplc.ErrReadOnly)
	assert.Zero(t, plc.Accepted())
	assert.Error(t, (&Node{}).SetConfig(map[string]any{}))
}

func TestCancellation(t *testing.T) {
	plc, n, ctx := setUp(t, "tags", map[string]any{})
	plc.OnRequest(func(r logixtest.Request) logixtest.Answer { return logixtest.Answer{Silent: r.Has(0x4d)} })
	ctx, cancel := context.WithTimeout(ctx, 30*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, err := nodetest.Run(ctx, n, registry.Msg{"topic": "speed", "payload": 1.0})
	assert.ErrorIs(t, err, context.DeadlineExceeded)
	assert.ErrorContains(t, err, "may have carried out")
	assert.Less(t, time.Since(start), 150*time.Millisecond)
}
