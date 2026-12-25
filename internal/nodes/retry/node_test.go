package retry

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

type attempt struct {
	msg  registry.Msg
	done func(error)
}

// flow stands for the engine and the nodes behind.
type flow struct {
	t    *testing.T
	node *Node
	bus  *registry.EventBus
	out  chan attempt
	rec  *nodetest.Recorder
	stop func()

	mu       sync.Mutex
	results  []error
	statuses []string
}

func run(t *testing.T, secondWired bool, config map[string]any) *flow {
	t.Helper()
	f := &flow{t: t, bus: registry.NewEventBus(), out: make(chan attempt, 100), rec: &nodetest.Recorder{}}
	f.node = &Node{jitter: func(d time.Duration) time.Duration { return d / 20 }}
	require.NoError(t, f.node.SetConfig(config))
	f.bus.OnStatus(func(e registry.NodeStatusEvent) {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.statuses = append(f.statuses, e.Status.Text)
	})
	rt := nodetest.Runtime(f.rec, registry.RuntimeOptions{
		NodeID: "r", Events: f.bus,
		Wired: func(port int) bool { return port == 0 || secondWired },
		ForwardTracked: func(_ int, msg registry.Msg, onFailure registry.Handling, done func(error)) error {
			assert.Equal(t, registry.Quiet, onFailure)
			f.out <- attempt{msg, done}
			return nil
		},
	})
	require.NoError(t, f.node.Open(rt))
	f.stop = nodetest.Start(t, f.node, rt, f.rec)
	return f
}

func (f *flow) send(msg registry.Msg) error {
	ctx := registry.WithExecution(context.Background(), registry.Execution{Defer: func() func(error) {
		return func(err error) {
			f.mu.Lock()
			defer f.mu.Unlock()
			f.results = append(f.results, err)
		}
	}})
	return f.node.Receive(ctx, msg, f.rec)
}

func (f *flow) next() attempt {
	f.t.Helper()
	select {
	case a := <-f.out:
		return a
	case <-time.After(5 * time.Second):
		f.t.Fatal("no attempt")
		return attempt{}
	}
}

func (f *flow) result() error {
	f.t.Helper()
	var err error
	require.Eventually(f.t, func() bool {
		f.mu.Lock()
		defer f.mu.Unlock()
		if len(f.results) != 1 {
			return false
		}
		err, f.results = f.results[0], nil
		return true
	}, 5*time.Second, time.Millisecond)
	return err
}

func (f *flow) open() int {
	f.node.mu.Lock()
	defer f.node.mu.Unlock()
	return len(f.node.held)
}

func TestRetry_RepeatsTheMessageAsItCame(t *testing.T) {
	f := run(t, false, map[string]any{"attempts": 3.0})
	require.NoError(t, f.send(registry.Msg{"payload": map[string]any{"a": 1.0}}))
	a := f.next()
	a.msg["payload"].(map[string]any)["a"] = 2.0
	a.done(errors.New("x"))
	a.done(errors.New("x")) // counts once
	a = f.next()
	assert.Equal(t, registry.Msg{"payload": map[string]any{"a": 1.0}, "retry": map[string]any{"attempt": 2.0, "attempts": 3.0}}, a.msg)
	assert.Empty(t, f.results)
	a.done(nil)
	assert.NoError(t, f.result())
	assert.Zero(t, f.open())
	assert.Empty(t, f.out)
}

func TestRetry_OthersDoNotWait(t *testing.T) {
	f := run(t, false, map[string]any{"pauseMs": 60000.0})
	require.NoError(t, f.send(registry.Msg{"payload": "a"}))
	f.next().done(errors.New("x"))
	require.NoError(t, f.send(registry.Msg{"payload": "b"}))
	a := f.next()
	assert.Equal(t, "b", a.msg["payload"])
	a.done(nil)
	assert.NoError(t, f.result())
	assert.Eventually(t, func() bool {
		f.mu.Lock()
		defer f.mu.Unlock()
		return len(f.statuses) > 0 && f.statuses[len(f.statuses)-1] == "1 to repeat: x"
	}, 3*time.Second, 5*time.Millisecond)

	require.NoError(t, f.send(registry.Msg{"reset": true}))
	assert.NoError(t, f.result())
	assert.Zero(t, f.open())
}

func TestRetry_GivesUp(t *testing.T) {
	broken := errors.New("broken")
	f := run(t, false, map[string]any{"attempts": 2.0})
	require.NoError(t, f.send(registry.Msg{"payload": 1.0}))
	f.next().done(broken)
	f.next().done(broken)
	err := f.result()
	assert.ErrorIs(t, err, broken)
	assert.EqualError(t, err, "retry: gave up after 2 attempts: broken")
	assert.Zero(t, f.rec.Len())

	f = run(t, true, map[string]any{"attempts": 1.0})
	require.NoError(t, f.send(registry.Msg{"payload": 1.0}))
	f.next().done(broken)
	assert.NoError(t, f.result(), "the second output has it")
	assert.Equal(t, []registry.Msg{{"payload": 1.0, "retry": map[string]any{"attempt": 1.0, "attempts": 1.0, "error": "broken"}}}, f.rec.Port(1))
}

func TestRetry_AChosenNodeConfirms(t *testing.T) {
	f := run(t, false, map[string]any{"confirm": "nodes", "nodes": []any{"work"}, "attempts": 3.0})
	require.NoError(t, f.send(registry.Msg{"payload": 1.0}))
	first := f.next()
	first.done(nil) // the next node is through, that does not count
	assert.Equal(t, 1, f.open())
	assert.Equal(t, registry.Unhandled, f.bus.PublishFailure(registry.NodeErrorEvent{NodeID: "work", Msg: registry.Msg{"_retry": "other/1/1"}, Err: errors.New("x")}))
	assert.Equal(t, registry.Quiet, f.bus.PublishFailure(registry.NodeErrorEvent{NodeID: "between", Msg: first.msg, Err: errors.New("x")}))
	second := f.next()
	assert.Equal(t, registry.Unhandled, f.bus.PublishFailure(registry.NodeErrorEvent{NodeID: "work", Msg: first.msg, Err: errors.New("x")}), "an old attempt")
	f.bus.PublishComplete(registry.NodeCompleteEvent{NodeID: "between", Msg: second.msg})
	assert.Equal(t, 1, f.open())
	f.bus.PublishComplete(registry.NodeCompleteEvent{NodeID: "work", Msg: second.msg})
	assert.NoError(t, f.result())
}

func TestRetry_WaitsOnlySoLongForAResult(t *testing.T) {
	f := run(t, false, map[string]any{"timeoutMs": 1000.0})
	require.NoError(t, f.send(registry.Msg{}))
	late := f.next()
	second := f.next()
	assert.Equal(t, 2.0, second.msg["retry"].(map[string]any)["attempt"])
	late.done(nil) // it did work after all
	assert.NoError(t, f.result())
	second.done(errors.New("twice"))
	assert.Zero(t, f.open())
}

func TestRetry_Pause(t *testing.T) {
	n := &Node{}
	require.NoError(t, n.SetConfig(map[string]any{"pauseMs": 1000.0, "maxPauseMs": 5000.0, "attempts": 100.0}))
	var got []time.Duration
	for _, attempt := range []int{1, 2, 3, 4, 99} {
		got = append(got, n.pause(attempt)/time.Second)
	}
	assert.Equal(t, []time.Duration{1, 2, 4, 5, 5}, got)

	require.NoError(t, n.Open(nodetest.Runtime(nil, registry.RuntimeOptions{})))
	for range 100 {
		assert.InDelta(t, time.Second, n.jitter(time.Second), float64(200*time.Millisecond))
	}
}

func TestRetry_Limit(t *testing.T) {
	f := run(t, false, nil)
	f.node.mu.Lock()
	for i := range int64(maxHeld) {
		f.node.held[i] = &held{id: i, done: func(error) {}, timer: time.NewTimer(time.Hour)}
	}
	f.node.mu.Unlock()
	assert.ErrorIs(t, f.send(registry.Msg{}), errFull)
	f.node.reset()
}

func TestRetry_SetConfig(t *testing.T) {
	for _, config := range []map[string]any{
		{"attempts": 0.0}, {"attempts": 101.0}, {"pauseMs": 1.0}, {"maxPauseMs": 500.0}, {"confirm": "x"}, {"confirm": "nodes"}, {"timeoutMs": 10.0},
	} {
		assert.Error(t, (&Node{}).SetConfig(config), "%v", config)
	}
}
