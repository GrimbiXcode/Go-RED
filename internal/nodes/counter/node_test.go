package counter

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/GrimbiXcode/Go-RED/internal/nodes/nodetest"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

var start = time.Date(2026, 1, 31, 12, 0, 0, 0, time.UTC)

func open(t *testing.T, config map[string]any, store registry.ContextStore) (*Node, *registry.NodeRuntime) {
	t.Helper()
	n := &Node{now: func() time.Time { return start }}
	require.NoError(t, n.SetConfig(config))
	rt := nodetest.Runtime(&nodetest.Recorder{}, registry.RuntimeOptions{FlowID: "f", NodeID: "n", NodeContext: store})
	require.NoError(t, n.Open(rt))
	return n, rt
}

// feed gives the readings one minute apart and returns, for each, the
// consumption, or the event of a reading that did not count.
func feed(t *testing.T, n *Node, rt *registry.NodeRuntime, readings ...any) (got []any, total any) {
	t.Helper()
	for i, r := range readings {
		rec, err := nodetest.Run(nodetest.Context(rt), n, registry.Msg{"payload": r, "timestamp": float64(start.Add(time.Duration(i) * time.Minute).UnixMilli())})
		require.NoError(t, err)
		require.Equal(t, 1, rec.Len())
		s := rec.All()[0]
		info := s.Msg["counter"].(map[string]any)
		total = info["total"]
		if s.Port == outOther {
			assert.Equal(t, r, s.Msg["payload"], "a reading that does not count is passed on")
			got = append(got, info["event"])
			continue
		}
		assert.Equal(t, info["delta"], s.Msg["payload"])
		got = append(got, s.Msg["payload"])
		if info["event"] != "" {
			got = append(got, info["event"])
		}
	}
	return got, total
}

func TestReadings(t *testing.T) {
	for _, tt := range []struct {
		name     string
		config   map[string]any
		readings []any
		want     []any
		total    float64
	}{
		{"counts", nil, []any{100.0, 101.5, 101.5, "110"}, []any{"first", 1.5, 0.0, 8.5}, 10},
		{"no floating point dust", nil, []any{1234.5, 1234.6, 1234.7}, []any{"first", 0.1, 0.1}, 0.2},
		{"factor", map[string]any{"factor": 0.001}, []any{1000.0, 1250.0}, []any{"first", 0.25}, 0.25},
		{"a wrong 0 in between", nil, []any{12345.0, 0.0, 12347.0}, []any{"first", "lower", 2.0}, 2},
		{"reset", nil, []any{500.0, 3.0, 5.0, 6.0}, []any{"first", "lower", 2.0, "reset", 1.0}, 3},
		{"reset from 0", map[string]any{"afterReset": "zero"}, []any{500.0, 3.0, 5.0, 6.0}, []any{"first", "lower", 5.0, "reset", 1.0}, 6},
		{"counts down", nil, []any{9.0, 8.0, 7.0, 6.0}, []any{"first", "lower", "lower", "lower"}, 0},
		{"overflow", map[string]any{"size": 65536.0}, []any{65530.0, 4.0, 5.0}, []any{"first", 10.0, "overflow", 1.0}, 11},
		{"rather a reset than an overflow", map[string]any{"size": 65536.0}, []any{40000.0, 0.0, 5.0}, []any{"first", "lower", 5.0, "reset"}, 5},
		{"a fast meter with a known limit", map[string]any{"size": 1000.0, "perHour": 500.0}, []any{700.0, 100.0}, []any{"first", 400.0, "overflow"}, 400},
		{"more than possible", map[string]any{"perHour": 10.0}, []any{100.0, 900.0, 101.0, 102.0}, []any{"first", "jump", 1.0, 1.0}, 2},
		{"replaced by a higher one", map[string]any{"perHour": 10.0}, []any{100.0, 900.0, 901.0}, []any{"first", "jump", 1.0, "reset"}, 1},
		{"the limit is after the factor", map[string]any{"perHour": 10.0, "factor": 0.001}, []any{0.0, 9000.0, 20000.0}, []any{"first", 9.0, "jump"}, 9},
		{"negative meters", nil, []any{-5.0, -3.0}, []any{"first", 2.0}, 2},
	} {
		t.Run(tt.name, func(t *testing.T) {
			n, rt := open(t, tt.config, nil)
			got, total := feed(t, n, rt, tt.readings...)
			assert.Equal(t, tt.want, got)
			assert.Equal(t, tt.total, total)
		})
	}
}

func TestMessage(t *testing.T) {
	n, rt := open(t, nil, nil)
	for i, at := range []any{"2026-01-31T12:00:00Z", "2026-01-31T12:15:00Z"} {
		rec, err := nodetest.Run(nodetest.Context(rt), n, registry.Msg{"payload": 100 + 2.5*float64(i), "topic": "hall", "timestamp": at, "x": 1})
		require.NoError(t, err)
		if i == 1 {
			assert.Equal(t, registry.Msg{"payload": 2.5, "topic": "hall", "timestamp": at, "x": 1, "counter": map[string]any{
				"event": "", "reading": 102.5, "previous": 100.0, "delta": 2.5, "total": 2.5, "seconds": 900.0, "perHour": 10.0,
			}}, rec.Last())
		}
	}
	// Without a timestamp it is now, and no time has passed.
	for range 2 {
		rec, err := nodetest.Run(nodetest.Context(rt), n, registry.Msg{"payload": 5.0, "topic": "other"})
		require.NoError(t, err)
		assert.NotContains(t, rec.Last()["counter"], "perHour")
	}
	for _, bad := range []registry.Msg{{"payload": "x"}, {"payload": nil}, {"payload": true}, {"payload": 1.0, "timestamp": "soon"}} {
		_, err := nodetest.Run(nodetest.Context(rt), n, bad)
		assert.Error(t, err)
	}
	assert.Len(t, n.meters, 2)
}

func TestStateIsKept(t *testing.T) {
	store := registry.NewMemoryContext()
	n, rt := open(t, nil, store)
	feed(t, n, rt, 100.0, 105.0, 0.0)

	n, rt = open(t, nil, store)
	got, total := feed(t, n, rt, 107.0)
	assert.Equal(t, []any{2.0}, got)
	assert.Equal(t, 7.0, total)

	_, err := nodetest.Run(nodetest.Context(rt), n, registry.Msg{"reset": true, "topic": "another"})
	require.NoError(t, err)
	assert.Len(t, store.Keys(), 1)
	rec, err := nodetest.Run(nodetest.Context(rt), n, registry.Msg{"reset": true})
	require.NoError(t, err)
	assert.Zero(t, rec.Len())
	assert.Empty(t, store.Keys())
	got, _ = feed(t, n, rt, 110.0)
	assert.Equal(t, []any{"first"}, got)
}

func TestLimits(t *testing.T) {
	n, rt := open(t, map[string]any{"size": 100.0}, nil)
	for _, v := range []float64{100, 101, -1} {
		_, err := nodetest.Run(nodetest.Context(rt), n, registry.Msg{"payload": v})
		assert.ErrorContains(t, err, "starts over at 100")
	}
	n, rt = open(t, nil, nil)
	for i := range maxTopics + 1 {
		_, err := nodetest.Run(nodetest.Context(rt), n, registry.Msg{"payload": 1.0, "topic": time.Duration(i).String()})
		assert.Equal(t, i == maxTopics, err != nil)
	}
	for _, bad := range []map[string]any{{"factor": 0.0}, {"factor": -1.0}, {"size": "x"}, {"perHour": -1.0}, {"afterReset": "x"}} {
		assert.Error(t, (&Node{}).SetConfig(bad), "%v", bad)
	}
}
