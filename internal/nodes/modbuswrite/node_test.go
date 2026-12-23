package modbuswrite

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/GrimbiXcode/Go-RED/internal/modbus/modbustest"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/modbusdevice"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/nodetest"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

func setUp(t *testing.T, writes string, config map[string]any) (*modbustest.Device, func(registry.Msg) error, *Node, *registry.NodeRuntime) {
	d := modbustest.New(t, false)
	device := &modbusdevice.Node{}
	require.NoError(t, device.SetConfig(map[string]any{"host": "127.0.0.1", "port": float64(d.Port()), "timeoutMs": 500.0, "writes": writes, "tags": []any{
		map[string]any{"name": "setpoint", "address": 0.0, "scale": 0.1},
		map[string]any{"name": "pump", "area": "coil", "address": 4.0},
		map[string]any{"name": "label", "address": 10.0, "type": "string", "length": 2.0},
		map[string]any{"name": "enable", "address": 20.0, "type": "bit", "bit": 2.0},
		map[string]any{"name": "measured", "area": "input", "address": 0.0},
	}}))
	require.NoError(t, device.Open(registry.NewNodeRuntime(registry.RuntimeOptions{})))
	t.Cleanup(func() { _ = device.Close() })
	n := &Node{}
	config["device"] = "d"
	require.NoError(t, n.SetConfig(config))
	rt := nodetest.Runtime(nil, registry.RuntimeOptions{Events: registry.NewEventBus(), GetNode: func(id string) (registry.Node, bool) { return device, id == "d" }})
	return d, func(msg registry.Msg) error {
		out, err := nodetest.Single(t, nodetest.Context(rt), n, msg)
		assert.Equal(t, err == nil, out != nil, "goes on only when it is written")
		return err
	}, n, rt
}

func TestWriteValues(t *testing.T) {
	d, write, _, _ := setUp(t, "tags", map[string]any{})
	require.NoError(t, write(registry.Msg{"payload": map[string]any{"enable": true, "label": "ab", "pump": 1.0, "setpoint": "21.5"}}))
	assert.Equal(t, uint16(215), d.Get("holding", 0, 1)[0])
	assert.Equal(t, uint16(1), d.Get("coil", 4, 1)[0])
	assert.Equal(t, []uint16{0x6162, 0}, d.Get("holding", 10, 2))
	assert.Equal(t, uint16(4), d.Get("holding", 20, 1)[0])
	var order []int
	for _, r := range d.Requests() {
		order = append(order, r.Address)
	}
	assert.Equal(t, []int{0, 4, 10, 20}, order, "as in the list of the device")
	require.NoError(t, write(registry.Msg{"topic": "pump", "payload": "false"}))
	assert.Equal(t, uint16(0), d.Get("coil", 4, 1)[0])
	d.Requests()

	for _, bad := range []registry.Msg{
		{"payload": 1.0}, {}, {"payload": map[string]any{}}, {"topic": "speed", "payload": 1.0}, {"payload": map[string]any{"setpoint": 1.0, "speed": 1.0}},
		{"topic": "setpoint", "payload": nil}, {"topic": "setpoint", "payload": ""}, {"topic": "setpoint", "payload": true}, {"topic": "pump", "payload": 2.0}, {"topic": "label", "payload": 5.0},
		{"payload": map[string]any{"setpoint": 1.0, "measured": 1.0}}, {"payload": map[string]any{"setpoint": 1.0, "label": "too long"}}, {"topic": "setpoint", "payload": 1e6},
	} {
		assert.Error(t, write(bad), "%v", bad)
	}
	assert.Empty(t, d.Requests(), "nothing is written if one value is wrong")

	d.OnRequest(func(r modbustest.Request) modbustest.Answer {
		return modbustest.Answer{Exception: map[bool]byte{true: 3}[r.Address == 4]}
	})
	err := write(registry.Msg{"payload": map[string]any{"setpoint": 1.0, "pump": true, "enable": false}})
	assert.EqualError(t, err, "modbus write: writing pump: the device does not accept this value (exception 3) (1 of 3 values were written before)")
}

func TestOnlyTheNamesOfTheNode(t *testing.T) {
	d, write, n, _ := setUp(t, "tags", map[string]any{"tags": []any{"setpoint"}})
	require.NoError(t, write(registry.Msg{"topic": "pump", "payload": 5.0}))
	assert.Equal(t, uint16(50), d.Get("holding", 0, 1)[0], "msg.topic does not choose another one")
	assert.Error(t, write(registry.Msg{"payload": map[string]any{"pump": true}}))
	n.names = []string{"setpoint", "enable"}
	assert.Error(t, write(registry.Msg{"topic": "pump", "payload": true}))
}

func TestWriteAddresses(t *testing.T) {
	d, write, n, _ := setUp(t, "all", map[string]any{"what": "range", "address": 5.0})
	require.NoError(t, write(registry.Msg{"payload": []any{1.0, -1.0, "3"}}))
	assert.Equal(t, []uint16{1, 0xffff, 3}, d.Get("holding", 5, 3))
	require.NoError(t, write(registry.Msg{"payload": []byte{1, 2, 3, 4}}))
	assert.Equal(t, []uint16{0x0102, 0x0304}, d.Get("holding", 5, 2))
	d.Requests()
	for _, bad := range []any{nil, 1.5, 65536.0, -32769.0, "x", []any{}, []any{1.0, true}, []byte{1}, []byte{}, make([]byte, 248)} {
		assert.Error(t, write(registry.Msg{"payload": bad}), "%v", bad)
	}
	assert.Empty(t, d.Requests())
	n.area = "coil"
	require.NoError(t, write(registry.Msg{"payload": []any{true, 0.0, "true"}}))
	assert.Equal(t, []uint16{1, 0, 1}, d.Get("coil", 5, 3))
	assert.Error(t, write(registry.Msg{"payload": []byte{1, 2}}))
}

func TestWritingIsOffUntilAllowed(t *testing.T) {
	for writes, what := range map[string]string{"off": "tags", "tags": "range"} {
		d, write, n, rt := setUp(t, writes, map[string]any{"what": what})
		assert.Error(t, write(registry.Msg{"topic": "setpoint", "payload": 1.0}))
		assert.Empty(t, d.Requests())
		shown := make(chan string, 1)
		rt.OnStatus(func(e registry.NodeStatusEvent) { shown <- e.Status.Text })
		require.NoError(t, n.Start(nodetest.Context(rt), nil))
		assert.Equal(t, "writing is not allowed", <-shown)
	}
}

func TestCancellation(t *testing.T) {
	d, _, n, rt := setUp(t, "tags", map[string]any{})
	d.OnRequest(func(modbustest.Request) modbustest.Answer { return modbustest.Answer{Silent: true} })
	ctx, cancel := context.WithTimeout(nodetest.Context(rt), 20*time.Millisecond)
	defer cancel()
	begin := time.Now()
	_, err := nodetest.Run(ctx, n, registry.Msg{"topic": "setpoint", "payload": 1.0})
	assert.ErrorIs(t, err, context.DeadlineExceeded)
	assert.Less(t, time.Since(begin), 300*time.Millisecond)
	nodetest.Start(t, n, rt, &nodetest.Recorder{})()
}

func TestConfig(t *testing.T) {
	for _, bad := range []map[string]any{{}, {"device": "d", "what": "x"}, {"device": "d", "area": "input"}} {
		assert.Error(t, (&Node{}).SetConfig(bad), "%v", bad)
	}
}
