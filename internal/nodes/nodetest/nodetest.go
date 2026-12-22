// Package nodetest helps node packages test their nodes without an engine:
// a Recorder captures what a node sends, Run drives one Receive call, and
// Runtime builds a registry.NodeRuntime whose Send lands in a Recorder.
// It is imported from _test.go files only.
package nodetest

import (
	"context"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

// Sent is one message a node sent.
type Sent struct {
	Port int
	Msg  registry.Msg
}

// Recorder is a registry.Output that records every message. It is safe for
// concurrent use, so it also captures sends from timers and goroutines.
type Recorder struct {
	mu   sync.Mutex
	sent []Sent
}

// Send implements registry.Output.
func (r *Recorder) Send(port int, msg registry.Msg) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.sent = append(r.sent, Sent{Port: port, Msg: msg})
}

// All returns a copy of everything sent so far, in order.
func (r *Recorder) All() []Sent {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]Sent(nil), r.sent...)
}

// Len is the number of messages sent so far.
func (r *Recorder) Len() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.sent)
}

// Port returns the messages sent on port, in order.
func (r *Recorder) Port(port int) []registry.Msg {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []registry.Msg
	for _, s := range r.sent {
		if s.Port == port {
			out = append(out, s.Msg)
		}
	}
	return out
}

// Last returns the most recent message, or nil.
func (r *Recorder) Last() registry.Msg {
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.sent) == 0 {
		return nil
	}
	return r.sent[len(r.sent)-1].Msg
}

// Reset forgets everything recorded.
func (r *Recorder) Reset() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.sent = nil
}

// WaitFor waits until at least n messages were sent and fails the test after
// timeout. It returns the recorded messages.
func (r *Recorder) WaitFor(t testing.TB, n int, timeout time.Duration) []Sent {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for {
		if all := r.All(); len(all) >= n {
			return all
		}
		if time.Now().After(deadline) {
			t.Fatalf("waited %v for %d messages, got %d", timeout, n, r.Len())
		}
		time.Sleep(time.Millisecond)
	}
}

// Run calls node.Receive(ctx, msg) with a fresh Recorder and returns it with
// Receive's error. A nil ctx means context.Background().
func Run(ctx context.Context, node registry.InputNode, msg registry.Msg) (*Recorder, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	rec := &Recorder{}
	err := node.Receive(ctx, msg, rec)
	return rec, err
}

// Single runs node once and returns the only message it sent on port 0, nil
// when it sent nothing. It fails the test when the node sent on another
// port or more than once.
func Single(t testing.TB, ctx context.Context, node registry.InputNode, msg registry.Msg) (registry.Msg, error) {
	t.Helper()
	rec, err := Run(ctx, node, msg)
	all := rec.All()
	switch {
	case len(all) == 0:
		return nil, err
	case len(all) > 1 || all[0].Port != 0:
		t.Fatalf("expected at most one message on port 0, got %+v", all)
	}
	return all[0].Msg, err
}

// Runtime builds a NodeRuntime from opts whose Send records into rec (opts.Send
// is replaced). Use Context to attach it to a context.
func Runtime(rec *Recorder, opts registry.RuntimeOptions) *registry.NodeRuntime {
	if rec != nil {
		opts.Send = rec.Send
	}
	return registry.NewNodeRuntime(opts)
}

// Context returns a background context carrying rt.
func Context(rt *registry.NodeRuntime) context.Context {
	return registry.WithRuntime(context.Background(), rt)
}

// Ports runs node once and returns what it sent keyed by port index ("0",
// "1", ...), the last message per port. Ports with nothing sent are absent.
func Ports(ctx context.Context, node registry.InputNode, msg registry.Msg) (map[string]registry.Msg, error) {
	rec, err := Run(ctx, node, msg)
	out := make(map[string]registry.Msg)
	for _, s := range rec.All() {
		out[strconv.Itoa(s.Port)] = s.Msg
	}
	return out, err
}

// Start runs node.Start(ctx, out) in a goroutine, ctx carrying rt (nil for
// none). For a registry.EagerlyReadyNode it waits until the node signals
// ready, so events published afterwards are observed without sleeping. The
// returned stop cancels the context and fails the test unless Start returns
// within a second; it is also registered with t.Cleanup.
func Start(t testing.TB, node registry.Starter, rt *registry.NodeRuntime, out registry.Output) (stop func()) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	if rt != nil {
		ctx = registry.WithRuntime(ctx, rt)
	}
	ready := make(chan struct{})
	var once sync.Once
	ctx = registry.WithReady(ctx, func() { once.Do(func() { close(ready) }) })

	returned := make(chan error, 1)
	go func() { returned <- node.Start(ctx, out) }()

	if _, eager := node.(registry.EagerlyReadyNode); eager {
		select {
		case <-ready:
		case <-time.After(time.Second):
			cancel()
			t.Fatal("node did not signal ready within 1s")
		}
	}

	var stopOnce sync.Once
	stop = func() {
		stopOnce.Do(func() {
			cancel()
			select {
			case err := <-returned:
				if err != nil {
					t.Errorf("Start returned %v", err)
				}
			case <-time.After(time.Second):
				t.Errorf("Start did not return within 1s of cancellation")
			}
		})
	}
	t.Cleanup(stop)
	return stop
}

// FullFlow is an Output that behaves like a flow with too many messages
// waiting: registry.SendWait blocks until Open is called, then it records
// like a Recorder. Send, which must not be used for messages from outside,
// records at once.
type FullFlow struct {
	Recorder
	open chan struct{}
	once sync.Once
}

// NewFullFlow returns a FullFlow that is not open yet.
func NewFullFlow() *FullFlow { return &FullFlow{open: make(chan struct{})} }

// Open makes room for every message.
func (f *FullFlow) Open() { f.once.Do(func() { close(f.open) }) }

// SendWait implements what registry.SendWait looks for.
func (f *FullFlow) SendWait(ctx context.Context, port int, msg registry.Msg) error {
	select {
	case <-f.open:
		f.Send(port, msg)
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
