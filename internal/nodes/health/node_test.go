package health

import (
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/GrimbiXcode/Go-RED/internal/nodes/nodetest"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

var noon = time.Date(2026, 1, 31, 12, 0, 0, 0, time.UTC)

func open(t *testing.T, config map[string]any, store registry.ContextStore, clock *time.Time) *Node {
	t.Helper()
	n := &Node{now: func() time.Time { return *clock }}
	require.NoError(t, n.SetConfig(config))
	require.NoError(t, n.Open(nodetest.Runtime(&nodetest.Recorder{}, registry.RuntimeOptions{FlowID: "f", NodeID: "n", NodeContext: store})))
	t.Cleanup(func() { _ = n.Close() })
	return n
}

func give(t *testing.T, n *Node, msg registry.Msg) []registry.Msg {
	t.Helper()
	rec, err := nodetest.Run(t.Context(), n, msg)
	require.NoError(t, err)
	return rec.Port(0)
}

func TestChecks(t *testing.T) {
	clock := noon
	n := open(t, map[string]any{"title": "Meters", "value": map[string]any{"type": "msg", "value": "watchdog.missing"}, "meaning": "fault", "text": "{{payload}}"}, nil, &clock)
	require.Equal(t, []Report{{FlowID: "f", NodeID: "n", Name: "Meters", Critical: true}}, Reports())

	missing := func(topic string, yes bool) registry.Msg {
		return registry.Msg{"topic": topic, "payload": "nothing from " + topic, "watchdog": map[string]any{"missing": yes}}
	}
	sent := give(t, n, missing("a", true))
	fault := map[string]any{"topic": "a", "text": "nothing from a", "since": "2026-01-31T12:00:00.000Z"}
	assert.Equal(t, []registry.Msg{{"topic": "Meters", "payload": false, "health": map[string]any{"healthy": false, "name": "Meters", "faults": []any{fault}}}}, sent)
	clock = noon.Add(time.Minute)
	assert.Empty(t, give(t, n, missing("b", true)), "still a fault")
	assert.Empty(t, give(t, n, missing("a", false)), "b is missing")
	assert.Equal(t, []Fault{{"b", "nothing from b", clock}}, Reports()[0].Faults)
	sent = give(t, n, missing("b", false))
	require.Len(t, sent, 1)
	assert.Equal(t, true, sent[0]["payload"])

	give(t, n, missing("c", true))
	assert.Len(t, give(t, n, registry.Msg{"topic": "c", "reset": true}), 1, "healthy again")
	require.NoError(t, n.Close())
	assert.Empty(t, Reports())
	give(t, n, missing("late", true))
	assert.Empty(t, Reports(), "a closed node does not come back")
}

func TestValues(t *testing.T) {
	clock := noon
	n := open(t, nil, nil, &clock)
	for _, v := range []any{true, "true", 1.0, 1, "1"} {
		give(t, n, registry.Msg{"payload": v})
		assert.Empty(t, Reports()[0].Faults, "%v", v)
	}
	for _, v := range []any{false, "false", 0.0, "0"} {
		give(t, n, registry.Msg{"payload": v})
		assert.Equal(t, []Fault{{"", "fault", clock}}, Reports()[0].Faults, "%v", v)
	}
	for _, v := range []any{nil, "ok", 2.0, map[string]any{}} {
		_, err := nodetest.Run(t.Context(), n, registry.Msg{"payload": v})
		assert.Error(t, err, "%v", v)
	}
	n = open(t, map[string]any{"text": "{{payload}}{{long}}"}, nil, &clock)
	give(t, n, registry.Msg{"payload": false, "long": strings.Repeat("ü", 1000)})
	assert.Len(t, []rune(n.faults()[0].Text), maxText)
	for i := range maxTopics + 1 {
		_, err := nodetest.Run(t.Context(), n, registry.Msg{"payload": true, "topic": "t" + strconv.Itoa(i)})
		assert.Equal(t, i >= maxTopics-1, err != nil)
	}
	for _, bad := range []map[string]any{{"meaning": "x"}, {"timeout": -1.0}, {"timeout": 0.01}} {
		assert.Error(t, (&Node{}).SetConfig(bad), "%v", bad)
	}
}

func TestSilence(t *testing.T) {
	clock := noon
	n := open(t, map[string]any{"timeout": 60.0}, nil, &clock)
	expire := func(after time.Duration) []registry.Msg {
		n.mu.Lock()
		defer n.mu.Unlock()
		clock = noon.Add(after)
		send, _ := n.expire(clock)
		return send
	}
	assert.Empty(t, expire(59*time.Second))
	assert.Len(t, expire(time.Minute), 1, "nothing ever came")
	assert.Equal(t, "no message for more than 1 min", n.faults()[0].Text)
	assert.Len(t, give(t, n, registry.Msg{"topic": "a", "payload": true}), 1)
	assert.Len(t, expire(2*time.Minute), 1)
	assert.Empty(t, expire(3*time.Minute))
	assert.Equal(t, noon.Add(2*time.Minute), n.faults()[0].Since)
}

func TestPendingAndKept(t *testing.T) {
	clock, store := noon, registry.NewMemoryContext()
	config := map[string]any{"pending": true}
	n := open(t, config, store, &clock)
	assert.Equal(t, "no message yet", n.faults()[0].Text)
	assert.Len(t, give(t, n, registry.Msg{"topic": "a", "payload": true}), 1)
	give(t, n, registry.Msg{"topic": "b", "payload": false})
	require.NoError(t, n.Close())

	n = open(t, config, store, &clock)
	assert.Equal(t, []Fault{{"b", "fault", noon}}, n.faults(), "what a watchdog said once still holds")
	assert.Len(t, give(t, n, registry.Msg{"topic": "b", "payload": true}), 1)
}

func TestRuns(t *testing.T) {
	n, rec := &Node{}, &nodetest.Recorder{}
	require.NoError(t, n.SetConfig(map[string]any{"timeout": 0.1}))
	rt := nodetest.Runtime(rec, registry.RuntimeOptions{})
	require.NoError(t, n.Open(rt))
	t.Cleanup(func() { _ = n.Close() })
	stop := nodetest.Start(t, n, rt, rec)
	assert.Equal(t, false, rec.WaitFor(t, 1, 5*time.Second)[0].Msg["payload"])
	stop()
}
