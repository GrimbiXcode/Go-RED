package watchdog

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/GrimbiXcode/Go-RED/internal/nodes/nodetest"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

var noon = time.Date(2026, 1, 31, 12, 0, 0, 0, time.UTC)

type bench struct {
	t    *testing.T
	n    *Node
	rec  *nodetest.Recorder
	time time.Time
}

func newBench(t *testing.T, config map[string]any, store registry.ContextStore, at time.Duration) *bench {
	t.Helper()
	b := &bench{t: t, rec: &nodetest.Recorder{}, time: noon.Add(at)}
	b.n = &Node{now: func() time.Time { return b.time }}
	require.NoError(t, b.n.SetConfig(config))
	require.NoError(t, b.n.Open(nodetest.Runtime(b.rec, registry.RuntimeOptions{NodeContext: store})))
	return b
}

// at moves the clock, as Start does, and returns the texts that were sent.
func (b *bench) at(after time.Duration) []string {
	b.n.mu.Lock()
	b.time = noon.Add(after)
	send, _ := b.n.expire(b.time)
	b.n.mu.Unlock()
	texts := []string{}
	for _, m := range send {
		texts = append(texts, m["payload"].(string))
	}
	return texts
}

// give passes a message and returns the texts of what was back.
func (b *bench) give(topic string, payload any) []string {
	b.t.Helper()
	b.rec.Reset()
	require.NoError(b.t, b.n.Receive(b.t.Context(), registry.Msg{"topic": topic, "payload": payload}, b.rec))
	texts := []string{}
	for _, s := range b.rec.All() {
		assert.Equal(b.t, outBack, s.Port)
		texts = append(texts, s.Msg["payload"].(string))
	}
	return texts
}

func TestTopics(t *testing.T) {
	b := newBench(t, map[string]any{"title": "Meter", "timeout": 60.0}, nil, 0)
	assert.Empty(t, b.give("a", 1.0))
	b.at(30 * time.Second)
	assert.Empty(t, b.give("b", 1.0))
	assert.Empty(t, b.at(59*time.Second))
	assert.Equal(t, []string{"Meter a: no message for 1 min"}, b.at(60*time.Second))
	assert.Empty(t, b.at(61*time.Second), "once")
	assert.Equal(t, []string{"Meter b: no message for 1 min"}, b.at(90*time.Second))
	b.at(150 * time.Second)
	assert.Equal(t, []string{"Meter a: messages again after 2 min 30 s"}, b.give("a", 1.0))
	assert.Equal(t, map[string]any{
		"event": "back", "missing": false, "name": "Meter", "topic": "a", "time": "2026-01-31T12:02:30.000Z", "last": "2026-01-31T12:00:00.000Z", "seconds": 150.0,
	}, b.rec.Last()["watchdog"])
	assert.Empty(t, b.give("a", 1.0))
	assert.Equal(t, []string{"Meter a: no message for 1 min"}, b.at(210*time.Second))

	require.NoError(t, b.n.Receive(t.Context(), registry.Msg{"topic": "a", "reset": true}, b.rec))
	assert.Len(t, b.n.watches, 1)
	require.NoError(t, b.n.Receive(t.Context(), registry.Msg{"reset": true}, b.rec))
	assert.Empty(t, b.at(time.Hour))
}

func TestWhatNeverCame(t *testing.T) {
	b := newBench(t, map[string]any{"timeout": 60.0}, nil, 0)
	assert.Equal(t, []string{"Watchdog: no message for 1 min"}, b.at(time.Minute))
	assert.Equal(t, []string{"Watchdog: messages again after 1 min"}, b.give("a", 1.0))
	assert.Len(t, b.n.watches, 1)
	assert.Equal(t, []string{"a: no message for 1 min"}, b.at(2*time.Minute))

	b = newBench(t, map[string]any{"timeout": 60.0, "topics": []any{"a", " b ", ""}}, nil, 0)
	b.at(30 * time.Second)
	b.give("a", 1.0)
	b.give("other", 1.0)
	assert.Equal(t, []string{"b: no message for 1 min"}, b.at(time.Minute))
	assert.Len(t, b.n.watches, 2)

	b = newBench(t, map[string]any{"timeout": 60.0, "fromStart": false, "topics": []any{"a", "b"}}, nil, 0)
	b.give("a", 1.0)
	assert.Equal(t, []string{"a: no message for 1 min"}, b.at(time.Minute), "b never came")
}

func TestAValueThatHangs(t *testing.T) {
	b := newBench(t, map[string]any{"timeout": 60.0, "changes": true}, nil, 0)
	value := map[string]any{"temp": 20.0}
	b.give("a", value)
	b.at(50 * time.Second)
	b.give("a", map[string]any{"temp": 20.0})
	assert.Equal(t, []string{"a: no new value for 1 min"}, b.at(time.Minute))
	assert.Empty(t, b.give("a", map[string]any{"temp": 20.0}))
	value["temp"] = 21.0 // what another node does with its message changes nothing here
	assert.Len(t, b.give("a", map[string]any{"temp": 21.0}), 1)
}

func TestRepeat(t *testing.T) {
	b := newBench(t, map[string]any{"timeout": 60.0, "repeat": 3600.0}, nil, 0)
	b.give("a", 1.0)
	assert.Len(t, b.at(time.Minute), 1)
	assert.Empty(t, b.at(time.Hour))
	assert.Equal(t, []string{"a: no message for 1 h 1 min"}, b.at(61*time.Minute))
}

func TestStateIsKept(t *testing.T) {
	store := registry.NewMemoryContext()
	config := map[string]any{"timeout": 60.0}
	b := newBench(t, config, store, 0)
	b.give("a", 1.0)
	b.at(30 * time.Second)
	b.give("b", 1.0)
	b.at(time.Minute) // a is missing

	b = newBench(t, config, store, time.Hour)
	assert.Empty(t, b.at(time.Hour+30*time.Second), "the time starts anew")
	assert.Equal(t, []string{"b: no message for 1 h"}, b.at(time.Hour+time.Minute), "a was reported before")
	assert.Equal(t, []string{"a: messages again after 1 h 1 min"}, b.give("a", 1.0))

	b = newBench(t, map[string]any{"timeout": 60.0, "topics": []any{"c"}}, store, 0)
	assert.Len(t, b.n.watches, 1, "only what is on the list now")
}

func TestRuns(t *testing.T) {
	n, rec := &Node{}, &nodetest.Recorder{}
	require.NoError(t, n.SetConfig(map[string]any{"timeout": 0.1}))
	rt := nodetest.Runtime(rec, registry.RuntimeOptions{})
	require.NoError(t, n.Open(rt))
	stop := nodetest.Start(t, n, rt, rec)
	require.NoError(t, n.Receive(nodetest.Context(rt), registry.Msg{"topic": "a"}, rec))
	sent := rec.WaitFor(t, 1, 5*time.Second)
	assert.Equal(t, outMissing, sent[0].Port)
	assert.Equal(t, "a", sent[0].Msg["topic"])
	stop()
}

func TestLimitsAndConfig(t *testing.T) {
	b := newBench(t, nil, nil, 0)
	for i := range maxTopics {
		b.give(time.Duration(i).String(), 1.0)
	}
	assert.Error(t, b.n.Receive(t.Context(), registry.Msg{"topic": "more"}, b.rec))
	for _, bad := range []map[string]any{{"timeout": 0.0}, {"timeout": 1e10}, {"repeat": -1.0}, {"repeat": 0.5}} {
		assert.Error(t, (&Node{}).SetConfig(bad), "%v", bad)
	}
}
