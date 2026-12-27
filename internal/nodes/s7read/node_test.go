package s7read

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/GrimbiXcode/Go-RED/internal/nodes/nodetest"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/s7plc"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
	"github.com/GrimbiXcode/Go-RED/internal/s7/s7test"
)

// fixture is a node with a controller of three values.
type fixture struct {
	*s7test.PLC
	node *Node
	rt   *registry.NodeRuntime

	mu       sync.Mutex
	errs     []string
	statuses []string
}

func setUp(t *testing.T, config map[string]any) *fixture {
	f := &fixture{PLC: s7test.New(t, 240), node: &Node{}}
	plc := &s7plc.Node{}
	require.NoError(t, plc.SetConfig(map[string]any{"host": "127.0.0.1", "port": float64(f.Port()), "timeoutMs": 200.0, "tags": []any{
		map[string]any{"name": "speed", "address": "DB1.DBW0", "type": "int", "scale": 0.1, "unit": "m/s"},
		map[string]any{"name": "count", "address": "DB1.DBD2", "type": "dint", "unit": "pcs"},
		map[string]any{"name": "door", "address": "I0.2"},
	}}))
	require.NoError(t, plc.Open(nil))
	t.Cleanup(func() { _ = plc.Close() })
	config["plc"] = "p"
	require.NoError(t, f.node.SetConfig(config))
	f.rt = nodetest.Runtime(nil, registry.RuntimeOptions{NodeID: "n", Events: registry.NewEventBus(), GetNode: func(id string) (registry.Node, bool) {
		if id != "p" {
			return nil, false
		}
		return plc, true
	}})
	f.rt.OnError(func(e registry.NodeErrorEvent) { f.mu.Lock(); f.errs = append(f.errs, e.Err.Error()); f.mu.Unlock() })
	f.rt.OnStatus(func(e registry.NodeStatusEvent) {
		f.mu.Lock()
		f.statuses = append(f.statuses, e.Status.Fill+" "+e.Status.Text)
		f.mu.Unlock()
	})
	f.SetBlock(1, []byte{0, 123, 0xff, 0xff, 0xff, 0xfe})
	f.Set(0x81, 0, 4)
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
	assert.Equal(t, map[string]any{"speed": 12.3, "count": -2.0, "door": true}, msg["payload"])
	assert.Equal(t, map[string]any{"speed": "m/s", "count": "pcs"}, msg["units"])
	assert.Equal(t, 1.0, msg["keep"])
	assert.NotZero(t, msg["timestamp"])
	_, statuses := f.seen()
	assert.Equal(t, []string{"green 3 values"}, statuses)
}

func TestOneMessagePerValue(t *testing.T) {
	f := setUp(t, map[string]any{"output": "each", "tags": []any{"door", " speed ", ""}})
	rec, err := nodetest.Run(nodetest.Context(f.rt), f.node, registry.Msg{"_msgid": "1"})
	require.NoError(t, err)
	all := rec.All()
	require.Len(t, all, 2)
	assert.Equal(t, []any{"door", true, nil}, []any{all[0].Msg["topic"], all[0].Msg["payload"], all[0].Msg["unit"]})
	assert.Equal(t, []any{"speed", 12.3, "m/s"}, []any{all[1].Msg["topic"], all[1].Msg["payload"], all[1].Msg["unit"]})
}

func TestReadBytes(t *testing.T) {
	f := setUp(t, map[string]any{"what": "range", "address": "DB1.DBB1", "count": 2.0})
	ask := func(instead any) (any, error) {
		msg, err := nodetest.Single(t, nodetest.Context(f.rt), f.node, registry.Msg{"s7": instead})
		return msg["payload"], err
	}
	payload, err := ask(nil)
	require.NoError(t, err)
	assert.Equal(t, []byte{123, 0xff}, payload)
	payload, err = ask(map[string]any{"address": "EB0", "count": 1.0})
	require.NoError(t, err)
	assert.Equal(t, []byte{4}, payload)
	for _, bad := range []any{"x", map[string]any{"address": 5.0}, map[string]any{"address": "x"}, map[string]any{"address": "M0.1"}, map[string]any{"count": "many"}, map[string]any{"count": 0.0}} {
		_, err = ask(bad)
		assert.Error(t, err, "%v", bad)
	}
}

func TestIntervalSendsChangesAndOneErrorPerFailure(t *testing.T) {
	f := setUp(t, map[string]any{"intervalMs": 10.0, "changes": true, "output": "each", "tags": []any{"speed", "door"}})
	rec := &nodetest.Recorder{}
	stop := nodetest.Start(t, f.node, f.rt, rec)
	rec.WaitFor(t, 2, 5*time.Second)
	time.Sleep(60 * time.Millisecond)
	assert.Equal(t, 2, rec.Len(), "nothing changed")
	f.SetBlock(1, []byte{0, 124, 0, 0, 0, 0})
	assert.Equal(t, "speed", rec.WaitFor(t, 3, 5*time.Second)[2].Msg["topic"])

	f.OnRequest(func(s7test.Request) s7test.Answer { return s7test.Answer{Error: 0x8104} })
	require.Eventually(t, func() bool { errs, _ := f.seen(); return len(errs) > 0 }, 5*time.Second, time.Millisecond)
	time.Sleep(60 * time.Millisecond)
	f.OnRequest(func(s7test.Request) s7test.Answer { return s7test.Answer{Item: 3} })
	require.Eventually(t, func() bool { errs, _ := f.seen(); return len(errs) == 2 }, 5*time.Second, time.Millisecond)
	f.OnRequest(nil)
	require.Eventually(t, func() bool { _, s := f.seen(); return s[len(s)-1] == "green 2 values" }, 5*time.Second, time.Millisecond)
	stop()
	errs, statuses := f.seen()
	assert.Contains(t, errs[0], "PUT/GET")
	assert.True(t, strings.Contains(strings.Join(statuses, ","), "red not allowed by the controller,red address not accessible"), "%v", statuses)
}

func TestConfig(t *testing.T) {
	for _, config := range []map[string]any{
		{}, {"plc": "p", "what": "x"}, {"plc": "p", "output": "x"}, {"plc": "p", "intervalMs": 5.0}, {"plc": "p", "what": "range", "address": "x"}, {"plc": "p", "what": "range", "intervalMs": 100.0},
	} {
		assert.Error(t, (&Node{}).SetConfig(config), "%v", config)
	}
	f := setUp(t, map[string]any{"tags": []any{"unknown"}})
	assert.ErrorContains(t, f.node.Start(nodetest.Context(f.rt), nil), "unknown")
	f.node.plc = "other"
	assert.ErrorContains(t, f.node.Start(nodetest.Context(f.rt), nil), "does not exist")
}

// A controller that does not answer must not hold up a flow that is stopped.
func TestCancellation(t *testing.T) {
	f := setUp(t, map[string]any{})
	f.OnRequest(func(s7test.Request) s7test.Answer { return s7test.Answer{Silent: true} })
	ctx, cancel := context.WithTimeout(nodetest.Context(f.rt), 30*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, err := nodetest.Run(ctx, f.node, registry.Msg{})
	assert.ErrorIs(t, err, context.DeadlineExceeded)
	assert.Less(t, time.Since(start), 150*time.Millisecond)
}
