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

// These tests cover the runtime mechanics in runtime.go with mock nodes in
// isolated registries: port routing, fan-out copies, asynchronous sends,
// deferred completion, errors, lifecycle and the NodeRuntime services.

func TestRouting_ByPortIndex(t *testing.T) {
	reg := registry.NewNodeRegistry()
	sinkA, sinkB := &captureSinkNode{}, &captureSinkNode{}
	routerMeta := registry.NodeMetadata{Inputs: []registry.Port{{ID: "input"}}, Outputs: []registry.Port{{ID: "outputA"}, {ID: "outputB"}}}
	register(t, reg, "router", routerMeta, func() registry.Node {
		return funcNode{receive: func(_ context.Context, msg registry.Msg, out registry.Output) error {
			if msg["route"] == "b" {
				out.Send(1, msg)
			} else {
				out.Send(0, msg)
			}
			return nil
		}}
	})
	registerSink(t, reg, "sink-a", sinkA)
	registerSink(t, reg, "sink-b", sinkB)

	e := newTestEngine(reg)
	defer e.Stop()
	flow := newFlow("routing", map[string]string{"router": "router", "a": "sink-a", "b": "sink-b"},
		wire("router", "outputA", "a"), wire("router", "outputB", "b"))
	require.NoError(t, e.Deploy(flow))

	require.NoError(t, e.InjectMessage("routing", "router", registry.Msg{"route": "b"}))
	require.NoError(t, e.InjectMessage("routing", "router", registry.Msg{"route": "a"}))
	sinkB.waitFor(t, 1)
	sinkA.waitFor(t, 1)
	assert.Equal(t, "b", sinkB.last()["route"])
	assert.Equal(t, "a", sinkA.last()["route"])
	assert.Equal(t, 1, sinkB.receivedCount())
}

func TestRouting_FanOutGivesEveryTargetItsOwnCopy(t *testing.T) {
	reg := registry.NewNodeRegistry()
	sinkA, sinkB := &captureSinkNode{}, &captureSinkNode{}
	register(t, reg, "up", oneInOneOut, passthrough)
	registerSink(t, reg, "sink-a", sinkA)
	registerSink(t, reg, "sink-b", sinkB)

	e := newTestEngine(reg)
	defer e.Stop()
	// An empty SourcePort means the first port.
	flow := newFlow("fanout", map[string]string{"up": "up", "a": "sink-a", "b": "sink-b"},
		wire("up", "", "a"), wire("up", "output", "b"))
	require.NoError(t, e.Deploy(flow))

	require.NoError(t, e.InjectMessage("fanout", "up", registry.Msg{"payload": map[string]any{"n": 1.0}}))
	a, b := sinkA.waitFor(t, 1)[0], sinkB.waitFor(t, 1)[0]
	a["payload"].(map[string]any)["n"] = 2.0
	assert.Equal(t, 1.0, b["payload"].(map[string]any)["n"], "targets must not share nested values")
	assert.NotEmpty(t, a["_msgid"])
	assert.Equal(t, a["_msgid"], b["_msgid"], "copies keep the message id")
}

func TestRouting_ManyMessagesAndAsyncSends(t *testing.T) {
	reg := registry.NewNodeRegistry()
	sink := &captureSinkNode{}
	register(t, reg, "burst", oneInOneOut, func() registry.Node {
		return funcNode{receive: func(_ context.Context, msg registry.Msg, out registry.Output) error {
			for i := 0; i < 3; i++ {
				out.Send(0, registry.Msg{"i": float64(i)})
			}
			go func() {
				time.Sleep(5 * time.Millisecond)
				out.Send(0, registry.Msg{"i": "late"}) // after Receive returned
			}()
			return nil
		}}
	})
	registerSink(t, reg, "sink", sink)

	e := newTestEngine(reg)
	defer e.Stop()
	require.NoError(t, e.Deploy(newFlow("burst", map[string]string{"burst": "burst", "sink": "sink"}, wire("burst", "output", "sink"))))
	require.NoError(t, e.InjectMessage("burst", "burst", registry.Msg{}))

	got := sink.waitFor(t, 4)
	values := map[any]bool{}
	for _, m := range got {
		values[m["i"]] = true
	}
	assert.Equal(t, map[any]bool{0.0: true, 1.0: true, 2.0: true, "late": true}, values)
}

func TestRouting_IgnoresBadWiresAndDisabledNodes(t *testing.T) {
	reg := registry.NewNodeRegistry()
	sink, disabledSink := &captureSinkNode{}, &captureSinkNode{}
	register(t, reg, "up", oneInOneOut, passthrough)
	register(t, reg, "source", registry.NodeMetadata{Outputs: []registry.Port{{ID: "output"}}}, func() registry.Node { return &startNode{} })
	registerSink(t, reg, "sink", sink)
	registerSink(t, reg, "disabled", disabledSink)

	e := newTestEngine(reg)
	defer e.Stop()
	flow := newFlow("bad-wires", map[string]string{"up": "up", "sink": "sink", "off": "disabled", "src": "source"},
		wire("up", "no-such-port", "sink"), // unknown port: ignored
		wire("up", "output", "off"),        // disabled target: ignored
		wire("up", "output", "src"),        // target without input: ignored
	)
	flow.Nodes["off"].Disabled = true
	require.NoError(t, e.Deploy(flow))

	require.NoError(t, e.InjectMessage("bad-wires", "up", registry.Msg{}))
	assert.Error(t, e.InjectMessage("bad-wires", "off", registry.Msg{}), "disabled node")
	assert.Error(t, e.InjectMessage("bad-wires", "src", registry.Msg{}), "node without input")
	assert.Error(t, e.InjectMessage("bad-wires", "missing", registry.Msg{}))
	time.Sleep(20 * time.Millisecond)
	assert.Zero(t, sink.receivedCount())
	assert.Zero(t, disabledSink.receivedCount())
}

// startNode is a Starter that sends one message after start and records
// its lifecycle.
type startNode struct {
	started, stopped atomic.Bool
	closed           atomic.Int32
}

func (n *startNode) SetConfig(map[string]any) error { return nil }
func (n *startNode) Start(ctx context.Context, out registry.Output) error {
	n.started.Store(true)
	out.Send(0, registry.Msg{"payload": "emitted"})
	<-ctx.Done()
	n.stopped.Store(true)
	return nil
}
func (n *startNode) Close() error {
	n.closed.Add(1)
	return nil
}

func TestLifecycle_StartSendCloseOnUndeploy(t *testing.T) {
	reg := registry.NewNodeRegistry()
	src, sink := &startNode{}, &captureSinkNode{}
	register(t, reg, "source", registry.NodeMetadata{Outputs: []registry.Port{{ID: "output"}}}, func() registry.Node { return src })
	registerSink(t, reg, "sink", sink)

	e := newTestEngine(reg)
	defer e.Stop()
	require.NoError(t, e.Deploy(newFlow("lifecycle", map[string]string{"src": "source", "sink": "sink"}, wire("src", "output", "sink"))))

	assert.Equal(t, "emitted", sink.waitFor(t, 1)[0]["payload"])
	assert.True(t, src.started.Load())

	require.NoError(t, e.Undeploy("lifecycle"))
	assert.True(t, src.stopped.Load(), "Start returned before Undeploy did")
	assert.Equal(t, int32(1), src.closed.Load(), "Close exactly once")
}

func TestLifecycle_FailedDeployClosesCreatedNodes(t *testing.T) {
	reg := registry.NewNodeRegistry()
	created := &startNode{}
	register(t, reg, "ok", registry.NodeMetadata{}, func() registry.Node { return created })
	register(t, reg, "bad", registry.NodeMetadata{}, func() registry.Node { return badConfigNode{} })

	e := newTestEngine(reg)
	defer e.Stop()
	// Map iteration order is random; run until "ok" was created before "bad".
	for i := 0; i < 50 && created.closed.Load() == 0; i++ {
		err := e.Deploy(newFlow("failing", map[string]string{"ok": "ok", "bad": "bad"}))
		require.ErrorIs(t, err, ErrNodeInit)
	}
	assert.Equal(t, int32(1), created.closed.Load())
	assert.False(t, created.started.Load(), "nothing starts when deploy fails")
	assert.False(t, e.IsDeployed("failing"))
	assert.NotEmpty(t, e.GetDebugLog("failing"), "the failure is reported in the debug log")
}

type badConfigNode struct{}

func (badConfigNode) SetConfig(map[string]any) error { return errors.New("bad config") }

func TestErrors_GoToDebugCountersAndCatchSubscribers(t *testing.T) {
	reg := registry.NewNodeRegistry()
	var got []registry.NodeErrorEvent
	var mu sync.Mutex
	catchReady := make(chan struct{})
	register(t, reg, "fail", oneInOneOut, func() registry.Node {
		return funcNode{receive: func(_ context.Context, msg registry.Msg, _ registry.Output) error {
			msg["mutated"] = true // the node changes msg before failing
			return errors.New("boom")
		}}
	})
	register(t, reg, "catcher", registry.NodeMetadata{}, func() registry.Node {
		return &subscriberNode{subscribe: func(rt *registry.NodeRuntime) {
			rt.OnError(func(evt registry.NodeErrorEvent) {
				mu.Lock()
				got = append(got, evt)
				mu.Unlock()
			})
			close(catchReady)
		}}
	})

	e := newTestEngine(reg)
	defer e.Stop()
	require.NoError(t, e.Deploy(newFlow("errors", map[string]string{"fail": "fail", "catch": "catcher"})))
	<-catchReady
	require.NoError(t, e.InjectMessage("errors", "fail", registry.Msg{"payload": "in"}))

	require.Eventually(t, func() bool { mu.Lock(); defer mu.Unlock(); return len(got) == 1 }, time.Second, time.Millisecond)
	mu.Lock()
	evt := got[0]
	mu.Unlock()
	assert.EqualError(t, evt.Err, "boom")
	assert.Equal(t, "fail", evt.NodeID)
	assert.Equal(t, "in", evt.Msg["payload"])
	assert.NotContains(t, evt.Msg, "mutated", "Catch sees the message as it arrived")

	assert.Equal(t, NodeMetrics{Messages: 1, Errors: 1}, e.GetMetrics("errors")["fail"])
	log := e.GetDebugLog("errors")
	require.NotEmpty(t, log)
	assert.Equal(t, DebugLevelError, log[len(log)-1].Level)
}

// subscriberNode subscribes in Start (like catch/status/complete) and
// signals ready.
type subscriberNode struct {
	subscribe func(rt *registry.NodeRuntime)
}

func (n *subscriberNode) SetConfig(map[string]any) error { return nil }
func (n *subscriberNode) EagerlyReady()                  {}
func (n *subscriberNode) Start(ctx context.Context, _ registry.Output) error {
	rt, _ := registry.RuntimeFromContext(ctx)
	n.subscribe(rt)
	registry.SignalReady(ctx)
	<-ctx.Done()
	return nil
}

func TestCompletion_OnReturnOrDeferred(t *testing.T) {
	reg := registry.NewNodeRegistry()
	release := make(chan struct{})
	completed := make(chan registry.NodeCompleteEvent, 4)
	register(t, reg, "sync", oneInOneOut, passthrough)
	register(t, reg, "async", oneInOneOut, func() registry.Node {
		return funcNode{receive: func(ctx context.Context, msg registry.Msg, out registry.Output) error {
			done := registry.Defer(ctx)
			go func() {
				<-release
				out.Send(0, msg)
				done(nil)
			}()
			return nil
		}}
	})
	register(t, reg, "watcher", registry.NodeMetadata{}, func() registry.Node {
		return &subscriberNode{subscribe: func(rt *registry.NodeRuntime) {
			rt.OnComplete(func(evt registry.NodeCompleteEvent) { completed <- evt })
		}}
	})

	e := newTestEngine(reg)
	defer e.Stop()
	require.NoError(t, e.Deploy(newFlow("complete", map[string]string{"sync": "sync", "async": "async", "w": "watcher"})))

	require.NoError(t, e.InjectMessage("complete", "sync", registry.Msg{"payload": 1.0}))
	evt := <-completed
	assert.Equal(t, "sync", evt.NodeID)
	assert.Equal(t, 1.0, evt.Msg["payload"])

	require.NoError(t, e.InjectMessage("complete", "async", registry.Msg{"payload": 2.0}))
	select {
	case evt := <-completed:
		t.Fatalf("deferred message completed early: %+v", evt)
	case <-time.After(30 * time.Millisecond):
	}
	close(release)
	evt = <-completed
	assert.Equal(t, "async", evt.NodeID)
}

func TestRuntimeServices(t *testing.T) {
	reg := registry.NewNodeRegistry()
	sink := &captureSinkNode{}
	register(t, reg, "probe", oneInOneOut, func() registry.Node {
		return funcNode{receive: func(ctx context.Context, msg registry.Msg, out registry.Output) error {
			rt, ok := registry.RuntimeFromContext(ctx)
			if !ok {
				return errors.New("no runtime")
			}
			count, _ := rt.NodeContext.Get("count")
			n, _ := count.(int)
			rt.NodeContext.Set("count", n+1)
			rt.FlowContext.Set("flow", "f")
			rt.GlobalContext.Set("global", "g")
			host, _ := rt.Env("GORED_ENGINE_TEST_HOST")
			msg["host"] = host
			msg["count"] = n + 1
			rt.Status(registry.Status{Fill: "green", Shape: "ring", Text: "ok"})
			rt.Warn("careful")
			out.Send(0, msg)
			return nil
		}}
	})
	registerSink(t, reg, "sink", sink)

	t.Setenv("GORED_ENGINE_TEST_HOST", "process")
	e := newTestEngine(reg)
	defer e.Stop()
	flow := newFlow("services", map[string]string{"probe": "probe", "sink": "sink"}, wire("probe", "output", "sink"))
	flow.Config.Environment = map[string]string{"GORED_ENGINE_TEST_HOST": "flow"}
	require.NoError(t, e.Deploy(flow))

	require.NoError(t, e.InjectMessage("services", "probe", registry.Msg{}))
	require.NoError(t, e.InjectMessage("services", "probe", registry.Msg{}))
	got := sink.waitFor(t, 2)
	assert.Equal(t, "flow", got[0]["host"], "flow environment wins over the process")
	counts := []any{got[0]["count"], got[1]["count"]}
	assert.ElementsMatch(t, []any{1, 2}, counts, "node context survives between messages")

	v, _ := e.GlobalContext().Get("global")
	assert.Equal(t, "g", v)
	assert.Equal(t, NodeStatus{Fill: "green", Shape: "ring", Text: "ok"}, withoutTime(e.GetNodeStatuses("services")["probe"]))
	var warned bool
	for _, entry := range e.GetDebugLog("services") {
		warned = warned || (entry.Level == DebugLevelWarn && entry.Payload == "careful")
	}
	assert.True(t, warned)
}

func withoutTime(s NodeStatus) NodeStatus {
	s.Timestamp = time.Time{}
	return s
}

func TestDeliver_ToAnotherNodesInput(t *testing.T) {
	reg := registry.NewNodeRegistry()
	sink := &captureSinkNode{}
	var delivered atomic.Bool
	register(t, reg, "link-out", sinkMeta, func() registry.Node {
		return funcNode{receive: func(ctx context.Context, msg registry.Msg, _ registry.Output) error {
			rt, _ := registry.RuntimeFromContext(ctx)
			delivered.Store(!rt.Deliver("missing", registry.Msg{}) && rt.Deliver("in", msg))
			return nil
		}}
	})
	register(t, reg, "link-in", oneInOneOut, passthrough)
	registerSink(t, reg, "sink", sink)

	e := newTestEngine(reg)
	defer e.Stop()
	require.NoError(t, e.Deploy(newFlow("link", map[string]string{"out": "link-out", "in": "link-in", "sink": "sink"}, wire("in", "output", "sink"))))
	require.NoError(t, e.InjectMessage("link", "out", registry.Msg{"payload": "jump"}))
	assert.Equal(t, "jump", sink.waitFor(t, 1)[0]["payload"])
	assert.True(t, delivered.Load())
}

func TestNewContextHook(t *testing.T) {
	var scopes sync.Map
	reg := registry.NewNodeRegistry()
	register(t, reg, "sink", sinkMeta, func() registry.Node { return &captureSinkNode{} })
	e := NewFlowEngine(EngineConfig{NewContext: func(scope ContextScope, id string) registry.ContextStore {
		scopes.Store(string(scope)+":"+id, true)
		return nil // fall back to memory
	}}, reg)
	require.NoError(t, e.Start())
	defer e.Stop()
	require.NoError(t, e.Deploy(newFlow("ctx", map[string]string{"n": "sink"})))

	for _, key := range []string{"global:", "flow:ctx", "node:ctx/n"} {
		_, ok := scopes.Load(key)
		assert.True(t, ok, key)
	}
	assert.NotNil(t, e.GlobalContext())
}
