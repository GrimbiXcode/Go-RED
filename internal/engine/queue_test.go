package engine_test

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/GrimbiXcode/Go-RED/internal/engine"
	_ "github.com/GrimbiXcode/Go-RED/internal/nodes/change"
	_ "github.com/GrimbiXcode/Go-RED/internal/nodes/junction"
	_ "github.com/GrimbiXcode/Go-RED/internal/nodes/queuenode"
	"github.com/GrimbiXcode/Go-RED/internal/queue"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
	"github.com/GrimbiXcode/Go-RED/internal/state"
)

// worker stands for the node that needs a network.
type worker struct {
	mu   *sync.Mutex
	got  *[]any
	down *atomic.Bool
}

func (w worker) SetConfig(map[string]any) error { return nil }
func (w worker) Receive(_ context.Context, msg registry.Msg, _ registry.Output) error {
	if w.down.Load() {
		return errors.New("no route to host")
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	*w.got = append(*w.got, msg["payload"])
	return nil
}

type site struct {
	t    *testing.T
	data state.DataDir
	worker
	e    *engine.FlowEngine
	stop func()
}

func (s *site) start() {
	s.t.Helper()
	store, err := queue.Open(s.data)
	require.NoError(s.t, err)
	reg := registry.NewNodeRegistry()
	for _, typ := range []string{"queue", "change", "junction"} {
		known, _ := registry.GetGlobalRegistry().Lookup(typ)
		require.NoError(s.t, reg.RegisterFactory(typ, known.Factory, known.Metadata))
	}
	require.NoError(s.t, reg.RegisterFactory("work", func() registry.Node { return s.worker }, registry.NodeMetadata{Type: "work"}))
	s.e = engine.NewFlowEngine(engine.EngineConfig{MessageBufferSize: 10, Queues: store}, reg)
	require.NoError(s.t, s.e.Start())
	var once sync.Once
	s.stop = func() {
		once.Do(func() {
			assert.NoError(s.t, s.e.Stop())
			assert.NoError(s.t, store.Close())
		})
	}
	s.t.Cleanup(s.stop)
}

func (s *site) payloads() []any {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]any{}, *s.got...)
}

func newSite(t *testing.T) *site {
	data, err := state.OpenDataDir(t.TempDir())
	require.NoError(t, err)
	s := &site{t: t, data: data, worker: worker{&sync.Mutex{}, &[]any{}, &atomic.Bool{}}}
	s.start()
	return s
}

func queueFlow(config map[string]any, types ...string) *engine.Flow {
	f := engine.NewFlow("f", "f")
	config["retryMs"] = 100.0
	f.Nodes["q"] = &engine.Node{ID: "q", Type: "queue", Config: config}
	prev := "q"
	for _, typ := range types {
		f.Nodes[typ] = &engine.Node{ID: typ, Type: typ, Config: map[string]any{}}
		f.Connections = append(f.Connections, engine.NodeConnection{ID: prev + typ, SourceNode: prev, SourcePort: "output", TargetNode: typ, TargetPort: "input"})
		prev = typ
	}
	return f
}

func numbers(n int) []any {
	out := make([]any, n)
	for i := range out {
		out[i] = float64(i)
	}
	return out
}

func TestQueue_BridgesAnOutageAndARestart(t *testing.T) {
	for name, c := range map[string]struct {
		config map[string]any
		types  []string
	}{
		"next node":   {map[string]any{}, []string{"work"}},
		"chosen node": {map[string]any{"confirm": "nodes", "nodes": []any{"work"}}, []string{"junction", "change", "work"}},
	} {
		t.Run(name, func(t *testing.T) {
			s := newSite(t)
			s.down.Store(true)
			require.NoError(t, s.e.Deploy(queueFlow(c.config, c.types...)))
			for i := range 200 {
				require.Eventually(t, func() bool { return s.e.InjectMessage("f", "q", registry.Msg{"payload": float64(i)}) == nil }, time.Second, time.Millisecond)
			}
			require.Eventually(t, func() bool { return s.e.GetMetrics("f")["work"].Errors > 0 && s.e.QueuedMessages()["f"] == 0 }, 3*time.Second, time.Millisecond)
			assert.Empty(t, s.payloads())
			s.stop()

			s.down.Store(false)
			s.start()
			require.NoError(t, s.e.Deploy(queueFlow(c.config, c.types...)))
			require.Eventually(t, func() bool { return len(s.payloads()) >= 200 }, 5*time.Second, time.Millisecond)
			assert.Equal(t, numbers(200), s.payloads(), "all, in order, once")
		})
	}
}

// Deploys restart the queue node and the node behind it while messages pass.
func TestQueue_DeploysWhileMessagesPass(t *testing.T) {
	s := newSite(t)
	require.NoError(t, s.e.Deploy(queueFlow(map[string]any{}, "work")))
	done := make(chan struct{})
	go func() {
		defer close(done)
		for i := range 400 {
			for s.e.InjectMessage("f", "q", registry.Msg{"payload": float64(i)}) != nil {
				time.Sleep(time.Millisecond)
			}
			time.Sleep(500 * time.Microsecond)
		}
	}()
	for i := range 6 {
		time.Sleep(20 * time.Millisecond)
		id := []string{"q", "work"}[i%2]
		_, err := s.e.UpdateFlow("f", func(f *engine.Flow) error { f.Nodes[id].Config["change"] = float64(i); return nil })
		require.NoError(t, err)
		require.NoError(t, s.e.DeployFlowMode("f", engine.DeployNodes))
	}
	<-done
	require.Eventually(t, func() bool { return len(s.payloads()) >= 400 }, 5*time.Second, time.Millisecond)
	assert.Equal(t, numbers(400), s.payloads())
}

func TestQueue_ComesBackWithItsNode(t *testing.T) {
	s := newSite(t)
	s.down.Store(true)
	require.NoError(t, s.e.Deploy(queueFlow(map[string]any{}, "work")))
	require.NoError(t, s.e.InjectMessage("f", "q", registry.Msg{"payload": 0.0}))
	require.Eventually(t, func() bool { return s.e.GetMetrics("f")["work"].Errors > 0 }, 3*time.Second, time.Millisecond)

	without := queueFlow(map[string]any{}, "work")
	delete(without.Nodes, "q")
	without.Connections = nil
	require.NoError(t, s.e.Deploy(without))
	s.down.Store(false)
	require.NoError(t, s.e.Deploy(queueFlow(map[string]any{}, "work")))
	require.Eventually(t, func() bool { return len(s.payloads()) == 1 }, 3*time.Second, time.Millisecond)
}
