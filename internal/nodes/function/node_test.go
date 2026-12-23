package function

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/GrimbiXcode/Go-RED/internal/nodes/nodetest"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// harness is a configured node with a runtime whose sends, debug entries,
// errors and statuses are recorded.
type harness struct {
	node     *Node
	rec      *nodetest.Recorder
	rt       *registry.NodeRuntime
	ctx      context.Context
	flow     *registry.MemoryContext
	global   *registry.MemoryContext
	file     *registry.MemoryStorage
	mu       sync.Mutex
	debug    []registry.DebugOutput
	errs     []error
	statuses []registry.Status
}

func newHarness(t *testing.T, config map[string]any) *harness {
	t.Helper()
	h := &harness{node: New(), rec: &nodetest.Recorder{}, flow: registry.NewMemoryContext(), global: registry.NewMemoryContext(), file: registry.NewMemoryStorage()}
	require.NoError(t, h.node.SetConfig(config))
	events := registry.NewEventBus()
	events.OnStatus(func(e registry.NodeStatusEvent) {
		h.mu.Lock()
		h.statuses = append(h.statuses, e.Status)
		h.mu.Unlock()
	})
	h.rt = nodetest.Runtime(h.rec, registry.RuntimeOptions{
		FlowID: "f", NodeID: "fn1", NodeType: "function", NodeName: "My Function",
		NodeContext: registry.NewMemoryContext(), FlowContext: h.flow, GlobalContext: h.global,
		Context: func(scope registry.ContextScope, store string) registry.ContextStore {
			if store != "file" {
				return nil
			}
			id := map[registry.ContextScope]string{registry.ContextScopeNode: "f/fn1", registry.ContextScopeFlow: "f"}[scope]
			return h.file.Open(scope, id)
		},
		Env: func(name string) (string, bool) {
			if name == "GREETING" {
				return "hello", true
			}
			return "", false
		},
		Events: events,
		Debug: func(d registry.DebugOutput) {
			h.mu.Lock()
			h.debug = append(h.debug, d)
			h.mu.Unlock()
		},
		Error: func(err error, _ registry.Msg) {
			h.mu.Lock()
			h.errs = append(h.errs, err)
			h.mu.Unlock()
		},
	})
	h.ctx = nodetest.Context(h.rt)
	t.Cleanup(func() { _ = h.node.Close() })
	return h
}

func (h *harness) receive(msg registry.Msg) error {
	return h.node.Receive(h.ctx, msg, h.rt)
}

func (h *harness) errors() []error {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]error(nil), h.errs...)
}

func TestReturnsTheMessage(t *testing.T) {
	h := newHarness(t, map[string]any{"code": "msg.payload = msg.payload * 2; msg.topic = 't'; return msg;"})
	require.NoError(t, h.receive(registry.Msg{"payload": float64(21)}))
	got := h.rec.Last()
	assert.Equal(t, float64(42), got["payload"], "integers come back as float64")
	assert.Equal(t, "t", got["topic"])
}

func TestReturningNothingSendsNothing(t *testing.T) {
	for _, code := range []string{"return null;", "return;", "msg.x = 1;"} {
		h := newHarness(t, map[string]any{"code": code})
		require.NoError(t, h.receive(registry.Msg{"payload": 1.0}))
		assert.Zero(t, h.rec.Len(), code)
	}
}

func TestSeveralOutputs(t *testing.T) {
	h := newHarness(t, map[string]any{
		"outputs": float64(3),
		"code": `var a = {payload: 'a'}, b = {payload: 'b'}, c = {payload: 'c'};
return [a, null, [b, null, c], {payload: 'dropped'}];`,
	})
	require.NoError(t, h.receive(registry.Msg{}))
	assert.Equal(t, []registry.Msg{{"payload": "a"}}, h.rec.Port(0))
	assert.Empty(t, h.rec.Port(1))
	assert.Equal(t, []registry.Msg{{"payload": "b"}, {"payload": "c"}}, h.rec.Port(2))
	assert.Equal(t, 3, h.rec.Len(), "entries beyond the outputs are dropped")
}

func TestSameObjectOnTwoOutputsIsCopied(t *testing.T) {
	h := newHarness(t, map[string]any{"outputs": float64(2), "code": "msg.payload = {n: 1}; return [msg, msg];"})
	require.NoError(t, h.receive(registry.Msg{}))
	first, second := h.rec.Port(0)[0], h.rec.Port(1)[0]
	first["payload"].(map[string]any)["n"] = 2.0
	assert.Equal(t, 1.0, second["payload"].(map[string]any)["n"])
}

func TestSendingANonObjectFails(t *testing.T) {
	h := newHarness(t, map[string]any{"code": "return 5;"})
	err := h.receive(registry.Msg{})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "type number")
}

func TestThrowFailsTheMessage(t *testing.T) {
	h := newHarness(t, map[string]any{"code": "\nthrow new Error('kaboom');"})
	err := h.receive(registry.Msg{})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "kaboom")
	assert.Contains(t, err.Error(), ":2:", "line numbers match the editor")
}

func TestGoHandlesSurviveTheRoundTrip(t *testing.T) {
	type handle struct{ id int }
	res := &handle{id: 7}
	h := newHarness(t, map[string]any{"code": "msg.payload = 'ok'; return msg;"})
	require.NoError(t, h.receive(registry.Msg{"res": res, "data": []byte("abc")}))
	got := h.rec.Last()
	assert.Same(t, res, got["res"])
	assert.Equal(t, []byte("abc"), got["data"])
}

func TestNodeSendFromATimer(t *testing.T) {
	h := newHarness(t, map[string]any{"code": `
setTimeout(function () { node.send({payload: 'later'}); }, 5);
node.send({payload: 'now'});
return null;`})
	nodetest.Start(t, h.node, h.rt, h.rt)
	require.NoError(t, h.receive(registry.Msg{}))
	sent := h.rec.WaitFor(t, 2, time.Second)
	assert.Equal(t, "now", sent[0].Msg["payload"])
	assert.Equal(t, "later", sent[1].Msg["payload"])
}

func TestNodeSendWithAnArray(t *testing.T) {
	h := newHarness(t, map[string]any{"outputs": float64(2), "code": "node.send([null, {payload: 1}]);"})
	require.NoError(t, h.receive(registry.Msg{}))
	assert.Len(t, h.rec.Port(1), 1)
}

// deferredCtx returns a context whose Defer records the completion.
func deferredCtx(base context.Context) (context.Context, chan error, *atomic.Bool) {
	done := make(chan error, 1)
	deferred := &atomic.Bool{}
	var once sync.Once
	ctx := registry.WithExecution(base, registry.Execution{Defer: func() func(error) {
		deferred.Store(true)
		return func(err error) { once.Do(func() { done <- err }) }
	}})
	return ctx, done, deferred
}

func TestNodeDoneCompletesLater(t *testing.T) {
	h := newHarness(t, map[string]any{"code": `
setTimeout(function () { node.send(msg); node.done(); }, 5);`})
	nodetest.Start(t, h.node, h.rt, h.rt)
	ctx, done, deferred := deferredCtx(h.ctx)
	require.NoError(t, h.node.Receive(ctx, registry.Msg{"payload": 1.0}, h.rt))
	assert.True(t, deferred.Load(), "a node using node.done defers its completion")
	select {
	case err := <-done:
		assert.NoError(t, err)
	case <-time.After(time.Second):
		t.Fatal("node.done was never reported")
	}
	assert.Equal(t, 1, h.rec.Len())
}

func TestNodeDoneWithAnError(t *testing.T) {
	h := newHarness(t, map[string]any{"code": "node.done('bad input');"})
	ctx, done, _ := deferredCtx(h.ctx)
	require.NoError(t, h.node.Receive(ctx, registry.Msg{}, h.rt))
	assert.EqualError(t, <-done, "bad input")
}

func TestAwaitSendsTheResultWhenThePromiseSettles(t *testing.T) {
	h := newHarness(t, map[string]any{"code": `
await new Promise(function (resolve) { setTimeout(resolve, 5); });
msg.payload = 'awaited';
return msg;`})
	nodetest.Start(t, h.node, h.rt, h.rt)
	ctx, done, deferred := deferredCtx(h.ctx)
	require.NoError(t, h.node.Receive(ctx, registry.Msg{}, h.rt))
	assert.True(t, deferred.Load())
	select {
	case err := <-done:
		assert.NoError(t, err)
	case <-time.After(time.Second):
		t.Fatal("the promise never completed the message")
	}
	assert.Equal(t, "awaited", h.rec.Last()["payload"])
}

func TestRejectedPromiseFailsTheMessage(t *testing.T) {
	h := newHarness(t, map[string]any{"code": "await Promise.resolve(); throw new Error('nope');"})
	ctx, done, _ := deferredCtx(h.ctx)
	require.NoError(t, h.node.Receive(ctx, registry.Msg{}, h.rt))
	err := <-done
	require.Error(t, err)
	assert.Contains(t, err.Error(), "nope")
}

func TestContextFlowAndGlobal(t *testing.T) {
	h := newHarness(t, map[string]any{"code": `
var n = (context.get('count') || 0) + 1;
context.set('count', n);
flow.set('cfg.limit', 10);
global.set(['a', 'b'], [1, 2]);
msg.payload = {count: n, limit: flow.get('cfg.limit'), keys: global.keys(), ab: global.get(['a', 'b']), missing: flow.get('nope') === undefined};
return msg;`})
	require.NoError(t, h.receive(registry.Msg{}))
	require.NoError(t, h.receive(registry.Msg{}))
	p := h.rec.Last()["payload"].(map[string]any)
	assert.Equal(t, 2.0, p["count"])
	assert.Equal(t, 10.0, p["limit"])
	assert.Equal(t, []any{"a", "b"}, p["keys"])
	assert.Equal(t, []any{1.0, 2.0}, p["ab"])
	assert.Equal(t, true, p["missing"])
	cfg, _ := h.flow.Get("cfg")
	assert.Equal(t, map[string]any{"limit": 10.0}, cfg, "other nodes see JSON-like values")
}

func TestContextCallbackAndDelete(t *testing.T) {
	h := newHarness(t, map[string]any{"code": `
flow.set('x', 1);
flow.get('x', 'memory', function (err, v) { msg.payload = v; });
flow.set('x', undefined);
msg.gone = flow.get('x') === undefined;
return msg;`})
	require.NoError(t, h.receive(registry.Msg{}))
	assert.Equal(t, 1.0, h.rec.Last()["payload"])
	assert.Equal(t, true, h.rec.Last()["gone"])
}

func TestContextNamedStores(t *testing.T) {
	h := newHarness(t, map[string]any{"code": `
flow.set('n', 1, 'file');
flow.set('n', 2);
flow.set('#:(file)::m', 3);
global.set(['a', 'b'], [4, 5], 'file');
context.set('c', 6, 'file', function (err) { msg.err = err; });
msg.payload = {
  file: flow.get('n', 'file'), mem: flow.get('n'), prefixed: flow.get('#:(file)::n'), m: flow.get('m', 'file'),
  keys: flow.keys('file'), gkeys: global.keys('file'), both: global.get(['a', 'b'], 'file'),
  unknown: flow.get('n', 'nosuchstore')
};
global.keys('file', function (err, k) { msg.cbkeys = k; });
return msg;`})
	require.NoError(t, h.receive(registry.Msg{}))
	assert.Equal(t, map[string]any{
		"file": 1.0, "mem": 2.0, "prefixed": 1.0, "m": 3.0,
		"keys": []any{"m", "n"}, "gkeys": []any{"a", "b"}, "both": []any{4.0, 5.0},
		"unknown": 2.0,
	}, h.rec.Last()["payload"])
	assert.Equal(t, []any{"a", "b"}, h.rec.Last()["cbkeys"])
	assert.Nil(t, h.rec.Last()["err"])
	v, ok := h.file.Open(registry.ContextScopeNode, "f/fn1").Get("c")
	assert.True(t, ok)
	assert.Equal(t, 6.0, v)
	_, ok = h.flow.Get("m")
	assert.False(t, ok, "a prefixed key does not touch the default store")
}

func TestContextValuesAreCopies(t *testing.T) {
	h := newHarness(t, map[string]any{"code": "var a = flow.get('arr'); a.push(4); msg.payload = flow.get('arr').length; return msg;"})
	h.flow.Set("arr", []any{1.0, 2.0, 3.0})
	require.NoError(t, h.receive(registry.Msg{}))
	assert.Equal(t, 3.0, h.rec.Last()["payload"])
}

func TestEnvNodeAndRED(t *testing.T) {
	h := newHarness(t, map[string]any{"outputs": float64(2), "code": `
msg.payload = [env.get('GREETING'), env.get('NOPE') === undefined, node.id, node.name, node.outputCount];
msg.copy = RED.util.cloneMessage({a: [1]});
return msg;`})
	require.NoError(t, h.receive(registry.Msg{}))
	got := h.rec.Last()
	assert.Equal(t, []any{"hello", true, "fn1", "My Function", 2.0}, got["payload"])
	assert.Equal(t, map[string]any{"a": []any{1.0}}, got["copy"])
}

func TestStatusWarnAndError(t *testing.T) {
	h := newHarness(t, map[string]any{"code": `
node.status({fill: 'green', shape: 'dot', text: 3});
node.warn('careful');
node.error('broken', msg);
node.status({});
return null;`})
	require.NoError(t, h.receive(registry.Msg{"payload": 1.0}))
	assert.Equal(t, []registry.Status{{Fill: "green", Shape: "dot", Text: "3"}, {}}, h.statuses)
	require.Len(t, h.debug, 1)
	assert.Equal(t, registry.DebugOutput{Payload: "careful", Level: "warn"}, h.debug[0])
	require.Len(t, h.errors(), 1)
	assert.EqualError(t, h.errors()[0], "broken")
}

func TestOnStartRunsBeforeTheFirstMessage(t *testing.T) {
	h := newHarness(t, map[string]any{
		"initialize": "await new Promise(function (r) { setTimeout(r, 10); }); flow.set('ready', true);",
		"code":       "msg.payload = flow.get('ready'); return msg;",
	})
	nodetest.Start(t, h.node, h.rt, h.rt)
	require.NoError(t, h.receive(registry.Msg{}))
	assert.Equal(t, true, h.rec.Last()["payload"])
}

func TestOnStartWithoutStart(t *testing.T) {
	h := newHarness(t, map[string]any{"initialize": "flow.set('x', 5);", "code": "msg.payload = flow.get('x'); return msg;"})
	require.NoError(t, h.receive(registry.Msg{}))
	assert.Equal(t, 5.0, h.rec.Last()["payload"])
}

func TestOnStartErrorFailsMessages(t *testing.T) {
	h := newHarness(t, map[string]any{"initialize": "throw new Error('no setup');", "code": "return msg;"})
	err := h.receive(registry.Msg{})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "On Start")
	assert.Len(t, h.errors(), 1, "the failure is also reported once as a node error")
}

func TestOnStopRunsOnClose(t *testing.T) {
	h := newHarness(t, map[string]any{"finalize": "global.set('stopped', true);", "code": "return msg;"})
	require.NoError(t, h.receive(registry.Msg{}))
	require.NoError(t, h.node.Close())
	v, _ := h.global.Get("stopped")
	assert.Equal(t, true, v)
}

func TestOnStopSkippedWhenNeverStarted(t *testing.T) {
	h := newHarness(t, map[string]any{"finalize": "global.set('stopped', true);", "code": "return msg;"})
	require.NoError(t, h.node.Close())
	_, ok := h.global.Get("stopped")
	assert.False(t, ok)
}

func TestTimeoutInterruptsARun(t *testing.T) {
	h := newHarness(t, map[string]any{"timeout": 0.05, "code": "while (true) {}"})
	err := h.receive(registry.Msg{})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "timed out")
}

func TestTheNodeKeepsWorkingAfterATimeout(t *testing.T) {
	h := newHarness(t, map[string]any{"timeout": 0.05, "code": "if (msg.loop) { while (true) {} } return msg;"})
	require.Error(t, h.receive(registry.Msg{"loop": true}))
	require.NoError(t, h.receive(registry.Msg{"payload": "fine"}))
	assert.Equal(t, "fine", h.rec.Last()["payload"])
}

func TestLegacyMode(t *testing.T) {
	cases := map[string]struct {
		code string
		want registry.Msg
	}{
		"returned object is the message":    {"return {payload: input.payload + 1};", registry.Msg{"payload": 2.0}},
		"other values become the payload":   {"return 'x';", registry.Msg{"payload": "x"}},
		"undefined sends the changed input": {"input.topic = 't';", registry.Msg{"payload": 1.0, "topic": "t"}},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			h := newHarness(t, map[string]any{"useMsg": false, "code": tc.code})
			require.NoError(t, h.receive(registry.Msg{"payload": 1.0}))
			assert.Equal(t, tc.want, h.rec.Last())
		})
	}
}

func TestConfigErrors(t *testing.T) {
	cases := map[string]map[string]any{
		"empty code":         {"code": "  "},
		"syntax error":       {"code": "return {"},
		"syntax error start": {"code": "return msg;", "initialize": "if ("},
		"syntax error stop":  {"code": "return msg;", "finalize": "}"},
		"negative outputs":   {"code": "return msg;", "outputs": float64(-1)},
		"fractional outputs": {"code": "return msg;", "outputs": 1.5},
		"too many outputs":   {"code": "return msg;", "outputs": float64(maxOutputs + 1)},
		"negative timeout":   {"code": "return msg;", "timeout": float64(-1)},
	}
	for name, config := range cases {
		t.Run(name, func(t *testing.T) {
			assert.Error(t, New().SetConfig(config))
		})
	}
}

func TestDefaults(t *testing.T) {
	n := New()
	require.NoError(t, n.SetConfig(map[string]any{"code": "return msg;"}))
	assert.Equal(t, 1, n.cfg.Outputs)
	assert.True(t, n.cfg.UseMsg, "Node-RED semantics unless useMsg is false")
	require.NoError(t, n.Close())
}

func TestZeroOutputsSendNothing(t *testing.T) {
	h := newHarness(t, map[string]any{"outputs": float64(0), "code": "node.send(msg); return msg;"})
	require.NoError(t, h.receive(registry.Msg{}))
	assert.Zero(t, h.rec.Len())
}

func TestPathSegments(t *testing.T) {
	assert.Equal(t, []string{"a"}, pathSegments("a"))
	assert.Equal(t, []string{"a", "b", "2", "c"}, pathSegments("a.b[2].c"))
	assert.Equal(t, []string{"a", "x y"}, pathSegments(`a["x y"]`))
}

func TestErrorTextOfPlainErrors(t *testing.T) {
	assert.Equal(t, "boom", errorText(errors.New("boom")))
}
