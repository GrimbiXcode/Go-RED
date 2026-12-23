package engine

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/GrimbiXcode/Go-RED/internal/registry"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// lifeNode counts Start and Close calls per instance and tags messages
// with its instance number and config "tag".
type lifeNode struct {
	n       int64
	tag     string
	started *atomic.Int64
	closed  *atomic.Int64
	seen    atomic.Int64
}

func (l *lifeNode) SetConfig(c map[string]any) error {
	l.tag, _ = c["tag"].(string)
	if l.tag == "fail" {
		return errors.New("bad tag")
	}
	return nil
}

func (l *lifeNode) Start(ctx context.Context, _ registry.Output) error {
	l.started.Add(1)
	<-ctx.Done()
	return nil
}

func (l *lifeNode) Close() error { l.closed.Add(1); return nil }

func (l *lifeNode) Receive(_ context.Context, msg registry.Msg, out registry.Output) error {
	msg["by"] = l.tag
	msg["instance"] = l.n
	msg["seen"] = l.seen.Add(1)
	out.Send(0, msg)
	return nil
}

type lifeCounters struct {
	instances, started, closed atomic.Int64
}

func partialEngine(t *testing.T) (*FlowEngine, *captureSinkNode, *lifeCounters) {
	t.Helper()
	reg := registry.NewNodeRegistry()
	counters := &lifeCounters{}
	register(t, reg, "life", oneInOneOut, func() registry.Node {
		return &lifeNode{n: counters.instances.Add(1), started: &counters.started, closed: &counters.closed}
	})
	registerReal(t, reg, "catch")
	sink := &captureSinkNode{}
	registerSink(t, reg, "sink", sink)
	register(t, reg, "fail", oneInOneOut, failNode)
	e := newTestEngine(reg)
	t.Cleanup(func() { e.Stop() })
	return e, sink, counters
}

func lifeFlow(tagA, tagB string) *Flow {
	f := newFlow("p", map[string]string{"a": "life", "b": "life", "end": "sink"},
		wire("a", "output", "b"), wire("b", "output", "end"))
	f.Nodes["a"].Config = map[string]any{"tag": tagA}
	f.Nodes["b"].Config = map[string]any{"tag": tagB}
	return f
}

func update(t *testing.T, e *FlowEngine, mutate func(*Flow)) {
	t.Helper()
	_, err := e.UpdateFlow("p", func(f *Flow) error { mutate(f); return nil })
	require.NoError(t, err)
}

func TestDeployNodes_RestartsOnlyChangedNodes(t *testing.T) {
	e, sink, c := partialEngine(t)
	require.NoError(t, e.Deploy(lifeFlow("a1", "b1")))
	require.NoError(t, e.InjectMessage("p", "a", registry.Msg{}))
	sink.waitFor(t, 1)
	a := runtimeOf(e, "p").nodes()["a"]

	update(t, e, func(f *Flow) { f.Nodes["b"].Config["tag"] = "b2"; f.Nodes["a"].X = 300 })
	require.NoError(t, e.DeployFlowMode("p", DeployNodes))
	fr := runtimeOf(e, "p")
	assert.Same(t, a, fr.nodes()["a"], "a only moved: it keeps running")
	assert.Equal(t, int64(3), c.instances.Load(), "one new instance for b")
	assert.Equal(t, int64(1), c.closed.Load(), "the old b is closed")
	assert.Eventually(t, func() bool { return c.started.Load() == 3 }, testWait, pollTick)

	require.NoError(t, e.InjectMessage("p", "a", registry.Msg{}))
	got := sink.waitFor(t, 2)[1]
	assert.Equal(t, "b2", got["by"])
	assert.Equal(t, int64(1), got["seen"], "b starts fresh")
	assert.Equal(t, FlowStatusActive, flowStatus(t, e, "p"))
	def, _ := e.GetFlow("p")
	assert.False(t, def.UpdatedAt.After(def.DeployedAt), "the flow counts as deployed")
}

func TestDeployNodes_RewiresWithoutRestart(t *testing.T) {
	e, sink, c := partialEngine(t)
	require.NoError(t, e.Deploy(lifeFlow("a1", "b1")))
	update(t, e, func(f *Flow) {
		f.Connections = []NodeConnection{wire("a", "output", "end")} // skip b
	})
	require.NoError(t, e.DeployFlowMode("p", DeployNodes))
	assert.Equal(t, int64(2), c.instances.Load(), "no node changed")
	require.NoError(t, e.InjectMessage("p", "a", registry.Msg{}))
	assert.Equal(t, "a1", sink.waitFor(t, 1)[0]["by"])
}

func TestDeployNodes_RemovedNodeAndDependents(t *testing.T) {
	e, _, c := partialEngine(t)
	f := lifeFlow("a1", "b1")
	f.Nodes["ref"] = &Node{ID: "ref", Type: "life", Config: map[string]any{"tag": "r", "broker": "a"}}
	require.NoError(t, e.Deploy(f))
	ref := runtimeOf(e, "p").nodes()["ref"]

	update(t, e, func(f *Flow) { f.Nodes["a"].Config["tag"] = "a2"; delete(f.Nodes, "b"); f.Connections = nil })
	require.NoError(t, e.DeployFlowMode("p", DeployNodes))
	nodes := runtimeOf(e, "p").nodes()
	assert.NotContains(t, nodes, "b")
	assert.NotSame(t, ref, nodes["ref"], "a node that refers to a changed node restarts too")
	assert.Equal(t, int64(3), c.closed.Load(), "a, b and ref closed")
}

func TestDeployNodes_ReplacedCatchStopsListening(t *testing.T) {
	e, sink, _ := partialEngine(t)
	f := newFlow("p", map[string]string{"x": "fail", "c": "catch", "end": "sink"}, wire("c", "output", "end"))
	f.Nodes["c"].Config = map[string]any{"scope": []any{}}
	require.NoError(t, e.Deploy(f))
	update(t, e, func(f *Flow) { f.Nodes["c"].Config["scope"] = []any{"x"} })
	require.NoError(t, e.DeployFlowMode("p", DeployNodes))

	require.NoError(t, e.InjectMessage("p", "x", registry.Msg{}))
	sink.waitFor(t, 1)
	assert.Never(t, func() bool { return sink.receivedCount() > 1 }, neverWait, pollTick, "only the new catch reports")
}

func TestDeployNodes_FailureKeepsTheFlowRunning(t *testing.T) {
	e, sink, _ := partialEngine(t)
	require.NoError(t, e.Deploy(lifeFlow("a1", "b1")))
	before := runtimeOf(e, "p").nodes()
	update(t, e, func(f *Flow) { f.Nodes["b"].Config["tag"] = "fail" })
	require.ErrorIs(t, e.DeployFlowMode("p", DeployNodes), ErrNodeInit)
	assert.Equal(t, before, runtimeOf(e, "p").nodes())
	require.NoError(t, e.InjectMessage("p", "a", registry.Msg{}))
	assert.Equal(t, "b1", sink.waitFor(t, 1)[0]["by"])
}

func TestDeployNodes_FallsBackToFullDeploy(t *testing.T) {
	e, _, c := partialEngine(t)
	require.NoError(t, e.Deploy(lifeFlow("a1", "b1")))
	update(t, e, func(f *Flow) { f.Config.Environment = map[string]string{"X": "1"} })
	require.NoError(t, e.DeployFlowMode("p", DeployNodes))
	assert.Equal(t, int64(4), c.instances.Load(), "an environment change restarts every node")

	require.NoError(t, e.Undeploy("p"))
	require.NoError(t, e.DeployFlowMode("p", DeployNodes), "a stopped flow starts in full")
	assert.Equal(t, int64(6), c.instances.Load())
}

func TestDeployNodes_ConcurrentTrafficDuringRedeploy(t *testing.T) {
	e, sink, _ := partialEngine(t)
	require.NoError(t, e.Deploy(lifeFlow("a1", "b1")))
	var wg sync.WaitGroup
	stop := make(chan struct{})
	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			select {
			case <-stop:
				return
			default:
				_ = e.InjectMessage("p", "a", registry.Msg{})
			}
		}
	}()
	for i := 0; i < 20; i++ {
		tag := "b" + string(rune('a'+i))
		update(t, e, func(f *Flow) { f.Nodes["b"].Config["tag"] = tag })
		require.NoError(t, e.DeployFlowMode("p", DeployNodes))
	}
	close(stop)
	wg.Wait()
	// The flood may have left the queue full; retry until it drains.
	require.Eventually(t, func() bool {
		return e.InjectMessage("p", "a", registry.Msg{"last": true}) == nil
	}, testWait, pollTick)
	var last registry.Msg
	require.Eventually(t, func() bool {
		for _, m := range sink.all() {
			if m["last"] == true {
				last = m
				return true
			}
		}
		return false
	}, testWait, pollTick)
	assert.Equal(t, "bt", last["by"], "after the last deploy only the newest b runs")
}

func TestParseDeployMode(t *testing.T) {
	m, err := ParseDeployMode("")
	require.NoError(t, err)
	assert.Equal(t, DeployFull, m)
	m, err = ParseDeployMode("nodes")
	require.NoError(t, err)
	assert.Equal(t, DeployNodes, m)
	_, err = ParseDeployMode("flows")
	assert.ErrorIs(t, err, ErrInvalidFlow)
}

const (
	testWait  = 2 * time.Second
	neverWait = 50 * time.Millisecond
	pollTick  = time.Millisecond
)

func TestDeployFlows_SelectsFlowsMeantToRun(t *testing.T) {
	e, _, _ := partialEngine(t)
	for _, id := range []string{"run", "changed", "draft", "stopped"} {
		f := newFlow(id, map[string]string{"n": "life"})
		f.Order = len(id)
		require.NoError(t, e.AddFlow(f))
	}
	require.NoError(t, e.DeployFlow("run"))
	require.NoError(t, e.DeployFlow("changed"))
	require.NoError(t, e.DeployFlow("stopped"))
	require.NoError(t, e.Undeploy("stopped"))
	_, err := e.UpdateFlow("changed", func(f *Flow) error { f.Nodes["n"].Name = "x"; return nil })
	require.NoError(t, err)

	ids := func(results []DeployResult) []string {
		var out []string
		for _, r := range results {
			require.NoError(t, r.Err)
			out = append(out, r.FlowID)
		}
		return out
	}
	assert.ElementsMatch(t, []string{"changed"}, ids(e.DeployFlows(true, DeployNodes)))
	assert.Empty(t, e.DeployFlows(true, DeployFull), "nothing changed any more")
	assert.ElementsMatch(t, []string{"run", "changed"}, ids(e.DeployFlows(false, DeployFull)))
	assert.False(t, e.IsDeployed("draft"))
	assert.False(t, e.IsDeployed("stopped"))
}

func TestDeployNodes_KeepsTheMessagesWaitingForAReplacedNode(t *testing.T) {
	for _, processing := range []Processing{ProcessingAuto, ProcessingOrdered, ProcessingTopic, ProcessingParallel} {
		t.Run(string(processing), func(t *testing.T) {
			reg := registry.NewNodeRegistry()
			s := &seen{}
			register(t, reg, "slow", oneInOneOut, func() registry.Node {
				return funcNode{receive: func(_ context.Context, msg registry.Msg, _ registry.Output) error {
					time.Sleep(100 * time.Microsecond)
					s.add(msg)
					return nil
				}}
			})
			e := newTestEngine(reg)
			t.Cleanup(func() { e.Stop() })
			f := newFlow("p", map[string]string{"a": "slow"})
			f.Nodes["a"].Processing = processing
			require.NoError(t, e.Deploy(f))

			const total = 600
			var refused atomic.Uint64
			done := make(chan struct{})
			go func() {
				defer close(done)
				for i := range total {
					for e.InjectMessage("p", "a", registry.Msg{"n": i, "topic": "t"}) != nil {
						refused.Add(1) // full
						time.Sleep(time.Millisecond)
					}
				}
			}()
			for i := range 10 {
				update(t, e, func(f *Flow) { f.Nodes["a"].Config = map[string]any{"v": i} })
				require.NoError(t, e.DeployFlowMode("p", DeployNodes))
			}
			<-done
			got := waitFor(t, s, total)
			if processing == ProcessingParallel {
				assert.ElementsMatch(t, upTo(total), got)
			} else {
				assert.Equal(t, upTo(total), got)
			}
			assert.Equal(t, refused.Load(), e.MessagesDropped(), "nothing but what was refused at the door")
			assert.Zero(t, runtimeOf(e, "p").sched.length())
		})
	}
}

// The message a node is just handling when a deploy replaces it goes on to
// the next node.
func TestDeployNodes_AReplacedNodePassesOnWhatItHasInHand(t *testing.T) {
	reg := registry.NewNodeRegistry()
	entered, leave := make(chan struct{}), make(chan struct{})
	register(t, reg, "slow", oneInOneOut, func() registry.Node {
		return funcNode{receive: func(_ context.Context, msg registry.Msg, out registry.Output) error {
			entered <- struct{}{}
			<-leave
			out.Send(0, msg)
			return nil
		}}
	})
	sink := &captureSinkNode{}
	registerSink(t, reg, "sink", sink)
	e := newTestEngine(reg)
	t.Cleanup(func() { _ = e.Stop() })
	f := newFlow("p", map[string]string{"a": "slow", "end": "sink"}, wire("a", "output", "end"))
	require.NoError(t, e.Deploy(f))
	require.NoError(t, e.InjectMessage("p", "a", registry.Msg{"n": 1}))
	<-entered
	old := runtimeOf(e, "p").nodes()["a"]
	update(t, e, func(f *Flow) { f.Nodes["a"].Name = "new" })
	done := make(chan error, 1)
	go func() { done <- e.DeployFlowMode("p", DeployNodes) }()
	<-old.ctx.Done()
	close(leave)
	require.NoError(t, <-done)
	assert.Equal(t, 1, sink.waitFor(t, 1)[0]["n"])
	assert.Zero(t, e.MessagesDropped())
}
