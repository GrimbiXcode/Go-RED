package circuitbreaker

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/GrimbiXcode/Go-RED/internal/nodes/nodetest"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

var errBroken = errors.New("broken")

type attempt struct {
	msg  registry.Msg
	done func(error)
}

type flow struct {
	t    *testing.T
	node *Node
	rt   *registry.NodeRuntime
	rec  *nodetest.Recorder // outputs 1 and 2
	out  []attempt
	bus  *registry.EventBus

	mu      sync.Mutex
	clock   time.Time
	results []error
}

func run(t *testing.T, refusedWired bool, config map[string]any) *flow {
	t.Helper()
	f := &flow{t: t, rec: &nodetest.Recorder{}, clock: time.UnixMilli(1_000_000), bus: registry.NewEventBus()}
	f.node = &Node{now: func() time.Time { return f.clock }}
	require.NoError(t, f.node.SetConfig(config))
	f.rt = nodetest.Runtime(f.rec, registry.RuntimeOptions{
		NodeID: "b", NodeName: "press", Events: f.bus,
		Wired: func(port int) bool { return port != portRefused || refusedWired },
		ForwardTracked: func(_ int, msg registry.Msg, tr registry.Tracking) error {
			assert.Equal(t, registry.Quiet, tr.OnFailure(nil))
			f.out = append(f.out, attempt{msg, tr.Done})
			return nil
		},
	})
	require.NoError(t, f.node.Open(f.rt))
	return f
}

func (f *flow) send(payload any) error {
	ctx := registry.WithExecution(nodetest.Context(f.rt), registry.Execution{Defer: func() func(error) {
		return func(err error) {
			f.mu.Lock()
			defer f.mu.Unlock()
			f.results = append(f.results, err)
		}
	}})
	return f.node.Receive(ctx, registry.Msg{"payload": payload}, f.rec)
}

// through sends a message, expects it to pass and ends it with err.
func (f *flow) through(err error) {
	f.t.Helper()
	before := len(f.out)
	require.NoError(f.t, f.send("x"))
	require.Len(f.t, f.out, before+1)
	f.out[before].done(err)
}

func (f *flow) held(payload any) error {
	f.t.Helper()
	before := len(f.out)
	err := f.send(payload)
	require.Len(f.t, f.out, before)
	return err
}

func TestBreaker(t *testing.T) {
	f := run(t, true, map[string]any{"failures": 2.0, "pauseMs": 1000.0})
	f.through(errBroken)
	f.through(nil)
	f.through(errBroken) // not in a row
	assert.Empty(t, f.rec.Port(portState))
	f.through(errBroken)
	states := f.rec.Port(portState)
	require.Len(t, states, 1)
	assert.Equal(t, registry.Msg{"topic": "press", "payload": "open", "breaker": map[string]any{"state": "open", "error": "broken"}}, states[0])
	failed := f.rec.Port(portRefused)
	require.Len(t, failed, 3)
	assert.Equal(t, registry.Msg{"payload": "x", "breaker": map[string]any{"error": "broken"}}, failed[2])
	assert.Equal(t, []error{nil, nil, nil, nil}, f.results)

	require.NoError(t, f.held("y"))
	assert.Equal(t, "y", f.rec.Last()["payload"])
	assert.Contains(t, f.rec.Last()["breaker"].(map[string]any)["error"], "spared after failures, the last: broken")

	// A trial that fails starts the pause again, without telling.
	f.clock = f.clock.Add(time.Second)
	require.NoError(t, f.send("trial"))
	require.NoError(t, f.held("z")) // one at a time
	f.out[len(f.out)-1].done(errBroken)
	require.NoError(t, f.held("z"))
	assert.Len(t, f.rec.Port(portState), 1)

	f.clock = f.clock.Add(time.Second)
	f.through(nil)
	states = f.rec.Port(portState)
	require.Len(t, states, 2)
	assert.Equal(t, "closed", states[1]["payload"])
	f.through(errBroken)
	f.through(nil)
	assert.Len(t, f.rec.Port(portState), 2)
}

// What was under way when it opened says nothing about now.
func TestBreaker_LateResults(t *testing.T) {
	f := run(t, true, map[string]any{"failures": 1.0, "pauseMs": 1000.0})
	require.NoError(t, f.send(1.0))
	require.NoError(t, f.send(2.0))
	require.NoError(t, f.send(3.0))
	f.out[0].done(errBroken)
	f.out[1].done(nil)
	assert.NoError(t, f.held("x"), "still open")
	f.clock = f.clock.Add(time.Second)
	f.through(nil)
	f.out[2].done(errBroken)
	f.through(nil)
	assert.Len(t, f.rec.Port(portState), 2)
}

func TestBreaker_WithoutASecondOutput(t *testing.T) {
	f := run(t, false, map[string]any{"failures": 1.0})
	f.through(errBroken)
	require.Len(t, f.results, 1)
	assert.ErrorIs(t, f.results[0], errBroken)
	assert.ErrorIs(t, f.held("x"), errBroken)
	require.NoError(t, f.node.Receive(nodetest.Context(f.rt), registry.Msg{"reset": true}, f.rec))
	f.through(nil)
	assert.Len(t, f.rec.Port(portState), 2)
}

func TestBreaker_ChosenNode(t *testing.T) {
	f := run(t, true, map[string]any{"failures": 1.0, "confirm": "nodes", "nodes": []any{"work"}})
	require.NoError(t, f.send(1.0))
	f.out[0].done(nil) // the next node, which only prepares
	assert.Empty(t, f.results)
	f.bus.PublishComplete(registry.NodeCompleteEvent{NodeID: "other", Msg: f.out[0].msg})
	assert.Empty(t, f.results)
	f.bus.PublishComplete(registry.NodeCompleteEvent{NodeID: "work", Msg: f.out[0].msg})
	assert.Equal(t, []error{nil}, f.results)

	require.NoError(t, f.send(2.0))
	assert.Equal(t, registry.Quiet, f.bus.PublishFailure(registry.NodeErrorEvent{NodeID: "between", Msg: f.out[1].msg, Err: errBroken}))
	assert.Len(t, f.rec.Port(portState), 1)
	assert.Len(t, f.rec.Port(portRefused), 1)
}

func TestBreaker_NoResultIsAFailure(t *testing.T) {
	f := run(t, false, map[string]any{"timeoutMs": 1000.0})
	f.node.Timeout = 5 * time.Millisecond
	require.NoError(t, f.send(1.0))
	require.Eventually(t, func() bool { f.mu.Lock(); defer f.mu.Unlock(); return len(f.results) == 1 }, 5*time.Second, time.Millisecond)
	assert.ErrorIs(t, f.results[0], errTimeout)
	f.out[0].done(nil) // too late
	assert.Len(t, f.results, 1)
}

func TestBreaker_Status(t *testing.T) {
	f := run(t, true, map[string]any{"failures": 2.0, "pauseMs": 1500.0})
	var last string
	f.bus.OnStatus(func(e registry.NodeStatusEvent) { last = e.Status.Text })
	show := func() string { f.node.showStatus(); return last }
	assert.Equal(t, "closed", show())
	f.through(errBroken)
	assert.Equal(t, "closed, 1 of 2 failures", show())
	f.through(errBroken)
	assert.Equal(t, "open for 2s", show())
	f.clock = f.clock.Add(1500 * time.Millisecond)
	assert.Equal(t, "open, the next message is a trial", show())
	require.NoError(t, f.send("x"))
	assert.Equal(t, "open, trying", show())
}

// A stop waits a moment for what is under way and then lets it fail.
func TestBreaker_Stop(t *testing.T) {
	f := run(t, true, nil)
	ctx, cancel := context.WithCancel(nodetest.Context(f.rt))
	require.NoError(t, f.send(1.0))
	cancel()
	started := time.Now()
	require.NoError(t, f.node.Start(ctx, f.rec))
	assert.Less(t, time.Since(started), stopWait+2*time.Second)
	require.Len(t, f.results, 1)
	assert.ErrorIs(t, f.results[0], errStopped)
	assert.Empty(t, f.rec.Port(portRefused))
}

func TestBreaker_Config(t *testing.T) {
	for _, config := range []map[string]any{{"failures": 0.0}, {"pauseMs": 1.0}, {"confirm": "x"}, {"confirm": "nodes"}, {"timeoutMs": 1.0}} {
		assert.Error(t, (&Node{}).SetConfig(config), "%v", config)
	}
}
