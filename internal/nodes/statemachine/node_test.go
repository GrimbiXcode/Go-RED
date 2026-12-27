package statemachine

import (
	"context"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/GrimbiXcode/Go-RED/internal/nodes/nodetest"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

type (
	list = []any
	obj  = map[string]any
)

func machineConfig() obj {
	return obj{
		"states": list{obj{"name": "stopped"}, obj{"name": "running"}, obj{"name": "waiting", "limit": 300.0, "then": "stopped"}},
		"transitions": list{
			obj{"to": "running", "on": "condition", "condition": "payload.speed > 0"},
			obj{"from": "running", "event": "empty", "to": "waiting"},
			obj{"event": "stop", "to": "stopped"},
		},
	}
}

type flow struct {
	t     *testing.T
	node  *Node
	rec   *nodetest.Recorder
	rt    *registry.NodeRuntime
	clock time.Time
}

func run(t *testing.T, store registry.ContextStore, config obj) *flow {
	t.Helper()
	f := &flow{t: t, rec: &nodetest.Recorder{}, clock: time.UnixMilli(1_000_000)}
	f.node = &Node{now: func() time.Time { return f.clock }}
	require.NoError(t, f.node.SetConfig(config))
	f.rt = nodetest.Runtime(f.rec, registry.RuntimeOptions{NodeContext: store})
	require.NoError(t, f.node.Open(f.rt))
	return f
}

// send returns what came for a message, as "port payload".
func (f *flow) send(msg registry.Msg) []nodetest.Sent {
	f.t.Helper()
	f.rec.Reset()
	require.NoError(f.t, f.node.Receive(nodetest.Context(f.rt), msg, f.rec))
	return f.rec.All()
}

func (f *flow) wait(d time.Duration) { f.clock = f.clock.Add(d) }

func info(s nodetest.Sent) obj { return s.Msg["state"].(obj) }

func TestChanges(t *testing.T) {
	f := run(t, registry.NewMemoryContext(), machineConfig())
	speed := func(v float64) registry.Msg { return registry.Msg{"topic": "press", "payload": obj{"speed": v}} }
	out := f.send(speed(0))
	require.Len(t, out, 1)
	assert.Equal(t, portSame, out[0].Port)
	assert.Equal(t, obj{"speed": 0.0}, out[0].Msg["payload"])

	f.wait(10 * time.Second)
	out = f.send(speed(5))
	require.Len(t, out, 1)
	assert.Equal(t, portChanged, out[0].Port)
	assert.Equal(t, registry.Msg{"topic": "press", "payload": "running", "state": obj{"name": "running", "previous": "stopped", "event": "payload.speed > 0", "seconds": 10.0,
		"since": 1_010_000.0, "from": 1_000_000.0, "changes": 1.0, "totals": obj{"stopped": 10.0, "running": 0.0}}}, out[0].Msg)

	f.wait(5 * time.Second)
	out = f.send(speed(6))
	assert.Equal(t, portSame, out[0].Port)
	assert.Equal(t, 5.0, info(out[0])["seconds"])
	assert.Equal(t, obj{"stopped": 10.0, "running": 5.0}, info(out[0])["totals"])

	out = f.send(registry.Msg{"topic": "press", "payload": "empty"})
	assert.Equal(t, "waiting", out[0].Msg["payload"])
	assert.Equal(t, "empty", info(out[0])["event"])

	// Another topic is another machine, and "empty" means nothing to it.
	out = f.send(registry.Msg{"topic": "mill", "payload": "empty"})
	assert.Equal(t, portSame, out[0].Port)
	assert.Equal(t, "stopped", info(out[0])["name"])

	// The time that was over comes before the message.
	f.wait(400 * time.Second)
	out = f.send(speed(1))
	require.Len(t, out, 2)
	assert.Equal(t, "stopped", out[0].Msg["payload"])
	assert.Equal(t, "timeout", info(out[0])["event"])
	assert.Equal(t, 300.0, info(out[0])["seconds"])
	assert.Equal(t, "running", out[1].Msg["payload"])
	assert.Equal(t, 100.0, info(out[1])["seconds"])
	assert.Equal(t, obj{"stopped": 110.0, "running": 5.0, "waiting": 300.0}, info(out[1])["totals"])
}

func TestTimestamps(t *testing.T) {
	f := run(t, nil, machineConfig())
	at := func(ms float64, payload any) registry.Msg {
		return registry.Msg{"timestamp": ms, "payload": payload}
	}
	f.send(at(900_000, "x"))
	out := f.send(at(910_000, obj{"speed": 1.0}))
	assert.Equal(t, 10.0, info(out[0])["seconds"])
	out = f.send(at(905_000, "stop")) // came late
	assert.Equal(t, 0.0, info(out[0])["seconds"])
	assert.Equal(t, 910_000.0, info(out[0])["since"])
	out = f.send(at(9e9, obj{"speed": 1.0})) // a clock that is wrong
	assert.Equal(t, 1_000_000.0, info(out[0])["since"])
	assert.Error(t, f.node.Receive(nodetest.Context(f.rt), registry.Msg{"timestamp": "x"}, nil))
}

func TestReset(t *testing.T) {
	f := run(t, registry.NewMemoryContext(), machineConfig())
	for _, topic := range []string{"b", "a"} {
		f.send(registry.Msg{"topic": topic, "payload": obj{"speed": 1.0}})
	}
	f.send(registry.Msg{"topic": "c", "payload": "x"})
	f.wait(60 * time.Second)
	out := f.send(registry.Msg{"reset": "totals", "shift": "early"})
	require.Len(t, out, 3)
	assert.Equal(t, portSame, out[0].Port)
	assert.Equal(t, "a", out[0].Msg["topic"])
	assert.Equal(t, "early", out[0].Msg["shift"])
	assert.NotContains(t, out[0].Msg, "reset")
	assert.Equal(t, "running", out[0].Msg["payload"])
	assert.Equal(t, obj{"running": 60.0, "stopped": 0.0}, info(out[0])["totals"])

	f.wait(5 * time.Second)
	out = f.send(registry.Msg{"topic": "a", "payload": "stop"})
	assert.Equal(t, 65.0, info(out[0])["seconds"], "the state went on")
	assert.Equal(t, obj{"running": 5.0, "stopped": 0.0}, info(out[0])["totals"])
	assert.Equal(t, 1.0, info(out[0])["changes"])

	out = f.send(registry.Msg{"topic": "b", "reset": true})
	require.Len(t, out, 1)
	assert.Equal(t, portChanged, out[0].Port)
	assert.Equal(t, "reset", info(out[0])["event"])
	out = f.send(registry.Msg{"topic": "b", "payload": "x"})
	assert.Equal(t, obj{"stopped": 0.0}, info(out[0])["totals"])
	assert.Empty(t, f.send(registry.Msg{"reset": true}), "all are in the first state")
}

func TestKeepsTheState(t *testing.T) {
	store := registry.NewMemoryContext()
	f := run(t, store, machineConfig())
	f.send(registry.Msg{"topic": "a", "payload": obj{"speed": 1.0}})
	f = run(t, store, machineConfig())
	f.wait(30 * time.Second)
	out := f.send(registry.Msg{"topic": "a", "payload": "stop"})
	assert.Equal(t, "running", info(out[0])["previous"])
	assert.Equal(t, 30.0, info(out[0])["seconds"])

	f.send(registry.Msg{"topic": "a", "payload": obj{"speed": 1.0}})
	f = run(t, store, obj{"states": list{obj{"name": "off"}}})
	out = f.send(registry.Msg{"topic": "a", "payload": 1.0})
	assert.Equal(t, "off", info(out[0])["name"], "its state is gone")
}

// The time of a state ends without a message.
func TestLimit(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		n := &Node{now: time.Now}
		config := machineConfig()
		config["states"].(list)[0].(obj)["limit"], config["states"].(list)[0].(obj)["then"] = 3600.0, "waiting"
		require.NoError(t, n.SetConfig(config))
		rec := &nodetest.Recorder{}
		var status atomic.Value
		rt := nodetest.Runtime(rec, registry.RuntimeOptions{Status: func(s registry.Status) { status.Store(s.Text) }})
		require.NoError(t, n.Open(rt))
		ctx, cancel := context.WithCancel(nodetest.Context(rt))
		done := make(chan error, 1)
		go func() { done <- n.Start(ctx, rec) }()
		require.NoError(t, n.Receive(ctx, registry.Msg{"payload": obj{"speed": 1.0}}, rec))
		require.NoError(t, n.Receive(ctx, registry.Msg{"payload": "empty"}, rec))
		time.Sleep(299 * time.Second)
		synctest.Wait()
		assert.Equal(t, 2, rec.Len())
		time.Sleep(2 * time.Second)
		synctest.Wait()
		require.Equal(t, 3, rec.Len())
		assert.Equal(t, "stopped", rec.Last()["payload"])
		assert.Equal(t, 300.0, rec.Last()["state"].(obj)["seconds"])
		assert.Equal(t, "stopped", status.Load())
		time.Sleep(time.Hour)
		synctest.Wait()
		assert.Equal(t, 4, rec.Len())
		cancel()
		require.NoError(t, <-done)
	})
}

func TestErrors(t *testing.T) {
	f := run(t, nil, obj{"states": list{obj{"name": "a"}, obj{"name": "b"}}, "transitions": list{obj{"to": "b", "on": "condition", "condition": "payload"}}})
	assert.ErrorContains(t, f.node.Receive(nodetest.Context(f.rt), registry.Msg{"payload": "x"}, nil), `"x", not true or false`)
	assert.Len(t, f.send(registry.Msg{}), 1, "nothing is not true")

	states := list{obj{"name": "a"}, obj{"name": "b"}}
	arrow := func(o obj) obj { return obj{"states": states, "transitions": list{o}} }
	for want, config := range map[string]obj{
		"a state is required": {}, "state 1 has no name": {"states": list{obj{}}}, "two states": {"states": list{obj{"name": "a"}, obj{"name": "a "}}},
		"another state that follows": {"states": list{obj{"name": "a", "limit": 1.0, "then": "a"}}}, "less than nothing": {"states": list{obj{"name": "a", "limit": -1.0}}},
		`no state "c"`: arrow(obj{"from": "c", "to": "a"}), `1: there is no state ""`: arrow(obj{"event": "x"}), "no event": arrow(obj{"to": "a"}),
		"no condition": arrow(obj{"to": "a", "on": "condition"}), "for on": arrow(obj{"to": "a", "on": "x"}), "transition 1": arrow(obj{"to": "a", "on": "condition", "condition": "("}),
		"the event": {"event": obj{"type": "num", "value": "x"}},
	} {
		assert.ErrorContains(t, (&Node{}).SetConfig(config), want)
	}
}
