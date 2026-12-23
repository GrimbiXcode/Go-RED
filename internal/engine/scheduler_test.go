package engine

import (
	"context"
	"fmt"
	"runtime"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/GrimbiXcode/Go-RED/internal/registry"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// recvNode is a node made of a Receive function.
type recvNode struct {
	receive func(context.Context, registry.Msg, registry.Output) error
}

func (n *recvNode) Receive(ctx context.Context, msg registry.Msg, out registry.Output) error {
	return n.receive(ctx, msg, out)
}
func (n *recvNode) SetConfig(map[string]any) error { return nil }

// sourceNode runs a function as its Start.
type sourceNode struct {
	start func(context.Context, registry.Output)
}

func (n *sourceNode) Start(ctx context.Context, out registry.Output) error {
	n.start(ctx, out)
	return nil
}
func (n *sourceNode) SetConfig(map[string]any) error { return nil }

// seen collects the "n" of messages in the order they came.
type seen struct {
	mu sync.Mutex
	n  []int
}

func (s *seen) add(msg registry.Msg) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.n = append(s.n, msg["n"].(int))
}

func (s *seen) all() []int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]int(nil), s.n...)
}

func upTo(n int) []int {
	out := make([]int, n)
	for i := range out {
		out[i] = i
	}
	return out
}

// schedEngine runs one flow src -> n1 -> n2 ... with the given node
// functions; source, if set, is wired to the first one.
func schedEngine(t *testing.T, buffer int, change func(*Flow), source func(context.Context, registry.Output), nodes ...func(context.Context, registry.Msg, registry.Output) error) *FlowEngine {
	t.Helper()
	reg := registry.NewNodeRegistry()
	flow := NewFlow("f", "f")
	prev := ""
	add := func(id string, node registry.Node) {
		require.NoError(t, reg.RegisterFactory(id, func() registry.Node { return node }, registry.NodeMetadata{Type: id}))
		flow.Nodes[id] = &Node{ID: id, Type: id, Config: map[string]any{}}
		if prev != "" {
			flow.Connections = append(flow.Connections, NodeConnection{ID: prev + id, SourceNode: prev, SourcePort: "output", TargetNode: id, TargetPort: "input"})
		}
		prev = id
	}
	if source != nil {
		add("src", &sourceNode{start: source})
	}
	for i, receive := range nodes {
		add(fmt.Sprintf("n%d", i+1), &recvNode{receive: receive})
	}
	if change != nil {
		change(flow)
	}
	e := NewFlowEngine(EngineConfig{MessageBufferSize: buffer, MaxInflightPerFlow: 64, DefaultTimeout: 2 * time.Second}, reg)
	require.NoError(t, e.Start())
	t.Cleanup(func() { _ = e.Stop() })
	require.NoError(t, e.Deploy(flow))
	return e
}

func pass(_ context.Context, msg registry.Msg, out registry.Output) error {
	out.Send(0, msg)
	return nil
}

func jitter(_ context.Context, msg registry.Msg, out registry.Output) error {
	if msg["n"].(int)%7 == 0 {
		time.Sleep(50 * time.Microsecond)
	}
	runtime.Gosched()
	out.Send(0, msg)
	return nil
}

func burst(n int) func(context.Context, registry.Output) {
	return func(ctx context.Context, out registry.Output) {
		for i := range n {
			if registry.SendWait(ctx, out, 0, registry.Msg{"n": i}) != nil {
				return
			}
		}
	}
}

func collect(s *seen) func(context.Context, registry.Msg, registry.Output) error {
	return func(_ context.Context, msg registry.Msg, _ registry.Output) error {
		s.add(msg)
		return nil
	}
}

func waitFor(t *testing.T, s *seen, n int) []int {
	t.Helper()
	require.Eventually(t, func() bool { return len(s.all()) >= n }, 10*time.Second, time.Millisecond)
	return s.all()
}

func TestScheduler_BurstFromASourceArrivesCompleteAndInOrder(t *testing.T) {
	s := &seen{}
	e := schedEngine(t, 100, nil, burst(5000), jitter, pass, jitter, collect(s))
	assert.Equal(t, upTo(5000), waitFor(t, s, 5000))
	assert.Zero(t, e.MessagesDropped())
}

func TestScheduler_MessagesMadeInsideTheFlowMayExceedTheLimit(t *testing.T) {
	s := &seen{}
	split := func(_ context.Context, _ registry.Msg, out registry.Output) error {
		for i := range 5000 {
			out.Send(0, registry.Msg{"n": i})
		}
		return nil
	}
	e := schedEngine(t, 100, nil, nil, split, jitter, collect(s))
	require.NoError(t, e.InjectMessage("f", "n1", nil))
	assert.Equal(t, upTo(5000), waitFor(t, s, 5000))
	assert.Zero(t, e.MessagesDropped())
}

func TestScheduler_HardLimitBoundsALoopAndTheLossIsShown(t *testing.T) {
	double := func(_ context.Context, msg registry.Msg, out registry.Output) error {
		out.Send(0, msg)
		out.Send(0, registry.CloneMsg(msg))
		return nil
	}
	e := schedEngine(t, 5, func(f *Flow) {
		f.Connections = append(f.Connections, NodeConnection{ID: "loop", SourceNode: "n1", SourcePort: "output", TargetNode: "n1", TargetPort: "input"})
	}, nil, double)
	require.NoError(t, e.InjectMessage("f", "n1", registry.Msg{"n": 1}))
	require.Eventually(t, func() bool { return e.GetMetrics("f")["n1"].Dropped > 0 }, 5*time.Second, time.Millisecond)
	assert.LessOrEqual(t, e.QueuedMessages()["f"], 5*hardLimitFactor)
	require.Eventually(t, func() bool {
		for _, d := range e.GetDebugLog("f") {
			if d.Level == DebugLevelError && d.NodeID == "n1" {
				return true
			}
		}
		return false
	}, 5*time.Second, 10*time.Millisecond, "the debug sidebar tells about the loss")
}

func TestScheduler_FullFlowMakesTheSourceWait(t *testing.T) {
	var sent atomic.Int64
	release := make(chan struct{})
	s := &seen{}
	e := schedEngine(t, 10, nil, func(ctx context.Context, out registry.Output) {
		for i := range 50 {
			if registry.SendWait(ctx, out, 0, registry.Msg{"n": i}) != nil {
				return
			}
			sent.Add(1)
		}
	}, func(ctx context.Context, msg registry.Msg, _ registry.Output) error {
		select {
		case <-release:
		case <-ctx.Done():
		}
		s.add(msg)
		return nil
	})
	require.Eventually(t, func() bool { return sent.Load() == 11 }, 2*time.Second, time.Millisecond, "one runs, ten wait")
	time.Sleep(50 * time.Millisecond)
	assert.EqualValues(t, 11, sent.Load())
	close(release)
	assert.Equal(t, upTo(50), waitFor(t, s, 50))
	assert.Zero(t, e.MessagesDropped())
}

func TestScheduler_OverflowDropLosesVisibly(t *testing.T) {
	result := make(chan error, 1)
	block := func(ctx context.Context, _ registry.Msg, _ registry.Output) error { <-ctx.Done(); return nil }
	e := schedEngine(t, 10, func(f *Flow) { f.Config.Overflow = OverflowDrop }, func(ctx context.Context, out registry.Output) {
		var err error
		for i := 0; i < 1000 && err == nil; i++ {
			err = registry.SendWait(ctx, out, 0, registry.Msg{"n": i})
		}
		result <- err
	}, block)
	assert.ErrorIs(t, <-result, registry.ErrFlowFull)
	assert.EqualValues(t, 1, e.GetMetrics("f")["src"].Dropped)
	assert.EqualValues(t, 1, e.MessagesDropped())
}

func TestScheduler_UndeployFreesAWaitingSourceAndCountsWhatWaited(t *testing.T) {
	result := make(chan error, 1)
	started := make(chan struct{}, 100)
	block := func(ctx context.Context, _ registry.Msg, _ registry.Output) error {
		started <- struct{}{}
		<-ctx.Done()
		return nil
	}
	e := schedEngine(t, 10, nil, func(ctx context.Context, out registry.Output) {
		var err error
		for i := 0; err == nil; i++ {
			err = registry.SendWait(ctx, out, 0, registry.Msg{"n": i})
		}
		result <- err
	}, block)
	<-started
	require.Eventually(t, func() bool { return e.QueuedMessages()["f"] == 10 }, 2*time.Second, time.Millisecond)
	start := time.Now()
	require.NoError(t, e.Undeploy("f"))
	assert.Less(t, time.Since(start), time.Second)
	assert.ErrorIs(t, <-result, context.Canceled)
	assert.EqualValues(t, 10, e.MessagesDropped())
	assert.Empty(t, started, "no message starts once the flow stops")
}

// waits answers the later messages first.
func waits(peak, running *atomic.Int64, allow bool) func(context.Context, registry.Msg, registry.Output) error {
	return func(ctx context.Context, msg registry.Msg, out registry.Output) error {
		now := running.Add(1)
		defer running.Add(-1)
		for p := peak.Load(); now > p && !peak.CompareAndSwap(p, now); p = peak.Load() {
		}
		if allow {
			registry.AllowNext(ctx)
		}
		time.Sleep(time.Duration(10-msg["n"].(int)) * 5 * time.Millisecond)
		out.Send(0, msg)
		return nil
	}
}

func TestScheduler_Processing(t *testing.T) {
	for _, tc := range []struct {
		name       string
		processing Processing
		allow      bool
		parallel   bool
	}{
		{"a node keeps the order", ProcessingAuto, false, false},
		{"a node that waits lets others start", ProcessingAuto, true, true},
		{"ordered ignores that", ProcessingOrdered, true, false},
		{"parallel", ProcessingParallel, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var peak, running atomic.Int64
			s := &seen{}
			schedEngine(t, 100, func(f *Flow) { f.Nodes["n1"].Processing = tc.processing }, burst(5), waits(&peak, &running, tc.allow), collect(s))
			got := waitFor(t, s, 5)
			if tc.parallel {
				assert.Greater(t, peak.Load(), int64(1))
				assert.NotEqual(t, upTo(5), got)
			} else {
				assert.EqualValues(t, 1, peak.Load())
				assert.Equal(t, upTo(5), got)
			}
		})
	}
}

func TestScheduler_OrderedWaitsForADeferredCompletion(t *testing.T) {
	var running, peak atomic.Int64
	s := &seen{}
	later := func(ctx context.Context, msg registry.Msg, out registry.Output) error {
		peak.Store(max(peak.Load(), running.Add(1)))
		done := registry.Defer(ctx)
		time.AfterFunc(5*time.Millisecond, func() {
			out.Send(0, msg)
			running.Add(-1)
			done(nil)
		})
		return nil
	}
	schedEngine(t, 100, func(f *Flow) { f.Nodes["n1"].Processing = ProcessingOrdered }, burst(10), later, collect(s))
	assert.Equal(t, upTo(10), waitFor(t, s, 10))
	assert.EqualValues(t, 1, peak.Load())
}

func TestScheduler_OrderedGoesOnWhenACompletionNeverComes(t *testing.T) {
	var got atomic.Int64
	schedEngine(t, 100, func(f *Flow) { f.Nodes["n1"].Processing = ProcessingOrdered }, burst(2), func(ctx context.Context, _ registry.Msg, _ registry.Output) error {
		registry.Defer(ctx)
		got.Add(1)
		return nil
	})
	require.Eventually(t, func() bool { return got.Load() == 2 }, 5*time.Second, 10*time.Millisecond, "after the node timeout")
}

func TestScheduler_OrderPerTopic(t *testing.T) {
	var mu sync.Mutex
	order := map[string][]int{}
	var running, peak atomic.Int64
	e := schedEngine(t, 100, func(f *Flow) { f.Nodes["n1"].Processing = ProcessingTopic }, func(ctx context.Context, out registry.Output) {
		for i := range 60 {
			_ = registry.SendWait(ctx, out, 0, registry.Msg{"n": i, "topic": fmt.Sprint(i % 3)})
		}
	}, func(_ context.Context, msg registry.Msg, _ registry.Output) error {
		now := running.Add(1)
		for p := peak.Load(); now > p && !peak.CompareAndSwap(p, now); p = peak.Load() {
		}
		time.Sleep(time.Millisecond)
		mu.Lock()
		order[msg["topic"].(string)] = append(order[msg["topic"].(string)], msg["n"].(int)/3)
		mu.Unlock()
		running.Add(-1)
		return nil
	})
	require.Eventually(t, func() bool { return e.GetMetrics("f")["n1"].Messages == 60 && running.Load() == 0 }, 5*time.Second, time.Millisecond)
	mu.Lock()
	defer mu.Unlock()
	for _, topic := range []string{"0", "1", "2"} {
		assert.Equal(t, upTo(20), order[topic])
	}
	assert.EqualValues(t, 3, peak.Load(), "one message per topic at a time")

	fr := runtimeOf(e, "f")
	require.Eventually(t, func() bool {
		fr.sched.mu.Lock()
		defer fr.sched.mu.Unlock()
		return len(fr.nodes()["n1"].topics) == 0
	}, time.Second, time.Millisecond, "topics without messages are forgotten")
}

func TestScheduler_OneSlotIsEnoughForAChain(t *testing.T) {
	s := &seen{}
	schedEngine(t, 5, func(f *Flow) { f.Config.MaxConcurrency = 1 }, burst(500), pass, pass, collect(s))
	assert.Equal(t, upTo(500), waitFor(t, s, 500))
}

func TestScheduler_DeployOfAModifiedNodeCountsWhatWaitedForIt(t *testing.T) {
	block := func(ctx context.Context, _ registry.Msg, _ registry.Output) error {
		select {
		case <-ctx.Done():
		case <-time.After(20 * time.Millisecond):
		}
		return nil
	}
	e := schedEngine(t, 100, nil, nil, pass, block)
	for i := range 20 {
		require.NoError(t, e.InjectMessage("f", "n1", registry.Msg{"n": i}))
	}
	require.Eventually(t, func() bool { return e.GetMetrics("f")["n1"].Messages == 20 }, time.Second, time.Millisecond)
	fr := runtimeOf(e, "f")
	inst := fr.nodes()["n2"]
	n := len(fr.sched.discard(inst))
	assert.Positive(t, n)
	assert.Zero(t, fr.sched.length())
	require.NoError(t, e.InjectMessage("f", "n2", registry.Msg{"n": 99}), "the lane works on")
	require.Eventually(t, func() bool { return int(e.GetMetrics("f")["n2"].Messages) == 20-n+1 }, time.Second, time.Millisecond)
}

func TestScheduler_RejectsUnknownSettings(t *testing.T) {
	f := NewFlow("f", "f")
	f.Nodes["n"] = &Node{ID: "n", Type: "x", Processing: "sometimes"}
	assert.ErrorContains(t, f.Validate(), "processing")
	f.Nodes["n"].Processing = ProcessingTopic
	assert.NoError(t, f.Validate())
	f.Config.Overflow = "explode"
	assert.ErrorContains(t, f.Validate(), "overflow")
}

func TestFifo(t *testing.T) {
	var q fifo[int]
	next, want := 0, 0
	for round := range 200 {
		for range round % 13 {
			q.push(next)
			next++
		}
		for range min(q.len(), round%11) {
			require.Equal(t, want, q.pop())
			want++
		}
	}
	for q.len() > 0 {
		require.Equal(t, want, q.pop())
		want++
	}
	assert.Equal(t, next, want)
}

// Stopping the engine cancels every node at once; what waited must not run
// into the cancelled context uncounted.
func TestScheduler_StoppingTheEngineCountsWhatWaited(t *testing.T) {
	started := make(chan struct{}, 100)
	e := schedEngine(t, 10, nil, func(ctx context.Context, out registry.Output) {
		for registry.SendWait(ctx, out, 0, registry.Msg{}) == nil {
		}
	}, func(ctx context.Context, _ registry.Msg, _ registry.Output) error {
		started <- struct{}{}
		<-ctx.Done()
		return nil
	})
	<-started
	require.Eventually(t, func() bool { return e.QueuedMessages()["f"] == 10 }, 2*time.Second, time.Millisecond)
	require.NoError(t, e.Stop())
	assert.EqualValues(t, 10, e.MessagesDropped())
	assert.Empty(t, started)
}
