package escalate

import (
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/GrimbiXcode/Go-RED/internal/nodes/nodetest"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/oncall"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

// A Monday.
var noon = time.Date(2027, 1, 4, 12, 0, 0, 0, time.Local)

type bench struct {
	t        *testing.T
	n        *Node
	time     time.Time
	warnings int
	last     registry.Msg
}

type object = map[string]any

func steps(list ...object) object {
	raw := []any{}
	for _, s := range list {
		raw = append(raw, s)
	}
	return object{"steps": raw}
}

func newBench(t *testing.T, config object, store registry.ContextStore, at time.Duration) *bench {
	t.Helper()
	b := &bench{t: t, time: noon.Add(at)}
	b.n = &Node{now: func() time.Time { return b.time }}
	require.NoError(t, b.n.SetConfig(config))
	duty := &oncall.Node{}
	require.NoError(t, duty.SetConfig(object{"mode": "plan", "people": []any{object{"name": "ada", "email": "ada@example.org", "phone": "1"}},
		"plan": []any{object{"person": "ada", "from": "12:00", "to": "13:00"}}}))
	require.NoError(t, b.n.Open(nodetest.Runtime(&nodetest.Recorder{}, registry.RuntimeOptions{NodeContext: store,
		Debug:   func(registry.DebugOutput) { b.warnings++ },
		GetNode: func(id string) (registry.Node, bool) { return duty, id == "duty" }})))
	return b
}

// at moves the clock, as Start does, and returns what was sent.
func (b *bench) at(after time.Duration) []string {
	b.n.mu.Lock()
	defer b.n.mu.Unlock()
	b.time = noon.Add(after)
	send := b.n.later
	b.n.later = nil
	for _, e := range b.n.sorted() {
		due, _ := b.n.due(e, b.time)
		send = append(send, due...)
	}
	b.n.keep()
	texts := []string{}
	for _, o := range send {
		b.last = o.msg
		text := fmt.Sprintf("%d %v %v", o.port, o.msg["escalation"].(map[string]any)["event"], o.msg["payload"])
		if p, ok := o.msg["onCall"].(map[string]any); ok {
			text += fmt.Sprint(" for ", p["name"])
		}
		texts = append(texts, text)
	}
	return texts
}

func (b *bench) give(msg registry.Msg) {
	b.t.Helper()
	require.NoError(b.t, b.n.Receive(b.t.Context(), msg, &nodetest.Recorder{}))
}

func alarm(event, level, text string) registry.Msg {
	return registry.Msg{"topic": "oven", "payload": text, "alarm": object{"event": event, "level": level}}
}

func TestStepByStep(t *testing.T) {
	config := steps(object{"name": "team"}, object{"name": "boss", "after": 1800.0}, object{"name": "duty", "after": 600.0, "onCall": "duty"})
	config["repeat"] = 900.0
	b := newBench(t, config, nil, 0)
	assert.Empty(t, b.at(0))
	msg := alarm("raised", "alarm", "hot")
	msg["req"] = object{"ip": "x"}
	b.give(msg)
	assert.Equal(t, []string{"0 step hot"}, b.at(0))
	assert.NotContains(t, b.last, "req")
	assert.Empty(t, b.at(599*time.Second))
	assert.Equal(t, []string{"2 step hot for ada"}, b.at(600*time.Second))
	assert.Equal(t, "ada@example.org", b.last["to"])
	assert.Equal(t, object{"event": "step", "step": 3, "name": "duty", "since": stamp(noon), "time": stamp(noon.Add(10 * time.Minute)), "seconds": 600.0}, b.last["escalation"])
	b.give(alarm("raised", "alarm", "hotter")) // the same alarm, a new text
	assert.Equal(t, []string{"1 step hotter"}, b.at(30*time.Minute))
	assert.NotContains(t, b.last, "onCall")
	assert.Empty(t, b.at(44*time.Minute))
	assert.Equal(t, []string{"1 repeat hotter"}, b.at(45*time.Minute))
	assert.Equal(t, []string{"1 repeat hotter"}, b.at(60*time.Minute))

	// Everybody who was told learns that it is over, ada too.
	b.give(alarm("acknowledged", "alarm", "seen by bob"))
	assert.Equal(t, []string{"0 ended seen by bob", "2 ended seen by bob for ada", "1 ended seen by bob"}, b.at(61*time.Minute))
	assert.Equal(t, "acknowledged", b.last["escalation"].(map[string]any)["reason"])
	assert.Empty(t, b.at(3*time.Hour))
	b.give(alarm("cleared", "", "normal"))
	b.give(alarm("lowered", "warning", "warm"))
	assert.Empty(t, b.at(3*time.Hour), "it was over already")
}

func TestWarnings(t *testing.T) {
	config := steps(object{"name": "team"}, object{"name": "duty", "after": 60.0, "level": "alarm"})
	config["repeat"] = 600.0
	b := newBench(t, config, nil, 0)
	b.give(alarm("raised", "warning", "warm"))
	assert.Equal(t, []string{"0 step warm"}, b.at(0))
	assert.Empty(t, b.at(5*time.Minute))
	// Worse than before: from the beginning.
	b.give(alarm("raised", "alarm", "hot"))
	assert.Equal(t, []string{"0 step hot"}, b.at(5*time.Minute))
	assert.Equal(t, []string{"1 step hot"}, b.at(6*time.Minute))
	b.give(alarm("lowered", "warning", "warm"))
	assert.Empty(t, b.at(time.Hour), "nobody is woken again for a warning")
	b.give(alarm("cleared", "", "normal"))
	assert.Equal(t, []string{"0 ended normal", "1 ended normal"}, b.at(time.Hour))
}

func TestNobodyIsOnCall(t *testing.T) {
	b := newBench(t, steps(object{"onCall": "duty"}, object{"after": 600.0, "onCall": "duty"}, object{"after": 1200.0}), nil, 2*time.Hour)
	b.give(alarm("raised", "alarm", "hot"))
	assert.Equal(t, []string{"2 step hot"}, b.at(2*time.Hour), "the next one who is there gets it at once")
	assert.Zero(t, b.warnings)
	b.give(alarm("cleared", "", "normal"))
	assert.Equal(t, []string{"2 ended normal"}, b.at(2*time.Hour))

	for _, id := range []string{"duty", "gone"} {
		b = newBench(t, steps(object{}, object{"onCall": id}), nil, 2*time.Hour)
		b.give(alarm("raised", "alarm", "hot"))
		assert.Equal(t, []string{"0 step hot", "1 step hot"}, b.at(2*time.Hour), "never silent")
		assert.NotZero(t, b.warnings)
	}
}

func TestOtherSources(t *testing.T) {
	b := newBench(t, steps(object{"after": 60.0}), nil, 0)
	b.give(registry.Msg{"topic": "z", "payload": "no message", "watchdog": object{"missing": true}})
	b.at(time.Second)
	b.give(registry.Msg{"topic": "a", "payload": "door open"})
	assert.Equal(t, []string{"0 step no message", "0 step door open"}, b.at(2*time.Minute), "in the order they came")
	b.give(registry.Msg{"topic": "z", "payload": "messages again", "watchdog": object{"missing": false}})
	assert.Equal(t, []string{"0 ended messages again"}, b.at(2*time.Minute))
	b.give(registry.Msg{"topic": "c", "payload": "soon"})
	b.give(registry.Msg{"acknowledge": true})
	assert.Equal(t, []string{"0 ended door open: acknowledged"}, b.at(2*time.Minute), "c told nobody yet")
	assert.Empty(t, b.n.open)

	config := steps(object{})
	config["tellEnd"] = false
	b = newBench(t, config, nil, 0)
	b.give(registry.Msg{"topic": "a", "payload": "x"})
	b.at(0)
	b.give(registry.Msg{"topic": "a", "reset": true})
	assert.Empty(t, b.at(0))
}

func TestGoesOnAfterARestart(t *testing.T) {
	store := registry.NewMemoryContext()
	config := steps(object{}, object{"after": 600.0, "onCall": "duty"}, object{"after": 5400.0})
	b := newBench(t, config, store, 0)
	msg := alarm("raised", "alarm", "hot")
	msg["raw"] = []byte{0, 255}
	b.give(msg)
	b.at(0)

	b = newBench(t, config, store, time.Hour-time.Minute)
	assert.Equal(t, []string{"1 step hot for ada"}, b.at(time.Hour-time.Minute))
	assert.Equal(t, []byte{0, 255}, b.last["raw"])
	b = newBench(t, config, store, time.Hour)
	b.give(alarm("cleared", "", "normal"))
	assert.Equal(t, []string{"0 ended normal", "1 ended normal for ada"}, b.at(time.Hour))
	_, kept := store.Get(stateKey)
	assert.False(t, kept)
}

func TestStartSends(t *testing.T) {
	n := &Node{}
	require.NoError(t, n.SetConfig(steps(object{}, object{"after": 0.05})))
	rec := &nodetest.Recorder{}
	rt := nodetest.Runtime(rec, registry.RuntimeOptions{})
	require.NoError(t, n.Open(rt))
	nodetest.Start(t, n, rt, rec)
	require.NoError(t, n.Receive(t.Context(), registry.Msg{"topic": "a", "payload": "x"}, rec))
	sent := rec.WaitFor(t, 2, time.Second)
	assert.Equal(t, []int{0, 1}, []int{sent[0].Port, sent[1].Port})
}

func TestMistakes(t *testing.T) {
	for _, config := range []object{{}, steps(object{"after": -1.0}), {"steps": []any{object{}}, "repeat": 0.5}} {
		assert.Error(t, (&Node{}).SetConfig(config))
	}
}
