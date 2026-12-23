package modbusdevice

import (
	"context"
	"maps"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/GrimbiXcode/Go-RED/internal/modbus"
	"github.com/GrimbiXcode/Go-RED/internal/modbus/modbustest"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

func open(t *testing.T, config map[string]any) *Node {
	t.Helper()
	n := &Node{}
	require.NoError(t, n.SetConfig(config))
	require.NoError(t, n.Open(registry.NewNodeRuntime(registry.RuntimeOptions{})))
	t.Cleanup(func() { _ = n.Close() })
	return n
}

func with(config map[string]any, more map[string]any) map[string]any {
	c := maps.Clone(config)
	maps.Copy(c, more)
	return c
}

// Two units behind a gateway take turns on one connection; it stays open
// until the last of them is gone.
func TestDevicesWithOneAddressShareTheConnection(t *testing.T) {
	d := modbustest.New(t, false)
	config := map[string]any{"host": "127.0.0.1", "port": float64(d.Port())}
	a, b := open(t, with(config, map[string]any{"unit": 1.0})), open(t, with(config, map[string]any{"unit": 2.0}))
	read := func(n *Node) error {
		_, _, err := n.ReadRange(context.Background(), Range{Area: modbus.Holding, Count: 1})
		return err
	}
	require.NoError(t, read(a))
	require.NoError(t, read(b))
	require.NoError(t, a.Close())
	require.NoError(t, read(b))
	assert.Equal(t, 1, d.Accepted())
	requests := d.Requests()
	assert.Equal(t, []byte{1, 2, 2}, []byte{requests[0].Unit, requests[1].Unit, requests[2].Unit})
	require.NoError(t, b.Close())
	linesMu.Lock()
	defer linesMu.Unlock()
	assert.Empty(t, lines)
}

func TestLongRangesTakeSeveralRequests(t *testing.T) {
	d := modbustest.New(t, true)
	d.Set(modbus.Holding, 129, 9)
	d.Set(modbus.Coil, 319, 1)
	n := open(t, map[string]any{"connection": OverRTUTCP, "host": "127.0.0.1", "port": float64(d.Port()), "maxRegisters": 10.0, "numbering": "1"})
	registers, _, err := n.ReadRange(context.Background(), Range{Area: modbus.Holding, Address: 1, Count: 130})
	require.NoError(t, err)
	assert.Len(t, registers, 260)
	assert.Equal(t, byte(9), registers[259])
	assert.Len(t, d.Requests(), 13)
	_, bits, err := n.ReadRange(context.Background(), Range{Area: modbus.Coil, Address: 1, Count: 320})
	require.NoError(t, err)
	assert.Len(t, bits, 320)
	assert.True(t, bits[319])
	assert.Len(t, d.Requests(), 2)
	for _, r := range []Range{{modbus.Holding, 0, 1}, {modbus.Holding, 1, 0}, {modbus.Holding, 65536, 2}, {"x", 1, 1}} {
		_, _, err = n.ReadRange(context.Background(), r)
		assert.Error(t, err, "%+v", r)
	}
	assert.Empty(t, d.Requests())
}

func TestPermissionToWrite(t *testing.T) {
	d := modbustest.New(t, false)
	for writes, want := range map[string][2]bool{WriteNothing: {}, WriteTags: {true, false}, WriteAll: {true, true}} {
		n := open(t, map[string]any{"host": "127.0.0.1", "port": float64(d.Port()), "writes": writes, "tags": []any{map[string]any{"name": "a"}}})
		tags, err := n.Tags(nil)
		require.NoError(t, err)
		w, err := tags[0].Prepare(1.0)
		require.NoError(t, err)
		assert.Equal(t, want[0], n.Write(context.Background(), []modbus.Write{w}) == nil, writes)
		assert.Equal(t, want[1], n.WriteRange(context.Background(), 0, []byte{0, 1}, nil) == nil, writes)
	}
	assert.Len(t, d.Requests(), 3)
}

func TestConfig(t *testing.T) {
	tcp, rtu := map[string]any{"host": "plc"}, map[string]any{"connection": OverSerial, "serialport": "/dev/ttyUSB0"}
	for _, good := range []map[string]any{tcp, rtu, with(tcp, map[string]any{"unit": 0.0}), with(tcp, map[string]any{"unit": 255.0})} {
		assert.NoError(t, (&Node{}).SetConfig(good), "%v", good)
	}
	value := func(v map[string]any) map[string]any { return map[string]any{"tags": []any{v}} }
	for _, bad := range []map[string]any{
		{}, {"connection": "x"}, with(tcp, map[string]any{"port": 0.0}), with(tcp, map[string]any{"unit": 256.0}),
		{"connection": OverSerial}, with(rtu, map[string]any{"unit": 0.0}), with(rtu, map[string]any{"unit": 248.0}), with(rtu, map[string]any{"baud": 0.0}),
		with(rtu, map[string]any{"databits": 5.0}), with(rtu, map[string]any{"parity": "x"}), with(rtu, map[string]any{"stopbits": "3"}),
		with(tcp, map[string]any{"writes": "x"}), with(tcp, map[string]any{"numbering": "2"}), with(tcp, map[string]any{"order": "x"}),
		with(tcp, map[string]any{"maxRegisters": 126.0}), with(tcp, map[string]any{"gap": -1.0}), with(tcp, map[string]any{"timeoutMs": 0.0}), with(tcp, map[string]any{"retries": -1.0}),
		with(tcp, value(map[string]any{})), with(tcp, value(map[string]any{"name": "a", "scale": 0.0})), with(tcp, map[string]any{"tags": []any{"a"}}),
		with(tcp, map[string]any{"tags": []any{map[string]any{"name": "a"}, map[string]any{"name": "a"}}}),
		with(with(tcp, value(map[string]any{"name": "a", "address": 0.0})), map[string]any{"numbering": "1"}),
		with(with(tcp, value(map[string]any{"name": "a", "type": modbus.Float64})), map[string]any{"maxRegisters": 3.0}),
	} {
		assert.Error(t, (&Node{}).SetConfig(bad), "%v", bad)
	}
}

func TestSerialPortThatIsNotThere(t *testing.T) {
	n := open(t, map[string]any{"connection": OverSerial, "serialport": "/dev/does-not-exist"})
	_, _, err := n.ReadRange(context.Background(), Range{Area: modbus.Holding, Count: 1})
	assert.ErrorIs(t, err, modbus.ErrNotConnected)
	assert.ErrorContains(t, err, "/dev/does-not-exist")
	assert.Empty(t, n.Target())
}
