package knxout

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/GrimbiXcode/Go-RED/internal/knx/knxtest"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/knxgateway"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/nodetest"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

// fixture is a node with a gateway and its bus.
type fixture struct {
	*knxtest.Gateway
	node *Node
	rt   *registry.NodeRuntime

	mu       sync.Mutex
	errs     []string
	statuses []string
}

func setUp(t *testing.T, writes string, config map[string]any) *fixture {
	f := &fixture{Gateway: knxtest.New(t), node: &Node{}}
	gateway := &knxgateway.Node{}
	require.NoError(t, gateway.SetConfig(map[string]any{"host": "127.0.0.1", "port": float64(f.Port()), "writes": writes, "values": []any{
		map[string]any{"name": "temperature", "address": "1/2/3", "type": "9.001"},
		map[string]any{"name": "light", "address": "1/2/4", "type": "1.001"},
		map[string]any{"name": "blind", "address": "1/2/5", "type": "3.008"},
		map[string]any{"name": "raw", "address": "1/2/6"},
	}}))
	require.NoError(t, gateway.Open(nil))
	t.Cleanup(func() { _ = gateway.Close() })
	config["gateway"] = "g"
	require.NoError(t, f.node.SetConfig(config))
	f.rt = nodetest.Runtime(nil, registry.RuntimeOptions{NodeID: "n", Events: registry.NewEventBus(), GetNode: func(id string) (registry.Node, bool) { return gateway, id == "g" }})
	f.rt.OnError(func(e registry.NodeErrorEvent) { f.mu.Lock(); f.errs = append(f.errs, e.Err.Error()); f.mu.Unlock() })
	f.rt.OnStatus(func(e registry.NodeStatusEvent) {
		f.mu.Lock()
		f.statuses = append(f.statuses, e.Status.Fill+" "+e.Status.Text)
		f.mu.Unlock()
	})
	f.Answer(0x0a03, 0, 0, 0x0c, 0x33)
	f.Answer(0x0a04, 0, 1)
	return f
}

func (f *fixture) seen() (errs, statuses []string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.errs...), append([]string(nil), f.statuses...)
}

func TestWriteValues(t *testing.T) {
	f := setUp(t, "values", map[string]any{})
	ctx := nodetest.Context(f.rt)
	msg, err := nodetest.Single(t, ctx, f.node, registry.Msg{"payload": map[string]any{"light": true, "temperature": 21.5}, "keep": 1.0})
	require.NoError(t, err)
	assert.Equal(t, 1.0, msg["keep"])
	assert.Equal(t, []knxtest.Telegram{{Group: 0x0a03, Data: []byte{0, 0x80, 0x0c, 0x33}}, {Group: 0x0a04, Data: []byte{0, 0x81}}}, f.Telegrams())

	stop := map[string]any{"control": false, "step": 0.0}
	for _, m := range []registry.Msg{{"topic": "blind", "payload": stop}, {"payload": map[string]any{"blind": stop}}, {"topic": "blind", "payload": map[string]any{"blind": stop}}} {
		_, err = nodetest.Run(ctx, f.node, m)
		require.NoError(t, err)
		assert.Equal(t, []knxtest.Telegram{{Group: 0x0a05, Data: []byte{0, 0x80}}}, f.Telegrams())
	}
	_, err = nodetest.Run(ctx, f.node, registry.Msg{"topic": "raw", "payload": []byte{1, 2}})
	require.NoError(t, err)
	assert.Equal(t, []knxtest.Telegram{{Group: 0x0a06, Data: []byte{0, 0x80, 1, 2}}}, f.Telegrams())

	for _, bad := range []registry.Msg{{"payload": 5.0}, {"payload": map[string]any{}}, {"topic": "nix", "payload": 1.0}, {"topic": "light", "payload": "on"}, {"payload": map[string]any{"light": true, "raw": "x"}}} {
		_, err = nodetest.Run(ctx, f.node, bad)
		assert.Error(t, err, "%v", bad)
	}
	assert.Empty(t, f.Telegrams(), "all are checked before the first one is written")
	f.Refuse(true)
	_, err = nodetest.Run(ctx, f.node, registry.Msg{"payload": map[string]any{"light": true, "raw": 1.0}})
	assert.ErrorContains(t, err, "writing light: no device on the bus has taken the telegram (0 of 2 are written)")
	_, statuses := f.seen()
	assert.Equal(t, "red not taken by a device", statuses[len(statuses)-1])
}

func TestOnlyTheNamesOfTheNode(t *testing.T) {
	f := setUp(t, "values", map[string]any{"names": []any{"light"}})
	_, err := nodetest.Run(nodetest.Context(f.rt), f.node, registry.Msg{"topic": "temperature", "payload": true})
	require.NoError(t, err, "the only name counts")
	assert.Equal(t, uint16(0x0a04), f.Telegrams()[0].Group)
	_, err = nodetest.Run(nodetest.Context(f.rt), f.node, registry.Msg{"payload": map[string]any{"temperature": 1.0}})
	assert.ErrorContains(t, err, "not a value this node writes")
}

func TestReadOnlyAndConfig(t *testing.T) {
	f := setUp(t, "off", map[string]any{})
	_, err := nodetest.Run(nodetest.Context(f.rt), f.node, registry.Msg{"topic": "light", "payload": true})
	assert.ErrorIs(t, err, knxgateway.ErrReadOnly)
	assert.Empty(t, f.Telegrams())
	assert.Error(t, (&Node{}).SetConfig(map[string]any{}))
}

func TestCancellation(t *testing.T) {
	f := setUp(t, "values", map[string]any{})
	f.Silence(true)
	ctx, cancel := context.WithTimeout(nodetest.Context(f.rt), 30*time.Millisecond)
	defer cancel()
	at := time.Now()
	_, err := nodetest.Run(ctx, f.node, registry.Msg{"topic": "light", "payload": true})
	assert.ErrorIs(t, err, context.DeadlineExceeded)
	assert.Less(t, time.Since(at), time.Second)
}
