package bacnetread

import (
	"context"
	"strings"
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

// fixture is a node with a device of three values.
type fixture struct {
	*bacnettest.Device
	node *Node
	rt   *registry.NodeRuntime

	mu       sync.Mutex
	errs     []string
	statuses []string
}

func setUp(t *testing.T, config map[string]any) *fixture {
	f := &fixture{Device: bacnettest.New(t), node: &Node{}}
	network, device := &bacnetnetwork.Node{}, &bacnetdevice.Node{}
	require.NoError(t, network.SetConfig(map[string]any{"port": 0.0, "timeoutMs": 200.0, "retries": 0.0}))
	require.NoError(t, network.Open(nil))
	t.Cleanup(func() { _ = network.Close() })
	require.NoError(t, device.SetConfig(map[string]any{"network": "net", "by": "address", "host": "127.0.0.1", "port": float64(f.Port()), "values": []any{
		map[string]any{"name": "supply", "object": "AI 1", "unit": "°C"},
		map[string]any{"name": "flags", "object": "AI 1", "property": "status-flags"},
		map[string]any{"name": "fan", "object": "BO 1"},
	}}))
	require.NoError(t, device.Open(nil))
	t.Cleanup(func() { _ = device.Close() })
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

func TestReadForAMessage(t *testing.T) {
	f := setUp(t, map[string]any{})
	msg, err := nodetest.Single(t, nodetest.Context(f.rt), f.node, registry.Msg{"payload": "go", "keep": 1.0})
	require.NoError(t, err)
	assert.Equal(t, map[string]any{"supply": 21.5, "fan": false, "flags": map[string]any{"inAlarm": false, "fault": false, "overridden": false, "outOfService": false}}, msg["payload"])
	assert.Equal(t, map[string]any{"supply": "°C"}, msg["units"])
	assert.Equal(t, 1.0, msg["keep"])
	assert.NotZero(t, msg["timestamp"])
	_, statuses := f.seen()
	assert.Equal(t, []string{"green 3 values"}, statuses)
}

func TestAMessageForEachValue(t *testing.T) {
	f := setUp(t, map[string]any{"output": "each", "names": []any{"supply", "fan"}})
	rec, err := nodetest.Run(nodetest.Context(f.rt), f.node, registry.Msg{"payload": "go"})
	require.NoError(t, err)
	out := rec.All()
	require.Len(t, out, 2)
	assert.Equal(t, "supply", out[0].Msg["topic"])
	assert.Equal(t, 21.5, out[0].Msg["payload"])
	assert.Equal(t, "°C", out[0].Msg["unit"])
	assert.Equal(t, false, out[1].Msg["payload"])
}

func TestIntervalSendsChanges(t *testing.T) {
	f := setUp(t, map[string]any{"output": "each", "intervalMs": 10.0, "changes": true, "names": []any{"supply", "flags", "fan"}})
	rec := &nodetest.Recorder{}
	ctx, cancel := context.WithCancel(nodetest.Context(f.rt))
	defer cancel()
	go func() { _ = f.node.Start(ctx, rec) }()
	rec.WaitFor(t, 3, 5*time.Second)
	time.Sleep(60 * time.Millisecond)
	assert.Equal(t, 3, rec.Len(), "nothing has changed")
	f.Set(t, 22)
	last := rec.WaitFor(t, 4, 5*time.Second)[3].Msg
	assert.Equal(t, "supply", last["topic"])
	assert.Equal(t, 22.0, last["payload"])

	f.Silence(true)
	assert.Eventually(t, func() bool { errs, _ := f.seen(); return len(errs) == 1 }, 5*time.Second, 5*time.Millisecond)
	time.Sleep(300 * time.Millisecond)
	errs, statuses := f.seen()
	require.Len(t, errs, 1, "one error for an outage")
	assert.Contains(t, errs[0], "no answer")
	assert.Equal(t, "red no answer", statuses[len(statuses)-1])
	f.Silence(false)
	assert.Eventually(t, func() bool { _, s := f.seen(); return strings.HasPrefix(s[len(s)-1], "green") }, 5*time.Second, 5*time.Millisecond)
}

func TestConfig(t *testing.T) {
	for _, bad := range []map[string]any{{}, {"device": "p", "output": "x"}, {"device": "p", "intervalMs": 5.0}} {
		assert.Error(t, (&Node{}).SetConfig(bad), "%v", bad)
	}
	f := setUp(t, map[string]any{"names": []any{"nix"}})
	assert.ErrorContains(t, f.node.Start(nodetest.Context(f.rt), &nodetest.Recorder{}), "no value")
}

func TestCancellation(t *testing.T) {
	f := setUp(t, map[string]any{})
	f.Silence(true)
	ctx, cancel := context.WithTimeout(nodetest.Context(f.rt), 30*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, err := nodetest.Run(ctx, f.node, registry.Msg{})
	assert.ErrorIs(t, err, context.DeadlineExceeded)
	assert.Less(t, time.Since(start), 150*time.Millisecond)
}
