package engine_test

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/GrimbiXcode/Go-RED/internal/engine"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/base"
	_ "github.com/GrimbiXcode/Go-RED/internal/nodes/catch"
	_ "github.com/GrimbiXcode/Go-RED/internal/nodes/complete"
	_ "github.com/GrimbiXcode/Go-RED/internal/nodes/junction"
	_ "github.com/GrimbiXcode/Go-RED/internal/nodes/queuenode"
	_ "github.com/GrimbiXcode/Go-RED/internal/nodes/status"
	"github.com/GrimbiXcode/Go-RED/internal/queue"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
	"github.com/GrimbiXcode/Go-RED/internal/state"
)

// remote is the other side of the node "send".
type remote struct {
	mu   sync.Mutex
	err  func(payload any) error
	got  []any
	info []any            // msg.queue
	seen []registry.Entry // what each call was told about the entry, also of those that failed
}

func (r *remote) answer(f func(payload any) error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.err = f
}

func (r *remote) payloads() []any {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]any{}, r.got...)
}

// sender is an output node that can have a buffer.
type sender struct{ *remote }

func (s sender) SetConfig(map[string]any) error { return nil }
func (s sender) Receive(ctx context.Context, msg registry.Msg, out registry.Output) error {
	rt, _ := registry.RuntimeFromContext(ctx)
	rt.Status(registry.Status{Text: "sent " + fmt.Sprint(msg["payload"])})
	s.mu.Lock()
	defer s.mu.Unlock()
	entry, _ := registry.EntryOf(ctx)
	s.seen = append(s.seen, entry)
	if s.err != nil {
		if err := s.err(msg["payload"]); err != nil {
			return err
		}
	}
	s.got, s.info = append(s.got, msg["payload"]), append(s.info, msg["queue"])
	out.Send(0, msg)
	return nil
}

// port is a site whose flow has the node "send" and collects what other
// nodes tell.
type port struct {
	*engine.FlowEngine
	*remote
	t     *testing.T
	data  state.DataDir
	told  chan registry.Msg
	close func()
}

func newPort(t *testing.T) *port {
	data, err := state.OpenDataDir(t.TempDir())
	require.NoError(t, err)
	p := &port{t: t, data: data, remote: &remote{}, told: make(chan registry.Msg, 1000)}
	p.start()
	return p
}

func (p *port) start() {
	store, err := queue.Open(p.data)
	require.NoError(p.t, err)
	reg := registry.NewNodeRegistry()
	for _, typ := range []string{"queue", "catch", "complete", "status", "junction"} {
		known, _ := registry.GetGlobalRegistry().Lookup(typ)
		require.NoError(p.t, reg.RegisterFactory(typ, known.Factory, known.Metadata))
	}
	out := []registry.Port{{ID: "output"}}
	require.NoError(p.t, reg.RegisterFactory("send", func() registry.Node { return sender{p.remote} }, registry.NodeMetadata{Type: "send", Outputs: out, Buffer: base.Buffer(nil)}))
	require.NoError(p.t, reg.RegisterFactory("tell", func() registry.Node {
		return &failingNode{receive: func(_ context.Context, msg registry.Msg) error { p.told <- msg; return nil }}
	}, registry.NodeMetadata{Type: "tell"}))
	require.NoError(p.t, reg.RegisterFactory("tracking", func() registry.Node {
		return &failingNode{receive: func(ctx context.Context, msg registry.Msg) error {
			rt, _ := registry.RuntimeFromContext(ctx)
			return rt.ForwardTracked(0, msg, registry.Tracking{Done: func(err error) {
				if err == nil {
					p.told <- registry.Msg{"payload": "handled"}
				}
			}})
		}}
	}, registry.NodeMetadata{Type: "tracking", Outputs: out}))
	require.NoError(p.t, reg.Block("queue"), "a buffer is no queue node")
	p.FlowEngine = engine.NewFlowEngine(engine.EngineConfig{Queues: store}, reg)
	require.NoError(p.t, p.Start())
	var once sync.Once
	p.close = func() {
		once.Do(func() {
			assert.NoError(p.t, p.Stop())
			assert.NoError(p.t, store.Close())
		})
	}
	p.t.Cleanup(p.close)
}

func (p *port) deploy(config map[string]any, watcher string) {
	p.t.Helper()
	require.NoError(p.t, p.Deploy(p.flow(config, watcher)))
}

func (p *port) flow(config map[string]any, watcher string) *engine.Flow {
	f := engine.NewFlow("f", "F")
	full := map[string]any{"buffer": true}
	for k, v := range config {
		full[k] = v
	}
	f.Nodes["send"] = &engine.Node{ID: "send", Type: "send", Name: "Send", Config: full}
	if watcher != "" {
		f.Nodes["w"] = &engine.Node{ID: "w", Type: watcher, Config: map[string]any{}}
		f.Nodes["tell"] = &engine.Node{ID: "tell", Type: "tell", Config: map[string]any{}}
		f.Connections = []engine.NodeConnection{{ID: "c", SourceNode: "w", SourcePort: "output", TargetNode: "tell", TargetPort: "input"}}
	}
	return f
}

func (p *port) put(from, to int) {
	p.t.Helper()
	for i := from; i < to; i++ {
		require.NoError(p.t, p.InjectMessage("f", "send", registry.Msg{"payload": float64(i)}))
	}
}

func (p *port) arrive(n int) {
	p.t.Helper()
	require.Eventually(p.t, func() bool { return len(p.payloads()) >= n }, 10*time.Second, time.Millisecond)
}

func (p *port) tell() registry.Msg {
	p.t.Helper()
	select {
	case msg := <-p.told:
		return msg
	case <-time.After(5 * time.Second):
		p.t.Fatal("nothing was told")
		return nil
	}
}

func away(any) error { return errors.New("no route to host") }

func TestBuffer_BridgesAnOutageAndARestart(t *testing.T) {
	for _, parallel := range []float64{1, 50} {
		t.Run(fmt.Sprint(parallel), func(t *testing.T) {
			p := newPort(t)
			p.answer(away)
			config := map[string]any{"bufferParallel": parallel}
			p.deploy(config, "")
			p.put(0, 200)
			require.Eventually(t, func() bool { return p.GetNodeStatuses("f")["send"].Text == "200 waiting: no route to host" }, 5*time.Second, time.Millisecond,
				"the buffer speaks for the node")
			assert.Len(t, p.GetNodeStatuses("f"), 1)
			p.close()

			p.answer(nil)
			p.start()
			p.deploy(config, "")
			p.arrive(200)
			assert.Equal(t, numbers(200), p.payloads(), "all, in order, once")
			require.Eventually(t, func() bool { return p.GetNodeStatuses("f")["send"].Text == "sent 199" }, 5*time.Second, time.Millisecond)
			m := p.GetMetrics("f")
			assert.Equal(t, engine.NodeMetrics{Messages: 200}, m["send"])
			assert.Len(t, m, 1)
			stats := p.NodeStats()
			require.Len(t, stats, 1)
			assert.Equal(t, "send", stats[0].NodeID)
		})
	}
}

func TestBuffer_NoMessageOvertakesOneThatComesAgain(t *testing.T) {
	p := newPort(t)
	tries := 0
	p.answer(func(payload any) error {
		if payload == 20.0 {
			if tries++; tries == 1 {
				return errors.New("connection lost")
			}
		}
		return nil
	})
	p.deploy(map[string]any{"bufferParallel": 50.0}, "")
	p.put(0, 100)
	p.arrive(100)
	assert.Equal(t, numbers(100), p.payloads())
}

// A node can do the same again when a message comes again: it is told the
// same entry.
func TestBuffer_TellsTheEntry(t *testing.T) {
	p := newPort(t)
	failed := false
	p.answer(func(any) error {
		if !failed {
			failed = true
			return errors.New("not yet")
		}
		return nil
	})
	before := time.Now().Truncate(time.Millisecond)
	p.deploy(nil, "")
	p.put(0, 2)
	p.arrive(2)
	p.close()
	seen := p.seen
	require.Len(t, seen, 3)
	assert.Equal(t, seen[0], seen[1])
	assert.Greater(t, seen[2].ID, seen[1].ID)
	assert.WithinRange(t, seen[0].At, before, time.Now())
}

func TestBuffer_GivesUpWhatIsTheMessagesFault(t *testing.T) {
	p := newPort(t)
	p.answer(func(payload any) error {
		if payload == 1.0 {
			return registry.Permanent(errors.New("no such column"))
		}
		return nil
	})
	p.deploy(nil, "catch")
	p.put(0, 3)
	msg := p.tell()
	assert.Equal(t, 1.0, msg["payload"])
	assert.Equal(t, "send", msg["error"].(map[string]any)["source"].(map[string]any)["id"])
	p.arrive(2)
	assert.Equal(t, []any{0.0, 2.0}, p.payloads())
}

func TestBuffer_FailedMessagesAreKeptOnlyWhenGivenUp(t *testing.T) {
	p := newPort(t)
	p.answer(away)
	f := p.flow(map[string]any{"bufferAttempts": 2.0}, "")
	f.Config.KeepFailed = engine.KeepFailedUnhandled
	require.NoError(t, p.Deploy(f))
	p.put(0, 1)
	require.Eventually(t, func() bool { return p.GetMetrics("f")["send"].Errors == 1 }, 5*time.Second, time.Millisecond)
	assert.Zero(t, p.CountFailed("f"), "it is tried again")
	require.Eventually(t, func() bool { return p.CountFailed("f") == 1 }, 5*time.Second, 5*time.Millisecond)
	list, _, err := p.FailedMessages("f", 0, 10)
	require.NoError(t, err)
	assert.Equal(t, "send", list[0].Node)

	p.answer(nil)
	require.NoError(t, p.ResendFailed("f", list[0].ID))
	p.arrive(1)
}

func TestBuffer_ReportsWhatDoesNotFit(t *testing.T) {
	p := newPort(t)
	p.answer(away)
	p.deploy(map[string]any{"bufferMessages": 1.0}, "catch")
	p.put(0, 1)
	assert.Equal(t, 0.0, p.tell()["payload"], "the attempt")
	p.put(1, 2)
	require.Eventually(t, func() bool {
		msg := p.tell()
		return msg["payload"] == 1.0 && msg["error"].(map[string]any)["message"] == "buffer: full, the message was not taken"
	}, 5*time.Second, time.Millisecond)
}

func TestBuffer_CompletesWhenTheMessageWasSent(t *testing.T) {
	p := newPort(t)
	p.answer(away)
	p.deploy(nil, "complete")
	p.put(0, 1)
	require.Eventually(t, func() bool { return p.GetMetrics("f")["send"].Errors == 1 }, 5*time.Second, time.Millisecond)
	assert.Empty(t, p.told, "it is only stored")
	p.answer(nil)
	assert.Equal(t, 0.0, p.tell()["payload"])
	assert.NotNil(t, p.info[0].(map[string]any)["at"])
}

func TestBuffer_SurvivesADeployOfItsNode(t *testing.T) {
	p := newPort(t)
	p.answer(away)
	p.deploy(nil, "")
	p.put(0, 20)
	require.Eventually(t, func() bool { return p.GetMetrics("f")["send"].Errors > 0 }, 5*time.Second, time.Millisecond)

	// A new node beside it, then a change of the node itself.
	change := func(config map[string]any) {
		next := p.flow(config, "status")
		_, err := p.UpdateFlow("f", func(f *engine.Flow) error { f.Nodes, f.Connections = next.Nodes, next.Connections; return nil })
		require.NoError(t, err)
	}
	change(nil)
	require.NoError(t, p.DeployFlowMode("f", engine.DeployNodes))
	p.put(20, 40)
	change(map[string]any{"bufferMessages": 500.0})
	require.NoError(t, p.DeployFlowMode("f", engine.DeployNodes))
	p.answer(nil)
	p.arrive(40)
	assert.Equal(t, numbers(40), p.payloads())
	assert.Equal(t, "send", p.tell()["status"].(map[string]any)["source"].(map[string]any)["id"])
}

func TestBuffer_InASubflow(t *testing.T) {
	p := newPort(t)
	sf := engine.NewSubflow("s", "S")
	sf.Nodes["send"] = &engine.Node{ID: "send", Type: "send", Config: map[string]any{"buffer": true}}
	sf.Connections = []engine.NodeConnection{{ID: "c", SourceNode: engine.SubflowInputNode, SourcePort: "0", TargetNode: "send", TargetPort: "input"}}
	_, err := p.CreateSubflow(sf)
	require.NoError(t, err)
	f := engine.NewFlow("f", "F")
	f.Nodes["start"] = &engine.Node{ID: "start", Type: "junction", Config: map[string]any{}}
	for _, id := range []string{"a", "b"} {
		f.Nodes[id] = &engine.Node{ID: id, Type: "subflow:s", Config: map[string]any{}}
		f.Connections = append(f.Connections, engine.NodeConnection{ID: id, SourceNode: "start", SourcePort: "output", TargetNode: id, TargetPort: "input"})
	}
	p.answer(away)
	require.NoError(t, p.Deploy(f))
	require.NoError(t, p.InjectMessage("f", "start", registry.Msg{"payload": 1.0}))
	require.Eventually(t, func() bool { return p.GetNodeStatuses("f")["a/send"].Text == "1 waiting: no route to host" }, 5*time.Second, time.Millisecond)
	p.answer(nil)
	p.arrive(2)
	assert.Equal(t, []any{1.0, 1.0}, p.payloads(), "each instance has its own")
}

// A queue further up is through with a message when the buffer has it.
func TestBuffer_ConfirmsWhenItHasStoredTheMessage(t *testing.T) {
	p := newPort(t)
	p.answer(away)
	f := p.flow(nil, "")
	f.Nodes["src"] = &engine.Node{ID: "src", Type: "tracking", Config: map[string]any{}}
	f.Connections = []engine.NodeConnection{{ID: "c", SourceNode: "src", SourcePort: "output", TargetNode: "send", TargetPort: "input"}}
	require.NoError(t, p.Deploy(f))
	require.NoError(t, p.InjectMessage("f", "src", registry.Msg{"payload": 1.0}))
	assert.Equal(t, "handled", p.tell()["payload"])
	assert.Empty(t, p.payloads())
	p.answer(nil)
	p.arrive(1)
}
