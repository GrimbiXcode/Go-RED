package trigger

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/GrimbiXcode/Go-RED/internal/nodes/nodetest"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

func configured(t *testing.T, config map[string]any) *Node {
	t.Helper()
	n := &Node{}
	require.NoError(t, n.SetConfig(config))
	t.Cleanup(func() { _ = n.Close() })
	return n
}

// flow is a node with what it sent and its status.
type flow struct {
	*Node
	nodetest.Recorder
	t        *testing.T
	ctx      context.Context
	statuses []string
}

func newFlow(t *testing.T, config map[string]any) *flow {
	f := &flow{Node: configured(t, config), t: t}
	f.ctx = nodetest.Context(nodetest.Runtime(&f.Recorder, registry.RuntimeOptions{Status: func(s registry.Status) { f.statuses = append(f.statuses, s.Text) }}))
	return f
}

func (f *flow) in(msg registry.Msg) {
	f.t.Helper()
	require.NoError(f.t, f.Receive(f.ctx, msg, &f.Recorder))
}

func (f *flow) payloads() []any {
	out := []any{}
	for _, s := range f.All() {
		out = append(out, s.Msg["payload"])
	}
	return out
}

func value(typ, v string) map[string]any { return map[string]any{"type": typ, "value": v} }

const long = 3600_000.0

func TestIgnore(t *testing.T) {
	f := newFlow(t, map[string]any{"mode": "ignore", "delayMs": 40.0, "secondPayload": value("str", "off")})
	for i := range 5 {
		f.in(registry.Msg{"payload": float64(i), "n": float64(i)})
	}
	assert.Equal(t, []any{0.0}, f.payloads())
	sent := f.WaitFor(t, 2, time.Second)
	assert.Equal(t, "off", sent[1].Msg["payload"])
	assert.Equal(t, 0.0, sent[1].Msg["n"], "made from the message that started the wait")
	f.in(registry.Msg{"payload": 9.0})
	assert.Equal(t, []any{0.0, "off", 9.0}, f.payloads(), "the wait is over")
	assert.Equal(t, []string{"waiting", "", "waiting"}, f.statuses)
}

func TestIgnoreWithoutASecondMessage(t *testing.T) {
	f := newFlow(t, map[string]any{"mode": "ignore", "delayMs": 30.0})
	f.in(registry.Msg{"payload": 1.0})
	f.in(registry.Msg{"payload": 2.0})
	require.Eventually(t, func() bool { return !f.isWaiting("") }, time.Second, time.Millisecond)
	f.in(registry.Msg{"payload": 3.0})
	assert.Equal(t, []any{1.0, 3.0}, f.payloads())
}

func TestIgnoreAndSendTheLatest(t *testing.T) {
	f := newFlow(t, map[string]any{"mode": "ignore", "delayMs": 40.0, "secondPayload": value("msg", "payload"), "secondFrom": "latest"})
	for i := range 5 {
		f.in(registry.Msg{"payload": float64(i)})
	}
	f.WaitFor(t, 2, time.Second)
	assert.Equal(t, []any{0.0, 4.0}, f.payloads())
}

// Nothing first and the latest message at the end: what settles an input.
func TestExtendUntilItIsQuiet(t *testing.T) {
	f := newFlow(t, map[string]any{"mode": "extend", "delayMs": 60.0, "firstPayload": map[string]any{}, "secondPayload": value("msg", "payload"), "secondFrom": "latest"})
	start := time.Now()
	for i := range 6 {
		f.in(registry.Msg{"payload": float64(i)})
		time.Sleep(20 * time.Millisecond)
	}
	f.WaitFor(t, 1, time.Second)
	assert.Greater(t, time.Since(start), 150*time.Millisecond)
	time.Sleep(80 * time.Millisecond)
	assert.Equal(t, []any{5.0}, f.payloads())
}

func TestReset(t *testing.T) {
	for _, mode := range []string{"each", "ignore", "extend"} {
		t.Run(mode, func(t *testing.T) {
			f := newFlow(t, map[string]any{"mode": mode, "delayMs": 20.0, "secondPayload": value("str", "late"), "resetPayload": "0"})
			f.in(registry.Msg{"payload": 1.0})
			f.in(registry.Msg{"reset": true, "payload": "x"})
			f.in(registry.Msg{"payload": 2.0})
			f.in(registry.Msg{"payload": 0.0})
			time.Sleep(50 * time.Millisecond)
			assert.Equal(t, []any{1.0, 2.0}, f.payloads())
			assert.Empty(t, f.waits)
		})
	}
}

func TestWaitUntilAReset(t *testing.T) {
	f := newFlow(t, map[string]any{"mode": "ignore", "delayMs": 0.0, "secondPayload": value("str", "never")})
	f.in(registry.Msg{"payload": 1.0})
	f.in(registry.Msg{"payload": 2.0})
	time.Sleep(20 * time.Millisecond)
	f.in(registry.Msg{"payload": 3.0})
	assert.Equal(t, []any{1.0}, f.payloads())
	f.in(registry.Msg{"reset": ""})
	f.in(registry.Msg{"payload": 4.0})
	assert.Equal(t, []any{1.0, 4.0}, f.payloads())
}

func TestTopics(t *testing.T) {
	f := newFlow(t, map[string]any{"mode": "ignore", "delayMs": long, "separateTopics": true})
	send := func(topic any, payload float64) { f.in(registry.Msg{"topic": topic, "payload": payload}) }
	send("a", 1)
	send("b", 2)
	send(7.0, 3)
	send("a", 4)
	send("7", 5)
	assert.Equal(t, []any{1.0, 2.0, 3.0}, f.payloads())
	f.in(registry.Msg{"topic": "a", "reset": true})
	send("b", 6)
	send("a", 7)
	assert.Equal(t, []any{1.0, 2.0, 3.0, 7.0}, f.payloads())
	f.in(registry.Msg{"reset": true})
	send("b", 8)
	assert.Equal(t, []any{1.0, 2.0, 3.0, 7.0, 8.0}, f.payloads(), "without a topic all are reset")
}

func TestRepeat(t *testing.T) {
	f := newFlow(t, map[string]any{"mode": "repeat", "delayMs": 5.0})
	f.in(registry.Msg{"payload": map[string]any{"v": 1.0}})
	sent := f.WaitFor(t, 3, time.Second)
	sent[0].Msg["payload"].(map[string]any)["v"] = 2.0
	n := f.Len()
	sent = f.WaitFor(t, n+2, time.Second)
	assert.Equal(t, map[string]any{"v": 1.0}, sent[n+1].Msg["payload"], "the messages share nothing")

	f.in(registry.Msg{"payload": "new"})
	n = f.Len()
	sent = f.WaitFor(t, n+3, time.Second)
	assert.Equal(t, "new", sent[n+2].Msg["payload"])

	f.in(registry.Msg{"reset": true})
	time.Sleep(20 * time.Millisecond)
	n = f.Len()
	time.Sleep(40 * time.Millisecond)
	assert.Equal(t, n, f.Len())
}

func TestFailedFirstPayloadStartsNoWait(t *testing.T) {
	n := configured(t, map[string]any{"mode": "ignore", "delayMs": long, "firstPayload": value("jsonata", "$error('no')")})
	_, err := nodetest.Run(context.Background(), n, registry.Msg{})
	require.Error(t, err)
	assert.Empty(t, n.waits)
	assert.Empty(t, n.byTopic)
}

func TestWaitsAreForgotten(t *testing.T) {
	n := configured(t, map[string]any{"delayMs": 1.0, "secondPayload": value("str", "x")})
	rec := &nodetest.Recorder{}
	for range 100 {
		require.NoError(t, n.Receive(context.Background(), registry.Msg{}, rec))
	}
	rec.WaitFor(t, 200, time.Second)
	n.mu.Lock()
	defer n.mu.Unlock()
	assert.Empty(t, n.waits)
}

func TestModesAreChecked(t *testing.T) {
	assert.Error(t, (&Node{}).SetConfig(map[string]any{"mode": "often"}))
	assert.Error(t, (&Node{}).SetConfig(map[string]any{"mode": "repeat", "delayMs": 0.0}))
}
