package bacnetwrite

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/GrimbiXcode/Go-RED/internal/bacnet/bacnettest"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/bacnetdevice"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/bacnetnetwork"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/nodetest"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

// fixture is a node with a device of five values.
type fixture struct {
	*bacnettest.Device
	node *Node
	rt   *registry.NodeRuntime
	at   *bacnetdevice.Node

	mu       sync.Mutex
	errs     []string
	statuses []string
}

func setUp(t *testing.T, writes string, config map[string]any) *fixture {
	f := &fixture{Device: bacnettest.New(t), node: &Node{}}
	network, device := &bacnetnetwork.Node{}, &bacnetdevice.Node{}
	require.NoError(t, network.SetConfig(map[string]any{"port": 0.0, "timeoutMs": 200.0, "retries": 0.0}))
	require.NoError(t, network.Open(nil))
	t.Cleanup(func() { _ = network.Close() })
	require.NoError(t, device.SetConfig(map[string]any{"network": "net", "writes": writes, "by": "address", "host": "127.0.0.1", "port": float64(f.Port()), "values": []any{
		map[string]any{"name": "setpoint", "object": "AV 1"},
		map[string]any{"name": "fan", "object": "BO 1"},
		map[string]any{"name": "mode", "object": "MV 1"},
		map[string]any{"name": "supply", "object": "AI 1"},
		map[string]any{"name": "priorities", "object": "AV 1", "property": "priority-array"},
	}}))
	require.NoError(t, device.Open(nil))
	t.Cleanup(func() { _ = device.Close() })
	f.at = device
	config["device"] = "p"
	require.NoError(t, f.node.SetConfig(config))
	f.rt = nodetest.Runtime(nil, registry.RuntimeOptions{NodeID: "n", Events: registry.NewEventBus(), GetNode: func(id string) (registry.Node, bool) {
		node, ok := map[string]registry.Node{"p": device, "net": network}[id]
		return node, ok
	}})
	f.rt.OnError(func(e registry.NodeErrorEvent) { f.mu.Lock(); f.errs = append(f.errs, e.Err.Error()); f.mu.Unlock() })
	f.rt.OnStatus(func(e registry.NodeStatusEvent) {
		f.mu.Lock()
		f.statuses = append(f.statuses, e.Status.Fill+" "+e.Status.Text)
		f.mu.Unlock()
	})
	return f
}

func (f *fixture) seen() (errs, statuses []string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.errs...), append([]string(nil), f.statuses...)
}

func (f *fixture) read(t *testing.T) map[string]any {
	_, _, err := bacnetdevice.Find(nodetest.Context(f.rt), "p")
	require.NoError(t, err)
	tags, err := f.at.Tags(nil)
	require.NoError(t, err)
	values, err := f.at.Device().Read(t.Context(), tags)
	require.NoError(t, err)
	return values
}

func TestWriteValues(t *testing.T) {
	f := setUp(t, "values", map[string]any{"priority": 8.0})
	ctx := nodetest.Context(f.rt)
	msg, err := nodetest.Single(t, ctx, f.node, registry.Msg{"payload": map[string]any{"setpoint": 22.5, "fan": true, "mode": 2.0}, "keep": 1.0})
	require.NoError(t, err)
	assert.Equal(t, 1.0, msg["keep"])
	values := f.read(t)
	assert.Equal(t, 22.5, values["setpoint"])
	assert.Equal(t, true, values["fan"])
	assert.Equal(t, 2.0, values["mode"])
	assert.Equal(t, 22.5, values["priorities"].([]any)[7])

	_, err = nodetest.Run(ctx, f.node, registry.Msg{"topic": "setpoint", "payload": nil})
	require.NoError(t, err, "null takes it back")
	assert.Equal(t, 20.0, f.read(t)["setpoint"])

	f.Requests()
	for _, bad := range []registry.Msg{{"payload": 5.0}, {"payload": map[string]any{}}, {"topic": "nix", "payload": 1.0}, {"topic": "setpoint", "payload": "warm"}, {"payload": map[string]any{"setpoint": 1.0, "mode": 1.5}}} {
		_, err = nodetest.Run(ctx, f.node, bad)
		assert.Error(t, err, "%v", bad)
	}
	assert.NotContains(t, f.Requests(), byte(bacnettest.WriteProperty))
	_, err = nodetest.Run(ctx, f.node, registry.Msg{"payload": map[string]any{"setpoint": 1.0, "supply": 1.0}})
	assert.ErrorContains(t, err, "writing supply")
	assert.ErrorContains(t, err, "1 of 2")
	_, statuses := f.seen()
	assert.Equal(t, "red refused by the device", statuses[len(statuses)-1])
}

func TestOnlyTheNamesOfTheNode(t *testing.T) {
	f := setUp(t, "values", map[string]any{"names": []any{"fan"}})
	_, err := nodetest.Run(nodetest.Context(f.rt), f.node, registry.Msg{"topic": "setpoint", "payload": true})
	require.NoError(t, err, "the only name counts")
	assert.Equal(t, true, f.read(t)["fan"])
	_, err = nodetest.Run(nodetest.Context(f.rt), f.node, registry.Msg{"payload": map[string]any{"setpoint": 1.0}})
	assert.ErrorContains(t, err, "not a value this node writes")
}

func TestReadOnlyAndConfig(t *testing.T) {
	f := setUp(t, "off", map[string]any{})
	_, err := nodetest.Run(nodetest.Context(f.rt), f.node, registry.Msg{"topic": "fan", "payload": true})
	assert.ErrorIs(t, err, bacnetdevice.ErrReadOnly)
	assert.Empty(t, f.Requests())
	for _, bad := range []map[string]any{{}, {"device": "p", "priority": 1.0}, {"device": "p", "priority": 2.0}, {"device": "p", "priority": 6.0}, {"device": "p", "priority": 17.0}, {"device": "p", "priority": 264.0}} {
		assert.Error(t, (&Node{}).SetConfig(bad), "%v", bad)
	}
}

func TestCancellation(t *testing.T) {
	f := setUp(t, "values", map[string]any{})
	_, err := nodetest.Run(nodetest.Context(f.rt), f.node, registry.Msg{"topic": "fan", "payload": true})
	require.NoError(t, err)
	f.Silence(true)
	ctx, cancel := context.WithTimeout(nodetest.Context(f.rt), 30*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, err = nodetest.Run(ctx, f.node, registry.Msg{"topic": "fan", "payload": false})
	assert.ErrorIs(t, err, context.DeadlineExceeded)
	assert.ErrorContains(t, err, "may have carried out")
	assert.Less(t, time.Since(start), 150*time.Millisecond)
}
