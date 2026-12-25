package queuenode

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/GrimbiXcode/Go-RED/internal/msgcodec"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

// store is a registry.Queue in memory that calls back on its own goroutine,
// like the one on disk.
type store struct {
	mu      sync.Mutex
	last    int64
	entries []registry.QueueEntry
	calls   chan func()
	broken  error
}

func newStore(t *testing.T) *store {
	s := &store{calls: make(chan func(), 1000)}
	stop := make(chan struct{})
	t.Cleanup(func() { close(stop) })
	go func() {
		for {
			select {
			case f := <-s.calls:
				f()
			case <-stop:
				return
			}
		}
	}()
	return s
}

func (s *store) Put(_ context.Context, data []byte, stored func(error)) error {
	s.calls <- func() {
		s.mu.Lock()
		err := s.broken
		if err == nil {
			s.last++
			s.entries = append(s.entries, registry.QueueEntry{ID: s.last, At: time.Now(), Data: data})
		}
		s.mu.Unlock()
		stored(err)
	}
	return nil
}

func (s *store) Next(after int64, n int) (out []registry.QueueEntry, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, e := range s.entries {
		if e.ID > after && len(out) < n {
			out = append(out, e)
		}
	}
	return out, nil
}

func (s *store) Last(int64, int) ([]registry.QueueEntry, error) { return nil, nil }
func (s *store) Sync() error                                    { return nil }

func (s *store) Failed(id int64, attempts int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.entries {
		if s.entries[i].ID == id {
			s.entries[i].Attempts = attempts
		}
	}
}

func (s *store) Remove(id int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.entries {
		if s.entries[i].ID == id {
			s.entries = append(s.entries[:i], s.entries[i+1:]...)
			return
		}
	}
}

func (s *store) Clear(_ context.Context, cleared func(error)) error {
	s.calls <- func() {
		s.mu.Lock()
		s.entries = nil
		s.mu.Unlock()
		cleared(nil)
	}
	return nil
}

func (s *store) Size() (n int, bytes int64, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, e := range s.entries {
		bytes += int64(len(e.Data))
	}
	return len(s.entries), bytes, nil
}

func (s *store) len() int { n, _, _ := s.Size(); return n }

// sent is a message a queue node handed on.
type sent struct {
	msg  registry.Msg
	done func(error)
}

// flow stands for the engine and the nodes behind the queue.
type flow struct {
	t      *testing.T
	node   *Node
	store  *store
	events *registry.EventBus
	out    chan sent
	second chan registry.Msg
	stop   func()

	mu       sync.Mutex
	wired    [2]bool
	lost     int
	statuses []registry.Status
	warned   []string
}

func (f *flow) Send(port int, msg registry.Msg) { f.second <- msg }

func run(t *testing.T, s *store, config map[string]any) *flow {
	t.Helper()
	f := &flow{t: t, node: &Node{}, store: s, events: registry.NewEventBus(), out: make(chan sent, 1000), second: make(chan registry.Msg, 1000), wired: [2]bool{true, true}}
	full := map[string]any{"retryMs": 100.0}
	for k, v := range config {
		full[k] = v
	}
	require.NoError(t, f.node.SetConfig(full))
	f.events.OnStatus(func(e registry.NodeStatusEvent) {
		f.mu.Lock()
		f.statuses = append(f.statuses, e.Status)
		f.mu.Unlock()
	})
	rt := registry.NewNodeRuntime(registry.RuntimeOptions{
		FlowID: "f", NodeID: "q", NodeType: "queue", Events: f.events,
		Queue: func() (registry.Queue, error) { return s, nil },
		Wired: func(port int) bool { f.mu.Lock(); defer f.mu.Unlock(); return f.wired[port] },
		Lost:  func(n int) { f.mu.Lock(); f.lost += n; f.mu.Unlock() },
		Debug: func(d registry.DebugOutput) {
			f.mu.Lock()
			f.warned = append(f.warned, fmt.Sprint(d.Payload))
			f.mu.Unlock()
		},
		SendTracked: func(ctx context.Context, port int, msg registry.Msg, _ registry.Handling, done func(error)) error {
			f.mu.Lock()
			defer f.mu.Unlock()
			if !f.wired[port] {
				return registry.ErrNotWired
			}
			f.out <- sent{msg, done}
			return nil
		},
	})
	require.NoError(t, f.node.Open(rt))
	ctx, cancel := context.WithCancel(registry.WithRuntime(context.Background(), rt))
	ended := make(chan struct{})
	go func() { defer close(ended); assert.NoError(t, f.node.Start(ctx, f)) }()
	var once sync.Once
	f.stop = func() {
		once.Do(func() {
			cancel()
			select {
			case <-ended:
			case <-time.After(3 * time.Second):
				t.Error("Start did not end")
			}
			assert.NoError(t, f.node.Close())
		})
	}
	t.Cleanup(f.stop)
	return f
}

func (f *flow) put(msg registry.Msg) error {
	return f.node.Receive(context.Background(), msg, f)
}

func (f *flow) next() sent {
	f.t.Helper()
	select {
	case s := <-f.out:
		return s
	case <-time.After(3 * time.Second):
		f.t.Fatal("no message came")
		return sent{}
	}
}

func (f *flow) refused() map[string]any {
	f.t.Helper()
	select {
	case msg := <-f.second:
		info := msg[keyInfo].(map[string]any)
		info["payload"] = msg["payload"]
		return info
	case <-time.After(3 * time.Second):
		f.t.Fatal("nothing was given up")
		return nil
	}
}

func (f *flow) quiet() {
	f.t.Helper()
	select {
	case s := <-f.out:
		f.t.Fatalf("unexpected: %v", s.msg)
	case <-time.After(30 * time.Millisecond):
	}
}

func (f *flow) empty() {
	f.t.Helper()
	require.Eventually(f.t, func() bool { return f.store.len() == 0 }, 3*time.Second, time.Millisecond)
}

func TestNode_HandsOnOneAfterAnotherUntilConfirmed(t *testing.T) {
	f := run(t, newStore(t), nil)
	for i := range 3 {
		require.NoError(t, f.put(registry.Msg{"payload": i}))
	}
	for i := range 3 {
		s := f.next()
		assert.EqualValues(t, i, s.msg["payload"])
		assert.EqualValues(t, 0, s.msg[keyInfo].(map[string]any)["attempts"])
		f.quiet()
		s.done(nil)
	}
	f.empty()
}

func TestNode_RepeatsWhatFailedBeforeTheOthers(t *testing.T) {
	f := run(t, newStore(t), nil)
	require.NoError(t, f.put(registry.Msg{"payload": "a"}))
	require.NoError(t, f.put(registry.Msg{"payload": "b"}))
	for attempt := range 2 {
		s := f.next()
		assert.Equal(t, "a", s.msg["payload"])
		assert.EqualValues(t, attempt, s.msg[keyInfo].(map[string]any)["attempts"])
		s.done(errors.New("no route"))
		f.quiet() // a pause of 100 ms
	}
	s := f.next()
	assert.Equal(t, "a", s.msg["payload"])
	s.done(nil)
	s = f.next()
	assert.Equal(t, "b", s.msg["payload"])
	s.done(nil)
	f.empty()
}

func TestNode_ContinuesAfterARestart(t *testing.T) {
	s := newStore(t)
	f := run(t, s, nil)
	require.NoError(t, f.put(registry.Msg{"payload": "a"}))
	require.NoError(t, f.put(registry.Msg{"payload": "b"}))
	one := f.next()
	go func() { time.Sleep(20 * time.Millisecond); one.done(nil) }()
	f.stop() // waits for the message under way

	f = run(t, s, nil)
	two := f.next()
	assert.Equal(t, "b", two.msg["payload"])
	f.stop()
	two.done(errors.New("stopped"))
	f = run(t, s, nil)
	three := f.next()
	assert.Equal(t, "b", three.msg["payload"])
	assert.EqualValues(t, 0, three.msg[keyInfo].(map[string]any)["attempts"], "a stop is no failure")
}

func TestNode_SeveralAtATime(t *testing.T) {
	f := run(t, newStore(t), map[string]any{"parallel": 3.0})
	for i := range 5 {
		require.NoError(t, f.put(registry.Msg{"payload": i}))
	}
	a, b, c := f.next(), f.next(), f.next()
	f.quiet()
	b.done(nil)
	d := f.next()
	assert.EqualValues(t, 3, d.msg["payload"])
	a.done(errors.New("x"))
	c.done(errors.New("x"))
	d.done(errors.New("x"))
	again := f.next()
	assert.EqualValues(t, 0, again.msg["payload"])
	f.quiet() // one alone, until it works
	again.done(nil)
	got := map[any]bool{}
	for range 3 {
		s := f.next()
		got[s.msg["payload"]] = true
		s.done(nil)
	}
	assert.Equal(t, map[any]bool{2.0: true, 3.0: true, 4.0: true}, got)
	f.empty()
}

func TestNode_ChosenNodesConfirm(t *testing.T) {
	f := run(t, newStore(t), map[string]any{"confirm": ConfirmNodes, "nodes": []any{"work"}})
	require.NoError(t, f.put(registry.Msg{"payload": "a"}))
	s := f.next()
	s.done(nil)
	f.events.PublishComplete(registry.NodeCompleteEvent{NodeID: "other", Msg: s.msg})
	f.events.PublishComplete(registry.NodeCompleteEvent{NodeID: "work", Msg: registry.Msg{keyToken: "q2/1/0"}})
	f.events.PublishComplete(registry.NodeCompleteEvent{NodeID: "work"})
	f.quiet()
	assert.Equal(t, 1, f.store.len())

	f.events.PublishFailure(registry.NodeErrorEvent{NodeID: "between", Msg: s.msg, Err: errors.New("x")})
	again := f.next()
	f.events.PublishFailure(registry.NodeErrorEvent{NodeID: "work", Msg: s.msg, Err: errors.New("late news of the first attempt")})
	f.quiet()
	f.events.PublishComplete(registry.NodeCompleteEvent{NodeID: "work", Msg: again.msg})
	f.empty()
}

func TestNode_GivesUpAfterTheLastAttempt(t *testing.T) {
	f := run(t, newStore(t), map[string]any{"attempts": 2.0})
	require.NoError(t, f.put(registry.Msg{"payload": "a"}))
	require.NoError(t, f.put(registry.Msg{"payload": "b"}))
	f.next().done(errors.New("one"))
	f.next().done(errors.New("two"))
	info := f.refused()
	assert.Equal(t, "a", info["payload"])
	assert.Equal(t, reasonAttempts, info["reason"])
	assert.Equal(t, "two", info["error"])
	assert.EqualValues(t, 2, info["attempts"])
	s := f.next()
	assert.Equal(t, "b", s.msg["payload"])
	s.done(nil)
	f.empty()
}

func TestNode_CountsAsLostWhatNobodyTakes(t *testing.T) {
	f := run(t, newStore(t), map[string]any{"attempts": 1.0})
	f.mu.Lock()
	f.wired[1] = false
	f.mu.Unlock()
	require.NoError(t, f.put(registry.Msg{"payload": "a"}))
	f.next().done(errors.New("one"))
	f.empty()
	f.mu.Lock()
	defer f.mu.Unlock()
	assert.Equal(t, 1, f.lost)
}

func TestNode_NoConfirmationInTime(t *testing.T) {
	f := run(t, newStore(t), nil)
	f.node.mu.Lock()
	f.node.Timeout = 50 * time.Millisecond
	f.node.mu.Unlock()
	require.NoError(t, f.put(registry.Msg{"payload": "a"}))
	first := f.next()
	again := f.next()
	assert.EqualValues(t, 1, again.msg[keyInfo].(map[string]any)["attempts"])
	first.done(nil) // it did work, only late
	f.empty()
}

func TestNode_WaitsForAWire(t *testing.T) {
	f := run(t, newStore(t), map[string]any{"attempts": 1.0})
	f.mu.Lock()
	f.wired[0] = false
	f.mu.Unlock()
	require.NoError(t, f.put(registry.Msg{"payload": "a"}))
	time.Sleep(250 * time.Millisecond)
	f.mu.Lock()
	f.wired[0] = true
	f.mu.Unlock()
	s := f.next()
	assert.EqualValues(t, 0, s.msg[keyInfo].(map[string]any)["attempts"])
	s.done(nil)
	f.empty()
}

func TestNode_FullRefusesOrGivesUpTheOldest(t *testing.T) {
	f := run(t, newStore(t), map[string]any{"maxMessages": 2.0})
	require.NoError(t, f.put(registry.Msg{"payload": "a"}))
	require.NoError(t, f.put(registry.Msg{"payload": "b"}))
	assert.ErrorIs(t, f.put(registry.Msg{"payload": "c"}), errFull)
	f.next().done(nil)
	require.Eventually(t, func() bool { return f.put(registry.Msg{"payload": "d"}) == nil }, time.Second, time.Millisecond)

	f = run(t, newStore(t), map[string]any{"maxMessages": 2.0, "maxMB": 1.0, "full": FullOldest})
	require.NoError(t, f.put(registry.Msg{"payload": "a"}))
	under := f.next()
	assert.ErrorContains(t, f.put(registry.Msg{"payload": make([]byte, 1<<20)}), "larger")
	require.NoError(t, f.put(registry.Msg{"payload": "b"}))
	require.Eventually(t, func() bool { return f.store.len() == 2 }, time.Second, time.Millisecond)
	time.Sleep(5 * time.Millisecond)
	require.NoError(t, f.put(registry.Msg{"payload": "c"}))
	info := f.refused()
	assert.Equal(t, "b", info["payload"], "a is under way")
	assert.Equal(t, reasonFull, info["reason"])
	under.done(nil)
	s := f.next()
	assert.Equal(t, "c", s.msg["payload"])
	s.done(nil)
	f.empty()
}

func TestNode_GivesUpWhatIsTooOld(t *testing.T) {
	s := newStore(t)
	for i := range 200 {
		data, _, _ := msgcodec.Encode(registry.Msg{"payload": i})
		at := time.Now()
		if i < 199 {
			at = at.Add(-time.Hour)
		}
		s.last++
		s.entries = append(s.entries, registry.QueueEntry{ID: s.last, At: at, Data: data})
	}
	f := run(t, s, map[string]any{"maxAgeMs": 60000.0})
	for i := range 199 {
		info := f.refused()
		assert.EqualValues(t, i, info["payload"])
		assert.Equal(t, reasonAge, info["reason"])
	}
	last := f.next()
	assert.EqualValues(t, 199, last.msg["payload"])
	last.done(nil)
	f.empty()
}

func TestNode_ResetEmptiesTheQueue(t *testing.T) {
	f := run(t, newStore(t), nil)
	require.NoError(t, f.put(registry.Msg{"payload": "a"}))
	require.NoError(t, f.put(registry.Msg{"payload": "b"}))
	old := f.next()
	require.NoError(t, f.put(registry.Msg{"reset": true}))
	require.NoError(t, f.put(registry.Msg{"payload": "c"}))
	s := f.next()
	assert.Equal(t, "c", s.msg["payload"])
	old.done(nil)
	s.done(nil)
	f.empty()
	f.node.mu.Lock()
	defer f.node.mu.Unlock()
	assert.Zero(t, f.node.entries+f.node.coming)
	assert.Zero(t, f.node.entryBytes+f.node.comingBytes)
}

func TestNode_DamagedEntryDoesNotStopTheOthers(t *testing.T) {
	s := newStore(t)
	s.last = 1
	s.entries = []registry.QueueEntry{{ID: 1, At: time.Now(), Data: []byte("{")}}
	f := run(t, s, nil)
	require.NoError(t, f.put(registry.Msg{"payload": "a"}))
	assert.Equal(t, reasonDamaged, f.refused()["reason"])
	f.next().done(nil)
	f.empty()
}

func TestNode_StatusBacklogAndWarnings(t *testing.T) {
	f := run(t, newStore(t), map[string]any{"maxMessages": 2.0})
	require.NoError(t, f.put(registry.Msg{"payload": "a", "_httpResponse": func() {}}))
	require.NoError(t, f.put(registry.Msg{"payload": "b", "_httpResponse": func() {}}))
	require.Eventually(t, func() bool { b := Backlogs(); return len(b) == 1 && b[0].Messages == 2 }, time.Second, time.Millisecond)
	b := Backlogs()[0]
	assert.Equal(t, "f", b.FlowID)
	assert.Positive(t, b.Bytes)
	assert.WithinDuration(t, time.Now(), b.Oldest, 5*time.Second)
	f.next().done(errors.New("connection refused"))
	require.Eventually(t, func() bool {
		f.mu.Lock()
		defer f.mu.Unlock()
		return len(f.statuses) > 0 && f.statuses[len(f.statuses)-1] == registry.Status{Fill: "red", Shape: "ring", Text: "full, 2 waiting: connection refused"}
	}, 3*time.Second, 5*time.Millisecond)
	f.mu.Lock()
	assert.Len(t, f.warned, 1, "once per property")
	f.mu.Unlock()
	f.stop()
	assert.Empty(t, Backlogs())
}

func TestNode_StorageErrors(t *testing.T) {
	n := &Node{}
	require.NoError(t, n.SetConfig(nil))
	assert.ErrorIs(t, n.Receive(context.Background(), registry.Msg{}, nil), errNotReady)
	rt := registry.NewNodeRuntime(registry.RuntimeOptions{})
	assert.ErrorIs(t, n.Open(rt), registry.ErrNoQueues)
	assert.ErrorIs(t, n.Receive(context.Background(), registry.Msg{}, nil), registry.ErrNoQueues)

	s := newStore(t)
	s.broken = errors.New("disk full")
	f := run(t, s, nil)
	got := make(chan error, 1)
	ctx := registry.WithExecution(context.Background(), registry.Execution{Defer: func() func(error) { return func(err error) { got <- err } }})
	require.NoError(t, f.node.Receive(ctx, registry.Msg{"payload": 1}, f))
	assert.ErrorContains(t, <-got, "disk full")
	f.node.mu.Lock()
	defer f.node.mu.Unlock()
	assert.Zero(t, f.node.coming)
}

func TestNode_Config(t *testing.T) {
	for _, bad := range []map[string]any{
		{"confirm": "x"}, {"confirm": ConfirmNodes}, {"parallel": 0.0}, {"parallel": 101.0}, {"timeoutMs": 10.0},
		{"retryMs": 1.0}, {"attempts": -1.0}, {"maxAgeMs": -1.0}, {"maxMessages": 0.0}, {"maxMB": 0.0}, {"full": "x"},
	} {
		assert.Error(t, (&Node{}).SetConfig(bad), "%v", bad)
	}
}
