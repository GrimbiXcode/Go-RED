package bacnetsubscribe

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

func TestChanges(t *testing.T) {
	f := setUp(t, map[string]any{"names": []any{"supply", "fan"}})
	rec := &nodetest.Recorder{}
	ctx, cancel := context.WithCancel(nodetest.Context(f.rt))
	done := make(chan error, 1)
	go func() { done <- f.node.Start(ctx, rec) }()
	topics := map[any]any{}
	for _, m := range rec.WaitFor(t, 2, 5*time.Second) {
		topics[m.Msg["topic"]] = m.Msg["payload"]
	}
	assert.Equal(t, map[any]any{"supply": 21.5, "fan": false}, topics, "the values at the start")
	f.Set(t, 22)
	m := rec.WaitFor(t, 3, 5*time.Second)[2].Msg
	assert.Equal(t, 22.0, m["payload"])
	assert.Equal(t, "°C", m["unit"])
	assert.Equal(t, map[string]any{"inAlarm": false, "fault": false, "overridden": false, "outOfService": false}, m["flags"])
	assert.NotZero(t, m["timestamp"])
	_, statuses := f.seen()
	assert.Equal(t, "green subscribed", statuses[len(statuses)-1])
	cancel()
	select {
	case err := <-done:
		assert.NoError(t, err)
	case <-time.After(2 * time.Second):
		t.Fatal("it does not end")
	}
}

func TestADeviceThatDoesNotAnswer(t *testing.T) {
	f := setUp(t, map[string]any{"names": []any{"supply"}})
	f.Silence(true)
	ctx, cancel := context.WithCancel(nodetest.Context(f.rt))
	done := make(chan error, 1)
	go func() { done <- f.node.Start(ctx, &nodetest.Recorder{}) }()
	assert.Eventually(t, func() bool { errs, _ := f.seen(); return len(errs) == 1 }, 5*time.Second, 5*time.Millisecond)
	errs, statuses := f.seen()
	assert.Contains(t, errs[0], "supply: no answer")
	assert.Equal(t, "red no answer", statuses[len(statuses)-1])
	cancel()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("it does not end")
	}
}

func TestConfig(t *testing.T) {
	for _, bad := range []map[string]any{{}, {"device": "p", "lifetimeMs": 100.0}} {
		assert.Error(t, (&Node{}).SetConfig(bad), "%v", bad)
	}
	for _, name := range []string{"nix", "flags"} {
		f := setUp(t, map[string]any{"names": []any{name}})
		assert.ErrorContains(t, f.node.Start(nodetest.Context(f.rt), &nodetest.Recorder{}), name)
	}
}
