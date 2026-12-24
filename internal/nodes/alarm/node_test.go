package alarm

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/GrimbiXcode/Go-RED/internal/nodes/nodetest"
	"github.com/GrimbiXcode/Go-RED/internal/notices"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

// bench is a node whose clock the test moves.
type bench struct {
	t       *testing.T
	n       *Node
	rec     *nodetest.Recorder
	notices *notices.Manager
	store   registry.ContextStore
	ctx     context.Context
	stop    func()
	time    time.Time
}

func newBench(t *testing.T, config map[string]any, store registry.ContextStore) *bench {
	t.Helper()
	b := &bench{t: t, n: &Node{}, rec: &nodetest.Recorder{}, notices: notices.NewManager(), store: store, time: time.Date(2026, 1, 31, 12, 0, 0, 0, time.UTC)}
	b.n.now = func() time.Time { return b.time }
	require.NoError(t, b.n.SetConfig(config))
	rt := nodetest.Runtime(b.rec, registry.RuntimeOptions{FlowID: "f", NodeID: "n", Notices: b.notices, NodeContext: store})
	require.NoError(t, b.n.Open(rt))
	b.stop = nodetest.Start(t, b.n, rt, b.rec)
	b.ctx = nodetest.Context(rt)
	return b
}

func (b *bench) send(msg registry.Msg) {
	b.t.Helper()
	require.NoError(b.t, b.n.Receive(b.ctx, msg, b.rec))
}

func (b *bench) value(v any) { b.t.Helper(); b.send(registry.Msg{"payload": v}) }

// pass moves the clock and lets the node notice.
func (b *bench) pass(d time.Duration) {
	b.n.mu.Lock()
	b.time = b.time.Add(d)
	b.n.mu.Unlock()
	b.n.poke()
}

// events returns the events so far and forgets them; it waits for count.
func (b *bench) events(count int) []string {
	b.t.Helper()
	b.rec.WaitFor(b.t, count, 5*time.Second)
	out := []string{}
	for _, s := range b.rec.All() {
		e := s.Msg["alarm"].(map[string]any)
		out = append(out, e["event"].(string)+" "+e["level"].(string))
		port := map[string]int{eventRaised: outRaised, eventCleared: outCleared}
		want, ok := port[e["event"].(string)]
		if !ok {
			want = outOther
		}
		assert.Equal(b.t, want, s.Port)
	}
	b.rec.Reset()
	return out
}

func (b *bench) list() []notices.Notice { return b.notices.List("home", "", true) }

// quiet checks that nothing more happens by itself.
func (b *bench) quiet() {
	b.t.Helper()
	b.n.poke()
	time.Sleep(20 * time.Millisecond)
	assert.Empty(b.t, b.rec.All())
}

func limits(more map[string]any) map[string]any {
	config := map[string]any{"title": "Oven", "unit": "°C", "alarmHigh": 90.0, "warnHigh": 80.0, "warnLow": 20.0, "alarmLow": 10.0, "hysteresis": 2.0, "acknowledge": false}
	for k, v := range more {
		config[k] = v
	}
	return config
}

func TestLimits(t *testing.T) {
	for _, tt := range []struct {
		name   string
		values []any
		want   []string
	}{
		{"nothing", []any{50.0, 79.9, 20.1}, []string{}},
		{"once, not with every value", []any{80.0, 85.0, 89.0}, []string{"raised warning"}},
		{"hysteresis", []any{80.0, 78.5, 80.0, 78.0}, []string{"raised warning", "cleared warning"}},
		{"more and less urgent", []any{85.0, 95.0, 89.0, 88.0, 50.0}, []string{"raised warning", "raised alarm", "lowered warning", "cleared warning"}},
		{"low", []any{20.0, 10.0, 11.9, 12.0, 21.9, 22.0}, []string{"raised warning", "raised alarm", "lowered warning", "cleared warning"}},
		{"from one side to the other", []any{95.0, 5.0, 50.0}, []string{"raised alarm", "raised alarm", "cleared alarm"}},
		{"to the other side, less urgent", []any{95.0, 15.0}, []string{"raised alarm", "raised warning"}},
		{"text with a number", []any{"95.5", " 50 "}, []string{"raised alarm", "cleared alarm"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			b := newBench(t, limits(nil), nil)
			for _, v := range tt.values {
				b.value(v)
			}
			assert.Equal(t, tt.want, b.events(0))
			b.quiet()
		})
	}
}

func TestMessage(t *testing.T) {
	b := newBench(t, limits(nil), nil)
	b.send(registry.Msg{"payload": 95.5, "topic": "3", "order": 7})
	b.send(registry.Msg{"payload": 50.0, "topic": "3"})
	all := b.rec.All()
	assert.Equal(t, "Oven 3: alarm, 95.5 °C (limit 90 °C)", all[0].Msg["payload"])
	assert.Equal(t, 7, all[0].Msg["order"])
	assert.Equal(t, map[string]any{
		"event": "raised", "name": "Oven", "topic": "3", "level": "alarm", "value": 95.5, "unit": "°C", "limit": 90.0, "side": "high",
		"active": true, "open": false, "acknowledged": false, "time": "2026-01-31T12:00:00.000Z", "since": "2026-01-31T12:00:00.000Z",
	}, all[0].Msg["alarm"])
	assert.Equal(t, "Oven 3: back to normal, 50 °C", all[1].Msg["payload"])
	assert.Equal(t, false, all[1].Msg["alarm"].(map[string]any)["active"])

	b = newBench(t, limits(map[string]any{"text": "{{topic}} hat {{alarm.value}} ({{payload}})", "clearText": "{{topic}} ist gut", "acknowledge": true}), nil)
	b.send(registry.Msg{"payload": 95.5, "topic": "O3"})
	assert.Equal(t, "O3 hat 95.5 (95.5)", b.rec.Last()["payload"])
	assert.Equal(t, "O3 hat 95.5 (95.5)", b.list()[0].Text)
	b.send(registry.Msg{"payload": 50.0, "topic": "O3"})
	assert.Equal(t, "O3 ist gut", b.rec.Last()["payload"])
	assert.Equal(t, "O3 ist gut", b.list()[0].Text)
}

func TestDelays(t *testing.T) {
	b := newBench(t, limits(map[string]any{"onDelay": 10.0, "offDelay": 5.0}), nil)
	b.value(95.0)
	b.pass(9 * time.Second)
	b.value(50.0) // a short peak
	b.pass(time.Minute)
	b.quiet()

	// The time runs without new values, and jumping between a warning and an
	// alarm does not start it again.
	b.value(85.0)
	b.pass(6 * time.Second)
	b.value(95.0)
	b.pass(4 * time.Second)
	assert.Equal(t, []string{"raised warning"}, b.events(1))
	b.pass(6 * time.Second)
	assert.Equal(t, []string{"raised alarm"}, b.events(1))

	b.value(50.0)
	b.pass(4 * time.Second)
	b.quiet()
	b.value(95.0)
	b.value(50.0)
	b.pass(4 * time.Second)
	b.quiet()
	b.pass(time.Second)
	assert.Equal(t, []string{"cleared alarm"}, b.events(1))
	assert.Empty(t, b.n.alarms)
}

func TestAcknowledge(t *testing.T) {
	b := newBench(t, limits(map[string]any{"acknowledge": true}), nil)
	b.value(95.0)
	assert.Equal(t, []string{"raised alarm"}, b.events(1))
	list := b.list()
	require.Len(t, list, 1)
	assert.Equal(t, "Oven", list[0].Title)
	assert.Equal(t, "alarm, 95 °C (limit 90 °C)", list[0].Text)
	assert.True(t, list[0].Acknowledge)
	assert.False(t, b.notices.List("home", "", false)[0].Acknowledge, "who may only read has no button")

	// The button of a dashboard.
	require.NoError(t, b.notices.Answer(list[0].ID, "home", "ada", true))
	assert.Error(t, b.notices.Answer(list[0].ID, "home", "bob", true))
	b.rec.WaitFor(t, 1, 5*time.Second)
	assert.Equal(t, "ada", b.rec.Last()["alarm"].(map[string]any)["user"])
	assert.Equal(t, []string{"acknowledged alarm"}, b.events(1))
	list = b.list()
	require.Len(t, list, 1)
	assert.True(t, list[0].Acknowledged)
	assert.Equal(t, "ada", list[0].AcknowledgedBy)
	b.value(50.0)
	assert.Equal(t, []string{"cleared alarm"}, b.events(1))
	assert.Empty(t, b.list())

	// Over before anybody saw it: it stays until somebody did.
	b.value(85.0)
	b.value(50.0)
	assert.Equal(t, []string{"raised warning", "cleared warning"}, b.events(2))
	assert.Equal(t, "back to normal, 50 °C", b.list()[0].Text)
	b.send(registry.Msg{"acknowledge": true, "user": "eve"})
	assert.Equal(t, "eve", b.rec.Last()["alarm"].(map[string]any)["user"])
	assert.Equal(t, []string{"acknowledged warning"}, b.events(1))
	assert.Empty(t, b.list())
	b.send(registry.Msg{"acknowledge": true})
	b.quiet()

	// More urgent than what was acknowledged.
	b.value(85.0)
	b.send(registry.Msg{"acknowledge": true})
	b.value(95.0)
	assert.Equal(t, []string{"raised warning", "acknowledged warning", "raised alarm"}, b.events(3))
	assert.True(t, b.list()[0].Acknowledge)
}

func TestTopics(t *testing.T) {
	b := newBench(t, limits(map[string]any{"acknowledge": true}), nil)
	for _, topic := range []string{"a", "b", "c"} {
		b.send(registry.Msg{"payload": 95.0, "topic": topic})
	}
	assert.Len(t, b.events(3), 3)
	b.send(registry.Msg{"acknowledge": true, "topic": "b"})
	assert.Equal(t, "b", b.rec.Last()["topic"])
	assert.Equal(t, registry.Status{Fill: "red", Shape: "dot", Text: "3 alarms, 2 to acknowledge"}, b.n.status)
	b.rec.Reset()
	b.send(registry.Msg{"acknowledge": true})
	assert.Len(t, b.events(2), 2)

	for i := range maxTopics - 3 {
		b.send(registry.Msg{"payload": 95.0, "topic": time.Duration(i).String()})
	}
	assert.ErrorIs(t, b.n.Receive(b.ctx, registry.Msg{"payload": 95.0, "topic": "more"}, b.rec), errTooMany)
	b.send(registry.Msg{"payload": 50.0, "topic": "more"})
}

func TestShelve(t *testing.T) {
	b := newBench(t, limits(map[string]any{"acknowledge": true}), nil)
	b.value(95.0)
	b.send(registry.Msg{"shelve": 60.0, "user": "ada"})
	assert.Equal(t, []string{"raised alarm", "shelved alarm"}, b.events(2))
	assert.Empty(t, b.list())
	b.value(50.0)
	b.value(95.0)
	b.quiet()
	b.pass(time.Minute)
	assert.Equal(t, []string{"unshelved alarm", "raised alarm"}, b.events(2))
	assert.Len(t, b.list(), 1)

	// Over in the meantime.
	b.send(registry.Msg{"acknowledge": true})
	b.send(registry.Msg{"shelve": 60.0})
	b.value(50.0)
	b.send(registry.Msg{"shelve": 0.0})
	assert.Equal(t, []string{"acknowledged alarm", "shelved alarm", "unshelved alarm", "cleared alarm"}, b.events(4))
	assert.Empty(t, b.n.alarms)

	// Before anything happens, for every topic; what came and went is gone.
	b.send(registry.Msg{"shelve": 60.0})
	b.rec.Reset()
	for _, v := range []float64{50, 95, 50} {
		b.send(registry.Msg{"payload": v, "topic": "a"})
	}
	b.send(registry.Msg{"payload": 95.0, "topic": "b"})
	b.quiet()
	b.pass(time.Minute)
	got := b.events(4)
	assert.ElementsMatch(t, []string{"unshelved ", "unshelved alarm", "unshelved alarm", "raised alarm"}, got)
	assert.Len(t, b.list(), 1)

	for _, bad := range []any{-1.0, "soon", 8 * 24 * 3600.0} {
		assert.Error(t, b.n.Receive(b.ctx, registry.Msg{"shelve": bad}, b.rec))
	}
}

func TestStateIsKept(t *testing.T) {
	store := registry.NewMemoryContext()
	b := newBench(t, limits(map[string]any{"acknowledge": true}), store)
	b.send(registry.Msg{"payload": 95.0, "topic": "a"})
	b.send(registry.Msg{"payload": 95.0, "topic": "b"})
	b.send(registry.Msg{"acknowledge": true, "topic": "b"})
	old := b.list()[0]
	b.stop()
	assert.Empty(t, b.list())

	b = newBench(t, limits(map[string]any{"acknowledge": true}), store)
	require.Eventually(t, func() bool { return len(b.list()) == 2 }, 5*time.Second, time.Millisecond)
	for _, n := range b.list() {
		assert.Equal(t, old.At, n.At)
	}
	b.send(registry.Msg{"payload": 96.0, "topic": "a"})
	b.quiet()
	b.send(registry.Msg{"payload": 50.0, "topic": "b"})
	assert.Equal(t, []string{"cleared alarm"}, b.events(1))
	b.stop()

	// The limit is gone.
	b = newBench(t, map[string]any{"alarmHigh": 200.0, "acknowledge": false}, store)
	b.send(registry.Msg{"payload": 96.0, "topic": "a"})
	assert.Equal(t, []string{"cleared alarm"}, b.events(1))
	b.send(registry.Msg{"acknowledge": true, "topic": "a"})
	_, kept := store.Get(stateKey)
	assert.False(t, kept)
}

func TestTrueAndBadValues(t *testing.T) {
	b := newBench(t, map[string]any{"mode": "true", "level": "warning", "title": "Door"}, nil)
	for _, v := range []any{false, "true", 1.0, 0.0} {
		b.value(v)
	}
	assert.Equal(t, "Door: warning", b.rec.All()[0].Msg["payload"])
	assert.Equal(t, []string{"raised warning", "cleared warning"}, b.events(2))
	assert.ErrorContains(t, b.n.Receive(b.ctx, registry.Msg{"payload": 5.0}, b.rec), "true or false")

	b = newBench(t, limits(nil), nil)
	b.value(95.0)
	b.rec.Reset()
	for _, v := range []any{nil, "warm", "NaN", "Inf", "", true, map[string]any{}} {
		assert.ErrorContains(t, b.n.Receive(b.ctx, registry.Msg{"payload": v}, b.rec), "not a number")
	}
	b.quiet()
	assert.Len(t, b.n.alarms, 1)
}

func TestConfig(t *testing.T) {
	for name, config := range map[string]map[string]any{
		"no limit": {}, "order": {"alarmHigh": 5.0, "warnHigh": 6.0}, "equal": {"warnHigh": 5.0, "warnLow": 5.0}, "text": {"alarmHigh": "hot"},
		"hysteresis": {"alarmHigh": 5.0, "hysteresis": -1.0}, "delay": {"alarmHigh": 5.0, "onDelay": -1.0}, "mode": {"mode": "x"}, "level": {"mode": "true", "level": "info"},
	} {
		assert.Error(t, (&Node{}).SetConfig(config), name)
	}
	n := &Node{}
	require.NoError(t, n.SetConfig(map[string]any{"alarmHigh": 0.0, "warnHigh": nil, "warnLow": ""}))
	assert.Len(t, n.rules.conditions, 1)
}
