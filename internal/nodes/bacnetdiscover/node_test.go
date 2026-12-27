package bacnetdiscover

import (
	"context"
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

func setUp(t *testing.T, config map[string]any) (*bacnettest.Device, *Node, context.Context) {
	d, network, device, n := bacnettest.New(t), &bacnetnetwork.Node{}, &bacnetdevice.Node{}, &Node{}
	require.NoError(t, network.SetConfig(map[string]any{"port": 0.0, "bbmd": "127.0.0.1", "bbmdPort": float64(d.Port()), "timeoutMs": 300.0, "retries": 0.0}))
	require.NoError(t, network.Open(nil))
	t.Cleanup(func() { _ = network.Close() })
	require.NoError(t, device.SetConfig(map[string]any{"network": "net", "deviceId": float64(bacnettest.ID)}))
	require.NoError(t, device.Open(nil))
	t.Cleanup(func() { _ = device.Close() })
	config["network"], config["device"] = "net", "d"
	require.NoError(t, n.SetConfig(config))
	require.NoError(t, n.Open(nil))
	t.Cleanup(func() { _ = n.Close() })
	return d, n, nodetest.Context(nodetest.Runtime(nil, registry.RuntimeOptions{NodeID: "n", Events: registry.NewEventBus(), GetNode: func(id string) (registry.Node, bool) {
		node, ok := map[string]registry.Node{"d": device, "net": network}[id]
		return node, ok
	}}))
}

func TestDevices(t *testing.T) {
	d, n, ctx := setUp(t, map[string]any{"windowMs": 100.0})
	msg, err := nodetest.Single(t, ctx, n, registry.Msg{"keep": 1.0})
	require.NoError(t, err)
	assert.Equal(t, registry.Msg{"keep": 1.0, "payload": []any{map[string]any{"deviceId": 1234.0, "name": "Roof unit", "address": d.Addr(), "vendorId": 999.0}}}, msg)

	_, n, ctx = setUp(t, map[string]any{"windowMs": 50.0, "high": 1000.0})
	msg, err = nodetest.Single(t, ctx, n, registry.Msg{})
	require.NoError(t, err)
	assert.Equal(t, []any{}, msg["payload"])
}

func TestObjects(t *testing.T) {
	d, n, ctx := setUp(t, map[string]any{"what": "objects"})
	msg, err := nodetest.Single(t, ctx, n, registry.Msg{})
	require.NoError(t, err)
	assert.Contains(t, msg["payload"], map[string]any{"object": "analog-input,1", "name": "Supply air", "description": "After the fan", "unit": "°C", "value": 21.5})
	d.Silence(true)
	_, err = nodetest.Run(ctx, n, registry.Msg{})
	assert.ErrorContains(t, err, "no answer")
}

func TestConfig(t *testing.T) {
	for _, bad := range []map[string]any{{"what": "x"}, {"what": "objects"}, {"windowMs": 0.0}, {"windowMs": 100000.0}, {"low": 5.0, "high": 4.0}, {"high": 5000000.0}} {
		assert.Error(t, (&Node{}).SetConfig(bad), "%v", bad)
	}
}

func TestCancellation(t *testing.T) {
	_, n, ctx := setUp(t, map[string]any{"windowMs": 5000.0})
	ctx, cancel := context.WithTimeout(ctx, 30*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, err := nodetest.Run(ctx, n, registry.Msg{})
	assert.ErrorIs(t, err, context.DeadlineExceeded)
	assert.Less(t, time.Since(start), time.Second)
}
