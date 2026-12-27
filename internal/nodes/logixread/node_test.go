package logixread

import (
	"context"
	"strings"
	"sync"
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

// fixture is a node with a controller of three values.
type fixture struct {
	*logixtest.PLC
	node *Node
	rt   *registry.NodeRuntime

	mu       sync.Mutex
	errs     []string
	statuses []string
}

func setUp(t *testing.T, config map[string]any) *fixture {
	f := &fixture{PLC: logixtest.New(t, logixtest.Options{Route: logix.Slot(0)}), node: &Node{}}
	plc := &logixplc.Node{}
	require.NoError(t, plc.SetConfig(map[string]any{"host": "127.0.0.1", "port": float64(f.Port()), "timeoutMs": 200.0, "tags": []any{
		map[string]any{"name": "speed", "address": "Program:Main.Speed", "scale": 0.1, "unit": "m/s"},
		map[string]any{"name": "count", "address": "Counts", "count": 2.0, "unit": "pcs"},
		map[string]any{"name": "door", "address": "Inputs.2"},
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
	f.Set("Program:Main.Speed", 0xc3, 2, 123, 0)
	f.Set("Counts", 0xc4, 4, 0xfe, 0xff, 0xff, 0xff, 5, 0, 0, 0)
	f.Set("Inputs", 0xc2, 1, 4)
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
	assert.Equal(t, map[string]any{"speed": 12.3, "count": []any{-2.0, 5.0}, "door": true}, msg["payload"])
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

func TestIntervalSendsChangesAndOneErrorPerFailure(t *testing.T) {
	f := setUp(t, map[string]any{"intervalMs": 10.0, "changes": true, "output": "each", "tags": []any{"speed", "count", "door"}})
	rec := &nodetest.Recorder{}
	stop := nodetest.Start(t, f.node, f.rt, rec)
	rec.WaitFor(t, 3, 5*time.Second)
	time.Sleep(60 * time.Millisecond)
	assert.Equal(t, 3, rec.Len(), "nothing changed")
	f.Set("Counts", 0xc4, 4, 0xfe, 0xff, 0xff, 0xff, 6, 0, 0, 0)
	assert.Equal(t, "count", rec.WaitFor(t, 4, 5*time.Second)[3].Msg["topic"])

	f.OnRequest(func(logixtest.Request) logixtest.Answer { return logixtest.Answer{Silent: true} })
	require.Eventually(t, func() bool { errs, _ := f.seen(); return len(errs) > 0 }, 5*time.Second, time.Millisecond)
	time.Sleep(60 * time.Millisecond)
	f.OnRequest(func(logixtest.Request) logixtest.Answer { return logixtest.Answer{Status: 0x0f} })
	require.Eventually(t, func() bool { errs, _ := f.seen(); return len(errs) == 2 }, 5*time.Second, time.Millisecond)
	f.OnRequest(nil)
	require.Eventually(t, func() bool { _, s := f.seen(); return s[len(s)-1] == "green 3 values" }, 5*time.Second, time.Millisecond)
	stop()
	errs, statuses := f.seen()
	assert.Contains(t, errs[0], "no answer")
	assert.True(t, strings.Contains(strings.Join(statuses, ","), "red no answer,red refused by the controller"), "%v", statuses)
}

func TestConfig(t *testing.T) {
	for _, config := range []map[string]any{
		{}, {"plc": "p", "output": "x"}, {"plc": "p", "intervalMs": 5.0},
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
	f.OnRequest(func(logixtest.Request) logixtest.Answer { return logixtest.Answer{Silent: true} })
	ctx, cancel := context.WithTimeout(nodetest.Context(f.rt), 30*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, err := nodetest.Run(ctx, f.node, registry.Msg{})
	assert.ErrorIs(t, err, context.DeadlineExceeded)
	assert.Less(t, time.Since(start), 150*time.Millisecond)
}
