package function

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/GrimbiXcode/Go-RED/internal/registry"
	"github.com/dop251/goja"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// largeMsg has properties on several levels that are converted on demand.
func largeMsg() registry.Msg {
	rows := func() []any {
		out := make([]any, 40)
		for i := range out {
			out[i] = map[string]any{"id": i, "tags": []any{"a", nil, true}}
		}
		return out
	}
	return registry.Msg{
		"topic":   "t",
		"payload": map[string]any{"rows": rows(), "n": 1.5, "2": "two", "1": "one"},
		"list":    rows(),
		"raw":     make([]byte, lazyBytes),
	}
}

// scripts use the message in every way that could tell a postponed property
// from an ordinary one.
var scripts = []string{
	"return msg;",
	"msg.topic = 'x'; return msg;",
	"return {payload: msg.payload.rows.length};",
	"msg.payload.rows[0].id = 'changed'; return msg;",
	"msg.list.push(1); msg.list[1].id++; return msg;",
	"msg.payload = 5; return msg;",
	"delete msg.payload; return msg;",
	"delete msg.payload; msg.payload = 7; return msg;",
	"msg.list = undefined; return msg;",
	"msg.copy = msg.payload; msg.copy.n = 2; return msg;",
	"return {payload: JSON.stringify(msg.payload)};",
	"return {payload: Object.keys(msg).concat(Object.keys(msg.payload))};",
	"return {payload: Object.values(msg)[0].length};",
	"return {payload: Object.entries(msg.payload).length, has: 'rows' in msg.payload, own: msg.hasOwnProperty('list')};",
	"const c = {...msg}; c.payload.n = 9; return [c, null].concat([msg])[0];",
	"return Object.assign({}, msg, {topic: 'y'});",
	"const {payload, ...rest} = msg; rest.payload = payload.rows.slice(0, 2); return rest;",
	"const keys = []; for (const k in msg) { keys.push(k); msg[k]; } return {payload: keys};",
	"const c = Object.create(msg); c.payload = 1; return {payload: c.payload, orig: msg.payload.n, own: Object.keys(c)};",
	"const c = Object.create(msg); return {payload: c.payload.n, own: Object.keys(c)};",
	"Object.seal(msg); msg.payload = 3; return msg;",
	"Object.seal(msg); msg.payload.n = 3; return msg;",
	"Object.freeze(msg); msg.payload.n = 4; return msg;",
	"Object.freeze(msg.payload); msg.payload.n = 4; return msg;",
	"Object.defineProperty(msg, 'payload', {value: 1, enumerable: true}); return msg;",
	"Object.defineProperty(msg, 'size', {enumerable: true, get() { return this.payload.rows.length; }}); return msg;",
	"return {payload: msg.payload === msg.payload, same: msg.list[0] === msg.list[0]};",
	"return {payload: Array.isArray(msg.list), t: typeof msg.payload, s: String(msg.payload)};",
	"return {payload: msg.list.filter(r => r.id % 2).map(r => r.id)};",
	"msg.list.sort((a, b) => b.id - a.id); return msg;",
	"msg.list.length = 2; return msg;",
	"delete msg.list[1]; msg.list[45] = 1; return msg;",
	"const b = new Uint8Array(msg.raw); b[0] = 7; msg.view = b; return msg;",
	"return {payload: msg.raw.byteLength};",
	"const m = RED.util.cloneMessage(msg); m.payload.n = 0; m.list.pop(); return {a: m, b: msg};",
	"return {payload: {f() {}, u: undefined, z: -0, i: 3, a: [undefined, () => 1], d: new Date(0), s: new Set([1, {a: 2}]), m: new Map([['k', 'v']])}};",
	"flow.set('x', msg.payload); msg.payload.n = 0; return {payload: flow.get('x.n'), rows: flow.get('x').rows.length};",
}

func TestPostponedPropertiesBehaveLikeOrdinaryOnes(t *testing.T) {
	for _, code := range scripts {
		t.Run(code, func(t *testing.T) {
			run := func(convert func(*converter, any) goja.Value) any {
				h := newHarness(t, map[string]any{"code": code})
				h.node.start(h.ctx, h.rt)
				v, err := h.node.onMessage(goja.Undefined(), convert(h.node.conv, largeMsg()), h.node.nodeObject)
				require.NoError(t, err)
				result, err := h.node.conv.fromJS(v)
				require.NoError(t, err)
				return result
			}
			assert.Equal(t, run((*converter).toJSNow), run((*converter).toJS))
		})
	}
}

func TestSmallPropertiesAreConvertedRightAway(t *testing.T) {
	assert.False(t, large(map[string]any{"a": []any{1.0, 2.0}}))
	assert.False(t, large("a string is not copied"))
	assert.False(t, large(make([]byte, lazyBytes-1)))
	assert.True(t, large(make([]byte, lazyBytes)))
	assert.True(t, large(make([]any, lazyValues)))
	nested := []any{}
	for i := 0; i < 8; i++ {
		nested = append(nested, map[string]any{"a": 1.0, "b": []any{1.0, 2.0}})
	}
	assert.True(t, large(nested), "nested values count")
}

// The incoming message may still be read by the code after the outgoing one
// has gone to a node that changes it.
func TestSentMessagesShareNothingWithTheCode(t *testing.T) {
	h := newHarness(t, map[string]any{"code": "node.send(msg); node.send(msg); setTimeout(() => node.send(msg), 1);"})
	in := largeMsg()
	require.NoError(t, h.receive(in))
	sent := h.rec.WaitFor(t, 3, time.Second)
	for _, m := range sent {
		assert.Equal(t, sent[0].Msg, m.Msg)
	}
	for i, m := range sent {
		m.Msg["raw"].([]byte)[0] = byte(i + 1)
		m.Msg["payload"].(map[string]any)["rows"].([]any)[0] = i
	}
	for i, m := range sent {
		assert.Equal(t, byte(i+1), m.Msg["raw"].([]byte)[0])
		assert.Equal(t, i, m.Msg["payload"].(map[string]any)["rows"].([]any)[0])
	}
	assert.Equal(t, largeMsg(), in, "the incoming message is only read")
}

func TestBuffersAreCopiedOut(t *testing.T) {
	h := newHarness(t, map[string]any{"code": "const b = new Uint8Array(msg.payload); node.send({payload: b}); node.send(msg); b[0] = 9;"})
	require.NoError(t, h.receive(registry.Msg{"payload": []byte{1, 2}}))
	for _, s := range h.rec.All() {
		assert.Equal(t, []byte{1, 2}, s.Msg["payload"])
	}
}

func TestWrappedPrimitivesBecomePlain(t *testing.T) {
	h := newHarness(t, map[string]any{"code": "return {payload: new String('s'), n: new Number(3), b: new Boolean(true)};"})
	require.NoError(t, h.receive(registry.Msg{}))
	assert.Equal(t, registry.Msg{"payload": "s", "n": 3.0, "b": true}, h.rec.Last())
}

func TestCircularMessagesFail(t *testing.T) {
	for _, code := range []string{
		"msg.self = msg; return msg;",
		"msg.a = [{b: msg}]; node.send(msg);",
		"const s = new Set(); s.add(s); msg.payload = s; return msg;",
		"const m = new Map(); m.set('k', m); msg.payload = m; return msg;",
		"flow.set('x', (msg.self = msg));",
	} {
		h := newHarness(t, map[string]any{"code": code})
		assert.ErrorContains(t, h.receive(registry.Msg{"payload": 1.0}), "circular", code)
		assert.Empty(t, h.rec.All(), code)
	}

	h := newHarness(t, map[string]any{"code": "msg.a = msg.payload; msg.b = msg.payload; return msg;"})
	require.NoError(t, h.receive(registry.Msg{"payload": map[string]any{"x": 1.0}}), "the same object twice is fine")
}

func TestAThrowingGetterFailsTheMessage(t *testing.T) {
	const getter = "Object.defineProperty(msg, 'x', {enumerable: true, get() { throw new Error('no x'); }}); "
	h := newHarness(t, map[string]any{"code": getter + "return msg;"})
	assert.ErrorContains(t, h.receive(registry.Msg{}), "no x")

	h = newHarness(t, map[string]any{"code": getter + "try { node.send(msg); } catch (e) { return {payload: e.message}; }"})
	require.NoError(t, h.receive(registry.Msg{}))
	assert.Equal(t, "no x", h.rec.All()[0].Msg["payload"])
}

// A getter that sends while its own object is being sent.
func TestSendingInsideAGetter(t *testing.T) {
	h := newHarness(t, map[string]any{"code": "Object.defineProperty(msg, 'a', {enumerable: true, get() { node.send({payload: msg.payload.n}); return 1; }}); return msg;"})
	require.NoError(t, h.receive(largeMsg()))
	require.Len(t, h.rec.All(), 2)
	b, err := json.Marshal(h.rec.All()[1].Msg["payload"])
	require.NoError(t, err)
	assert.Contains(t, string(b), `"n":1.5`)
}
