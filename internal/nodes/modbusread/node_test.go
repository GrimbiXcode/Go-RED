package modbusread

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/GrimbiXcode/Go-RED/internal/modbus/modbustest"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/modbusdevice"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/nodetest"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

// fixture is a node with a device of three values.
type fixture struct {
	*modbustest.Device
	node *Node
	rt   *registry.NodeRuntime

	mu       sync.Mutex
	errs     []string
	statuses []string
}

func setUp(t *testing.T, config map[string]any) *fixture {
	f := &fixture{Device: modbustest.New(t, false), node: &Node{}}
	device := &modbusdevice.Node{}
	require.NoError(t, device.SetConfig(map[string]any{"host": "127.0.0.1", "port": float64(f.Port()), "timeoutMs": 80.0, "retries": 0.0, "tags": []any{
		map[string]any{"name": "voltage", "address": 0.0, "scale": 0.1, "unit": "V"},
		map[string]any{"name": "power", "address": 1.0, "type": "int32", "unit": "W"},
		map[string]any{"name": "door", "area": "discrete", "address": 4.0},
	}}))
	require.NoError(t, device.Open(registry.NewNodeRuntime(registry.RuntimeOptions{})))
	t.Cleanup(func() { _ = device.Close() })
	config["device"] = "d"
	require.NoError(t, f.node.SetConfig(config))
	f.rt = nodetest.Runtime(nil, registry.RuntimeOptions{NodeID: "n", Events: registry.NewEventBus(), GetNode: func(id string) (registry.Node, bool) { return device, id == "d" }})
	f.rt.OnError(func(e registry.NodeErrorEvent) { f.mu.Lock(); f.errs = append(f.errs, e.Err.Error()); f.mu.Unlock() })
	f.rt.OnStatus(func(e registry.NodeStatusEvent) {
		f.mu.Lock()
		f.statuses = append(f.statuses, e.Status.Fill+" "+e.Status.Text)
		f.mu.Unlock()
	})
	f.Set("holding", 0, 2301, 0xffff, 0xfffe)
	f.Set("discrete", 4, 1)
	return f
}

func (f *fixture) seen() (errs, statuses []string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.errs...), append([]string(nil), f.statuses...)
}

func TestReadForAMessage(t *testing.T) {
	f := setUp(t, map[string]any{})
	before := float64(time.Now().UnixMilli())
	msg, err := nodetest.Single(t, nodetest.Context(f.rt), f.node, registry.Msg{"payload": "go", "keep": 1.0})
	require.NoError(t, err)
	assert.Equal(t, map[string]any{"voltage": 230.1, "power": -2.0, "door": true}, msg["payload"])
	assert.Equal(t, map[string]any{"voltage": "V", "power": "W"}, msg["units"])
	assert.Equal(t, 1.0, msg["keep"])
	assert.GreaterOrEqual(t, msg["timestamp"], before)
	_, statuses := f.seen()
	assert.Equal(t, []string{"green 3 values"}, statuses)
}

func TestOneMessagePerValue(t *testing.T) {
	f := setUp(t, map[string]any{"output": "each", "tags": []any{"door", " voltage ", ""}})
	rec, err := nodetest.Run(nodetest.Context(f.rt), f.node, registry.Msg{"_msgid": "1"})
	require.NoError(t, err)
	all := rec.All()
	require.Len(t, all, 2)
	assert.Equal(t, []any{"door", true, nil}, []any{all[0].Msg["topic"], all[0].Msg["payload"], all[0].Msg["unit"]})
	assert.Equal(t, []any{"voltage", 230.1, "V"}, []any{all[1].Msg["topic"], all[1].Msg["payload"], all[1].Msg["unit"]})
}

func TestReadRange(t *testing.T) {
	f := setUp(t, map[string]any{"what": "range", "address": 1.0, "count": 2.0})
	ask := func(modbus any) (any, error) {
		msg, err := nodetest.Single(t, nodetest.Context(f.rt), f.node, registry.Msg{"modbus": modbus})
		return msg["payload"], err
	}
	payload, err := ask(nil)
	require.NoError(t, err)
	assert.Equal(t, []any{65535.0, 65534.0}, payload)
	payload, err = ask(map[string]any{"area": "discrete", "address": 4.0, "count": 1.0})
	require.NoError(t, err)
	assert.Equal(t, []any{true}, payload)
	for _, bad := range []any{"x", map[string]any{"area": "x"}, map[string]any{"count": "many"}, map[string]any{"count": 0.0}, map[string]any{"address": -1.0}} {
		_, err = ask(bad)
		assert.Error(t, err, "%v", bad)
	}
	f.node.format = formatBuffer
	payload, err = ask(nil)
	require.NoError(t, err)
	assert.Equal(t, []byte{0xff, 0xff, 0xff, 0xfe}, payload)
}

func TestIntervalSendsChangesAndOneErrorPerFailure(t *testing.T) {
	f := setUp(t, map[string]any{"intervalMs": 10.0, "changes": true, "output": "each", "tags": []any{"voltage", "door"}})
	rec := &nodetest.Recorder{}
	stop := nodetest.Start(t, f.node, f.rt, rec)
	rec.WaitFor(t, 2, time.Second)
	time.Sleep(60 * time.Millisecond)
	assert.Equal(t, 2, rec.Len(), "nothing changed")
	f.Set("holding", 0, 2302)
	assert.Equal(t, "voltage", rec.WaitFor(t, 3, time.Second)[2].Msg["topic"])

	f.OnRequest(func(modbustest.Request) modbustest.Answer { return modbustest.Answer{Silent: true} })
	require.Eventually(t, func() bool { errs, _ := f.seen(); return len(errs) > 0 }, time.Second, time.Millisecond)
	time.Sleep(300 * time.Millisecond)
	f.OnRequest(func(modbustest.Request) modbustest.Answer { return modbustest.Answer{Exception: 4} })
	require.Eventually(t, func() bool { errs, _ := f.seen(); return len(errs) == 2 }, time.Second, time.Millisecond)
	f.OnRequest(nil)
	require.Eventually(t, func() bool { _, s := f.seen(); return s[len(s)-1] == "green 2 values" }, time.Second, time.Millisecond)
	stop()
	errs, statuses := f.seen()
	assert.Equal(t, []string{"modbus read: reading door: no answer", "modbus read: reading door: the device failed (exception 4)"}, errs)
	assert.Equal(t, []string{"green 2 values", "red no answer", "red the device failed (exception 4)", "green 2 values"}, statuses)
	assert.Equal(t, 3, rec.Len(), "nothing changed meanwhile")
}

func TestUnknownNameShowsAtDeploy(t *testing.T) {
	f := setUp(t, map[string]any{"tags": []any{"speed"}})
	assert.ErrorContains(t, f.node.Start(nodetest.Context(f.rt), nil), `no value "speed"`)
}

func TestConfig(t *testing.T) {
	for _, bad := range []map[string]any{{"device": ""}, {"what": "x"}, {"area": "x"}, {"format": "x"}, {"output": "x"}, {"intervalMs": 1.0}, {"intervalMs": -1.0}} {
		config := map[string]any{"device": "d"}
		for k, v := range bad {
			config[k] = v
		}
		assert.Error(t, (&Node{}).SetConfig(config), "%v", bad)
	}
}

func TestCancellation(t *testing.T) {
	f := setUp(t, map[string]any{"intervalMs": 60000.0})
	f.OnRequest(func(modbustest.Request) modbustest.Answer { return modbustest.Answer{Silent: true} })
	ctx, cancel := context.WithTimeout(nodetest.Context(f.rt), 20*time.Millisecond)
	defer cancel()
	_, err := nodetest.Run(ctx, f.node, registry.Msg{})
	assert.ErrorIs(t, err, context.DeadlineExceeded)
	stop := nodetest.Start(t, f.node, f.rt, &nodetest.Recorder{})
	time.Sleep(5 * time.Millisecond)
	stop()

	// A full flow holds the node up, until it is stopped.
	f.OnRequest(nil)
	stop = nodetest.Start(t, f.node, f.rt, nodetest.NewFullFlow())
	time.Sleep(20 * time.Millisecond)
	stop()
}
