package engine_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/GrimbiXcode/Go-RED/internal/engine"
	_ "github.com/GrimbiXcode/Go-RED/internal/nodes/catch"
	_ "github.com/GrimbiXcode/Go-RED/internal/nodes/queuenode"
	"github.com/GrimbiXcode/Go-RED/internal/queue"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
	"github.com/GrimbiXcode/Go-RED/internal/state"
)

type failingNode struct {
	receive func(context.Context, registry.Msg) error
}

func (w *failingNode) Receive(ctx context.Context, msg registry.Msg, _ registry.Output) error {
	return w.receive(ctx, msg)
}
func (w *failingNode) SetConfig(map[string]any) error { return nil }

var workers atomic.Int64

type plant struct {
	*engine.FlowEngine
	t *testing.T
	// broken is what the node "work" fails with.
	broken atomic.Pointer[string]
	got    chan registry.Msg
	flow   func(engine.KeepFailed) *engine.Flow
	dir    string
	close  func()
}

// newPlant runs a flow with the node "work", and in front of it "first" of
// the given type if there is one.
func newPlant(t *testing.T, keep engine.KeepFailed, change func(*engine.Flow)) *plant {
	t.Helper()
	p := &plant{t: t, got: make(chan registry.Msg, 5000), dir: t.TempDir()}
	typ := fmt.Sprintf("worker-%d", workers.Add(1))
	require.NoError(t, registry.GetGlobalRegistry().RegisterFactory(typ, func() registry.Node {
		return &failingNode{receive: func(ctx context.Context, msg registry.Msg) error {
			if why := p.broken.Load(); why != nil {
				if *why == "hang" {
					<-ctx.Done()
					return ctx.Err()
				}
				msg["payload"] = "changed by the node"
				return errors.New(*why)
			}
			p.got <- msg
			return nil
		}}
	}, registry.NodeMetadata{Type: typ}))
	p.flow = func(keep engine.KeepFailed) *engine.Flow {
		flow := engine.NewFlow("f", "F")
		flow.Config.KeepFailed = keep
		flow.Nodes["work"] = &engine.Node{ID: "work", Type: typ, Name: "Work", Config: map[string]any{}}
		if change != nil {
			change(flow)
		}
		return flow
	}
	p.start()
	require.NoError(t, p.Deploy(p.flow(keep)))
	t.Cleanup(func() { p.close() })
	return p
}

func (p *plant) start() {
	data, err := state.OpenDataDir(p.dir)
	require.NoError(p.t, err)
	store, err := queue.Open(data)
	require.NoError(p.t, err)
	p.FlowEngine = engine.NewFlowEngine(engine.EngineConfig{Queues: store, DefaultTimeout: 5 * time.Second}, registry.GetGlobalRegistry())
	require.NoError(p.t, p.Start())
	closed := false
	p.close = func() {
		if !closed {
			closed = true
			assert.NoError(p.t, p.Stop())
			assert.NoError(p.t, store.Close())
		}
	}
}

func (p *plant) breaks(why string) { p.broken.Store(&why) }
func (p *plant) works()            { p.broken.Store(nil) }

func (p *plant) inject(node string, payload any) {
	p.t.Helper()
	require.NoError(p.t, p.InjectMessage("f", node, registry.Msg{"payload": payload, "topic": "t"}))
}

func (p *plant) list() []engine.FailedMessage {
	p.t.Helper()
	list, _, err := p.FailedMessages("f", 0, 200)
	require.NoError(p.t, err)
	return list
}

func (p *plant) waitFor(n int) []engine.FailedMessage {
	p.t.Helper()
	var list []engine.FailedMessage
	require.Eventually(p.t, func() bool { list = p.list(); return len(list) == n }, 5*time.Second, 5*time.Millisecond)
	return list
}

func (p *plant) receive() registry.Msg {
	p.t.Helper()
	select {
	case msg := <-p.got:
		return msg
	case <-time.After(5 * time.Second):
		p.t.Fatal("no message")
		return nil
	}
}

func wire(flow *engine.Flow, from, port, to string) {
	flow.Connections = append(flow.Connections, engine.NodeConnection{ID: from + port + to, SourceNode: from, SourcePort: port, TargetNode: to, TargetPort: "input"})
}

func TestFailed_KeepsTheMessageAsItCameUntilItWorks(t *testing.T) {
	p := newPlant(t, engine.KeepFailedUnhandled, nil)
	var last atomic.Int64
	last.Store(-1)
	p.SubscribeEvents(func(ev engine.Event) {
		if ev, ok := ev.(engine.FailedEvent); ok && ev.FlowID == "f" {
			last.Store(int64(ev.Total))
		}
	})
	p.breaks("no paper")
	require.NoError(t, p.InjectMessage("f", "work", registry.Msg{"payload": []byte("ab"), "topic": "t", "res": func() {}}))
	m := p.waitFor(1)[0]
	assert.Equal(t, []any{"work", "Work", "no paper", "t", "2 bytes", 0, []string{"res"}, false},
		[]any{m.Node, m.Name, m.Error, m.Topic, m.Preview, m.Resent, m.LeftOut, m.UnderWay})
	assert.WithinDuration(t, time.Now(), m.At, 5*time.Second)
	assert.Equal(t, map[string]int{"f": 1}, p.FailedCounts())
	assert.Eventually(t, func() bool { return last.Load() == 1 }, 3*time.Second, 5*time.Millisecond)

	full, err := p.FailedMessage("f", m.ID)
	require.NoError(t, err)
	assert.Equal(t, []byte("ab"), full.Msg["payload"], "not as the node changed it")

	p.breaks("no ink")
	require.NoError(t, p.ResendFailed("f", m.ID))
	require.Eventually(t, func() bool { l := p.list(); return len(l) == 1 && l[0].Error == "no ink" }, 5*time.Second, 5*time.Millisecond)
	m = p.list()[0]
	assert.Equal(t, 1, m.Resent)

	p.works()
	require.NoError(t, p.ResendFailed("f", m.ID))
	assert.Equal(t, []byte("ab"), p.receive()["payload"])
	p.waitFor(0)
	assert.Eventually(t, func() bool { return last.Load() == 0 }, 3*time.Second, 5*time.Millisecond)
	assert.ErrorIs(t, p.ResendFailed("f", m.ID), engine.ErrNoFailedMessage)
}

func TestFailed_WhichMessagesAreKept(t *testing.T) {
	withCatch := func(flow *engine.Flow) {
		flow.Nodes["catch"] = &engine.Node{ID: "catch", Type: "catch", Config: map[string]any{}}
	}
	for _, c := range []struct {
		name   string
		keep   engine.KeepFailed
		change func(*engine.Flow)
		want   int
	}{
		{"off", engine.KeepFailedOff, nil, 0},
		{"nobody caught it", engine.KeepFailedUnhandled, nil, 1},
		{"caught", engine.KeepFailedUnhandled, withCatch, 0},
		{"caught, but all are wanted", engine.KeepFailedAll, withCatch, 1},
		{"the catch node is for another node", engine.KeepFailedUnhandled, func(flow *engine.Flow) {
			flow.Nodes["catch"] = &engine.Node{ID: "catch", Type: "catch", Config: map[string]any{"scope": []any{"other"}}}
		}, 1},
	} {
		t.Run(c.name, func(t *testing.T) {
			p := newPlant(t, c.keep, c.change)
			p.breaks("x")
			p.inject("work", 1.0)
			require.Eventually(t, func() bool { return p.GetMetrics("f")["work"].Errors == 1 }, 5*time.Second, time.Millisecond)
			time.Sleep(50 * time.Millisecond)
			assert.Len(t, p.list(), c.want)
		})
	}
}

func TestFailed_OutlivesStopDeployAndRestart(t *testing.T) {
	p := newPlant(t, engine.KeepFailedUnhandled, nil)
	p.breaks("hang")
	p.inject("work", "under way")
	require.Eventually(t, func() bool { return p.GetMetrics("f")["work"].Messages == 1 }, 5*time.Second, time.Millisecond)
	require.NoError(t, p.Undeploy("f"))
	m := p.waitFor(1)[0]
	assert.ErrorIs(t, p.ResendFailed("f", m.ID), engine.ErrFlowNotDeployed)
	_, _, err := p.ResendAllFailed("f")
	assert.ErrorIs(t, err, engine.ErrFlowNotDeployed)

	require.NoError(t, p.Deploy(p.flow(engine.KeepFailedOff)))
	p.waitFor(1)
	p.inject("work", "when the server stops")
	require.Eventually(t, func() bool { return p.GetMetrics("f")["work"].Messages == 1 }, 5*time.Second, time.Millisecond)
	p.close()
	p.start()
	p.works()
	require.NoError(t, p.Deploy(p.flow(engine.KeepFailedUnhandled)))
	p.waitFor(1) // the second one came while the flow kept none
	sent, left, err := p.ResendAllFailed("f")
	require.NoError(t, err)
	assert.Equal(t, []int{1, 0}, []int{sent, left})
	assert.Equal(t, "under way", p.receive()["payload"])
	p.waitFor(0)
}

func TestFailed_WhatFailsWhenTheServerStopsIsKept(t *testing.T) {
	p := newPlant(t, engine.KeepFailedUnhandled, nil)
	p.breaks("hang")
	p.inject("work", "x")
	require.Eventually(t, func() bool { return p.GetMetrics("f")["work"].Messages == 1 }, 5*time.Second, time.Millisecond)
	p.close()
	p.start()
	require.NoError(t, p.Deploy(p.flow(engine.KeepFailedUnhandled)))
	p.waitFor(1)
}

func TestFailed_ResendAndDelete(t *testing.T) {
	p := newPlant(t, engine.KeepFailedUnhandled, func(flow *engine.Flow) {
		flow.Nodes["gone"] = &engine.Node{ID: "gone", Type: flow.Nodes["work"].Type, Config: map[string]any{}}
	})
	p.breaks("x")
	for i := range 5 {
		p.inject("work", float64(i))
	}
	p.waitFor(5)
	p.inject("gone", "g")
	list := p.waitFor(6)
	assert.Equal(t, "gone", list[0].Node, "newest first")
	older, total, err := p.FailedMessages("f", list[3].ID, 1)
	require.NoError(t, err)
	assert.Equal(t, 6, total)
	require.Len(t, older, 1)
	assert.Equal(t, list[4].ID, older[0].ID)

	flow := p.flow(engine.KeepFailedUnhandled)
	delete(flow.Nodes, "gone")
	require.NoError(t, p.Deploy(flow))
	assert.ErrorIs(t, p.ResendFailed("f", list[0].ID), engine.ErrNodeNotFound)

	// While a message is under way it is not sent twice.
	p.breaks("hang")
	require.NoError(t, p.ResendFailed("f", list[1].ID))
	assert.ErrorIs(t, p.ResendFailed("f", list[1].ID), engine.ErrFailedUnderWay)
	assert.True(t, p.list()[1].UnderWay)
	require.NoError(t, p.Deploy(flow)) // ends it, and it stays
	require.Eventually(t, func() bool { l := p.list(); return len(l) == 6 && !l[0].UnderWay && l[0].Resent == 1 }, 5*time.Second, 5*time.Millisecond)

	require.NoError(t, p.DeleteFailed("f", p.list()[5].ID))
	assert.Len(t, p.list(), 5)
	p.works()
	sent, left, err := p.ResendAllFailed("f")
	require.NoError(t, err)
	assert.Equal(t, []int{4, 1}, []int{sent, left})
	p.waitFor(1)
	require.NoError(t, p.DeleteAllFailed("f"))
	assert.Empty(t, p.list())
	assert.ErrorIs(t, p.DeleteFailed("f", 1), engine.ErrNoFailedMessage)
	_, _, err = p.FailedMessages("nope", 0, 10)
	assert.ErrorIs(t, err, engine.ErrFlowNotFound)
}

// What is deleted while it is being sent again does not come back.
func TestFailed_DeletedWhileUnderWay(t *testing.T) {
	for name, remove := range map[string]func(p *plant, id int64) error{
		"one": func(p *plant, id int64) error { return p.DeleteFailed("f", id) },
		"all": func(p *plant, _ int64) error { return p.DeleteAllFailed("f") },
	} {
		t.Run(name, func(t *testing.T) {
			p := newPlant(t, engine.KeepFailedUnhandled, nil)
			p.breaks("x")
			p.inject("work", "old")
			id := p.waitFor(1)[0].ID
			p.breaks("hang")
			require.NoError(t, p.ResendFailed("f", id))
			require.NoError(t, remove(p, id))
			assert.Empty(t, p.list())
			require.NoError(t, p.Deploy(p.flow(engine.KeepFailedUnhandled))) // it fails now

			p.breaks("x")
			p.inject("work", "new") // stored after the result of the first one
			assert.Contains(t, p.waitFor(1)[0].Preview, "new")
		})
	}
}

func TestFailed_Limits(t *testing.T) {
	defer engine.SetFailedLimits(100, 10000)()
	p := newPlant(t, engine.KeepFailedUnhandled, nil)
	p.breaks("x")
	p.inject("work", strings.Repeat("x", 10001)) // too large
	for i := range 250 {
		p.inject("work", float64(i))
	}
	require.Eventually(t, func() bool { l := p.list(); return len(l) > 0 && l[0].Preview == "249" }, 10*time.Second, 5*time.Millisecond)
	list := p.list()
	assert.LessOrEqual(t, len(list), 100)
	assert.GreaterOrEqual(t, len(list), 90)
	assert.Equal(t, fmt.Sprint(250-len(list)), list[len(list)-1].Preview, "the oldest went")
}

func TestFailed_GoWithTheFlow(t *testing.T) {
	p := newPlant(t, engine.KeepFailedUnhandled, nil)
	p.breaks("x")
	p.inject("work", 1.0)
	p.waitFor(1)
	require.NoError(t, p.DeleteFlow("f"))
	_, _, err := p.FailedMessages("f", 0, 10)
	assert.ErrorIs(t, err, engine.ErrFlowNotFound)
	require.NoError(t, p.Deploy(p.flow(engine.KeepFailedUnhandled))) // an undo
	p.waitFor(1)
}

func TestFailed_NotWhatAQueueSendsAgain(t *testing.T) {
	p := newPlant(t, engine.KeepFailedAll, func(flow *engine.Flow) {
		flow.Nodes["first"] = &engine.Node{ID: "first", Type: "queue", Config: map[string]any{"retryMs": 100.0, "attempts": 3.0}}
		wire(flow, "first", "output", "work")
	})
	p.breaks("x")
	p.inject("first", 1.0)
	require.Eventually(t, func() bool { return p.GetMetrics("f")["work"].Errors >= 2 }, 5*time.Second, time.Millisecond)
	assert.Empty(t, p.list())
	p.waitFor(1) // nobody takes it at the second output
	assert.EqualValues(t, 3, p.GetMetrics("f")["work"].Errors)
}
