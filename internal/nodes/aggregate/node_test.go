package aggregate

import (
	"context"
	"math"
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/GrimbiXcode/Go-RED/internal/nodes/nodetest"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

var noon = time.Date(2026, 1, 31, 12, 0, 0, 0, time.UTC)

// bench is a node whose clock the test moves.
type bench struct {
	t    *testing.T
	n    *Node
	rec  *nodetest.Recorder
	ctx  context.Context
	stop func()
	time time.Time
}

func newBench(t *testing.T, config map[string]any, store registry.ContextStore) *bench {
	t.Helper()
	b := &bench{t: t, rec: &nodetest.Recorder{}, time: noon}
	b.n = &Node{location: time.UTC, now: func() time.Time { return b.time }}
	require.NoError(t, b.n.SetConfig(config))
	rt := nodetest.Runtime(b.rec, registry.RuntimeOptions{FlowID: "f", NodeID: "n", NodeContext: store})
	require.NoError(t, b.n.Open(rt))
	b.stop = nodetest.Start(t, b.n, rt, b.rec)
	b.ctx = nodetest.Context(rt)
	return b
}

func (b *bench) give(msg registry.Msg) error { return b.n.Receive(b.ctx, msg, b.rec) }

// at gives a value that was measured so long after noon; the clock is there.
func (b *bench) at(after time.Duration, v any) {
	b.t.Helper()
	b.clock(after)
	require.NoError(b.t, b.give(registry.Msg{"payload": v, "timestamp": float64(noon.Add(after).UnixMilli())}))
}

func (b *bench) clock(after time.Duration) {
	b.n.mu.Lock()
	b.time = noon.Add(after)
	b.n.mu.Unlock()
}

func (b *bench) poke() {
	select {
	case b.n.wake <- struct{}{}:
	default:
	}
}

func (b *bench) payloads() []any {
	out := []any{}
	for _, m := range b.rec.Port(0) {
		out = append(out, m["payload"])
	}
	return out
}

func TestResults(t *testing.T) {
	values := []any{4.0, "1", 3.0, 2.0, 10.0}
	for result, want := range map[string]any{
		"avg": 4.0, "min": 1.0, "max": 10.0, "sum": 20.0, "count": 5.0, "first": 4.0, "last": 10.0, "range": 9.0,
		"stddev": math.Sqrt(12.5), "median": 3.0, "percentile": 7.6,
	} {
		b := newBench(t, map[string]any{"window": "count", "count": 5.0, "result": result, "percentile": 90.0}, nil)
		for _, v := range values {
			b.at(0, v)
		}
		require.Len(t, b.payloads(), 1, result)
		assert.InDelta(t, want, b.payloads()[0], 1e-12, result)
		assert.Zero(t, b.n.held)
	}

	b := newBench(t, map[string]any{"window": "count", "count": 2.0, "result": "all"}, nil)
	b.at(0, 1.0)
	b.at(0, 3.0)
	assert.Equal(t, map[string]any{"avg": 2.0, "min": 1.0, "max": 3.0, "sum": 4.0, "count": 2.0, "first": 1.0, "last": 3.0, "stddev": math.Sqrt2}, b.payloads()[0])

	// Small values are not lost beside a large one.
	b = newBench(t, map[string]any{"window": "count", "count": 1002.0, "result": "sum"}, nil)
	b.at(0, 1e16)
	for range 1000 {
		b.at(0, 1.0)
	}
	b.at(0, -1e16)
	assert.Equal(t, []any{1000.0}, b.payloads())
}

func TestObjects(t *testing.T) {
	b := newBench(t, map[string]any{"window": "count", "count": 2.0, "result": "max"}, nil)
	b.at(0, map[string]any{"temp": 20.0, "volt": 230.0, "state": "on", "ok": true, "gone": nil})
	b.at(0, map[string]any{"temp": 21.0})
	assert.Equal(t, []any{map[string]any{"temp": 21.0, "volt": 230.0}}, b.payloads())

	b = newBench(t, map[string]any{"window": "count", "count": 1.0, "result": "all"}, nil)
	b.at(0, map[string]any{"temp": 20.0})
	assert.Equal(t, 20.0, b.payloads()[0].(map[string]any)["temp_avg"])
	assert.Equal(t, 1.0, b.payloads()[0].(map[string]any)["temp_count"])
}

func TestPeriods(t *testing.T) {
	b := newBench(t, map[string]any{"length": 900.0}, nil)
	b.at(time.Minute, 10.0)
	b.at(14*time.Minute, 20.0)
	assert.Empty(t, b.payloads())
	b.at(15*time.Minute, 100.0) // belongs to the next one
	require.Equal(t, []any{15.0}, b.payloads())
	msg := b.rec.Last()
	assert.Equal(t, float64(noon.UnixMilli()), msg["timestamp"])
	assert.Equal(t, map[string]any{"result": "avg", "count": 2, "start": "2026-01-31T12:00:00.000Z", "end": "2026-01-31T12:15:00.000Z"}, msg["aggregate"])

	// Late: its period was sent.
	assert.ErrorContains(t, b.give(registry.Msg{"payload": 1.0, "timestamp": float64(noon.UnixMilli())}), "late")
	assert.ErrorContains(t, b.give(registry.Msg{"payload": 1.0, "timestamp": float64(noon.Add(time.Hour).UnixMilli())}), "future")

	// Without another value the clock ends it, a little later.
	b.clock(30*time.Minute + time.Second)
	b.poke()
	time.Sleep(20 * time.Millisecond)
	assert.Len(t, b.payloads(), 1)
	b.clock(30*time.Minute + 2*time.Second)
	b.poke()
	b.rec.WaitFor(t, 2, 5*time.Second)
	assert.Equal(t, []any{15.0, 100.0}, b.payloads())
	assert.ErrorContains(t, b.give(registry.Msg{"payload": 1.0, "timestamp": float64(noon.Add(29 * time.Minute).UnixMilli())}), "late")

	// Nothing came: nothing is sent.
	b.clock(5 * time.Hour)
	b.poke()
	time.Sleep(20 * time.Millisecond)
	assert.Len(t, b.payloads(), 2)
}

// After an outage a queue hands over old values: they still make the
// periods they were measured in.
func TestOldValues(t *testing.T) {
	b := newBench(t, map[string]any{"length": 60.0, "result": "count"}, nil)
	b.clock(3 * time.Hour)
	for i := range 300 {
		require.NoError(t, b.give(registry.Msg{"payload": 1.0, "timestamp": float64(noon.Add(time.Duration(i) * time.Second).UnixMilli())}))
		b.poke()
	}
	assert.Equal(t, []any{60.0, 60.0, 60.0, 60.0}, b.payloads())
	b.clock(3*time.Hour + 2*time.Second)
	b.poke()
	b.rec.WaitFor(t, 5, 5*time.Second)
	assert.Equal(t, 60.0, b.payloads()[4])
}

func TestTopics(t *testing.T) {
	b := newBench(t, map[string]any{"window": "count", "count": 2.0, "result": "sum"}, nil)
	for i, topic := range []string{"a", "b", "a", "b"} {
		require.NoError(t, b.give(registry.Msg{"payload": float64(i), "topic": topic, "n": i}))
	}
	assert.Equal(t, []any{2.0, 4.0}, b.payloads())
	assert.Equal(t, "b", b.rec.Last()["topic"])
	assert.Equal(t, 3, b.rec.Last()["n"])

	require.NoError(t, b.give(registry.Msg{"payload": 100.0, "topic": "a"}))
	require.NoError(t, b.give(registry.Msg{"reset": true, "topic": "a"}))
	for range 2 {
		require.NoError(t, b.give(registry.Msg{"payload": 1.0, "topic": "a"}))
	}
	assert.Equal(t, 2.0, b.payloads()[2])

	for i := range maxTopics - 2 {
		require.NoError(t, b.give(registry.Msg{"payload": 1.0, "topic": strconv.Itoa(i)}))
	}
	assert.ErrorContains(t, b.give(registry.Msg{"payload": 1.0, "topic": "more"}), "topics")
}

func TestRolling(t *testing.T) {
	b := newBench(t, map[string]any{"window": "lastCount", "count": 3.0}, nil)
	for _, v := range []float64{1, 2, 3, 4, 8} {
		b.at(0, v)
	}
	assert.Equal(t, []any{1.0, 1.5, 2.0, 3.0, 5.0}, b.payloads())
	assert.Equal(t, 3, b.n.held)

	b = newBench(t, map[string]any{"window": "lastTime", "length": 60.0, "result": "max"}, nil)
	b.at(0, 9.0)
	b.at(30*time.Second, 5.0)
	b.at(60*time.Second, 3.0) // the first one is a minute old
	b.at(5*time.Minute, 1.0)
	assert.Equal(t, []any{9.0, 9.0, 5.0, 1.0}, b.payloads())
	assert.Equal(t, 1, b.n.held)
	assert.ErrorContains(t, b.give(registry.Msg{"payload": 1.0, "timestamp": float64(noon.UnixMilli())}), "older")
}

func TestStateIsKept(t *testing.T) {
	store := registry.NewMemoryContext()
	for _, result := range []string{"avg", "median"} {
		config := map[string]any{"length": 900.0, "result": result}
		b := newBench(t, config, store)
		b.at(time.Minute, 10.0)
		b.at(2*time.Minute, 30.0)
		b.stop()
		b = newBench(t, config, store)
		b.at(3*time.Minute, 20.0)
		b.at(16*time.Minute, 0.0)
		assert.Equal(t, []any{20.0}, b.payloads(), result)
		assert.Equal(t, 3, b.rec.Last()["aggregate"].(map[string]any)["count"])
		b.stop()
	}

	// A period that ended while the node was stopped is still sent.
	b := newBench(t, map[string]any{"length": 60.0, "result": "sum"}, store)
	b.at(0, 5.0)
	b.stop()
	b = newBench(t, map[string]any{"length": 60.0, "result": "sum"}, store)
	b.clock(time.Hour)
	b.poke()
	b.rec.WaitFor(t, 1, 5*time.Second)
	assert.Equal(t, []any{5.0}, b.payloads())
	b.stop()

	// Another window has no use for it.
	b = newBench(t, map[string]any{"length": 120.0, "result": "sum"}, store)
	assert.Empty(t, b.n.windows)
}

func TestSpan(t *testing.T) {
	berlin, err := time.LoadLocation("Europe/Berlin")
	require.NoError(t, err)
	const layout = "2006-01-02T15:04:05Z07:00"
	for _, tt := range []struct {
		at         string
		length     time.Duration
		start, end string
	}{
		{"2026-01-31T12:14:59+01:00", 15 * time.Minute, "2026-01-31T12:00:00+01:00", "2026-01-31T12:15:00+01:00"},
		{"2026-01-31T23:59:00+01:00", 7 * time.Minute, "2026-01-31T23:55:00+01:00", "2026-02-01T00:00:00+01:00"},
		{"2026-01-31T12:00:00+01:00", 24 * time.Hour, "2026-01-31T00:00:00+01:00", "2026-02-01T00:00:00+01:00"},
		// The clocks go forward: a day of 23 hours, a shift of 7.
		{"2026-03-29T12:00:00+02:00", 24 * time.Hour, "2026-03-29T00:00:00+01:00", "2026-03-30T00:00:00+02:00"},
		{"2026-03-29T04:00:00+02:00", 8 * time.Hour, "2026-03-29T00:00:00+01:00", "2026-03-29T08:00:00+02:00"},
		{"2026-03-29T03:10:00+02:00", time.Hour, "2026-03-29T03:00:00+02:00", "2026-03-29T04:00:00+02:00"},
		// And back: 2:30 comes twice, in two different hours.
		{"2026-10-25T02:30:00+02:00", time.Hour, "2026-10-25T02:00:00+02:00", "2026-10-25T02:00:00+01:00"},
		{"2026-10-25T02:30:00+01:00", time.Hour, "2026-10-25T02:00:00+01:00", "2026-10-25T03:00:00+01:00"},
		{"2026-10-25T23:30:00+01:00", 24 * time.Hour, "2026-10-25T00:00:00+02:00", "2026-10-26T00:00:00+01:00"},
	} {
		at, err := time.Parse(layout, tt.at)
		require.NoError(t, err)
		start, end := span(at.In(berlin), tt.length)
		assert.Equal(t, []string{tt.start, tt.end}, []string{start.Format(layout), end.Format(layout)}, "%s %s", tt.at, tt.length)
	}
	// Every moment of the days with a change is in its window, and the
	// windows follow each other without a gap.
	days := []time.Time{time.Date(2026, 3, 28, 12, 0, 0, 0, berlin), time.Date(2026, 10, 24, 12, 0, 0, 0, berlin)}
	for zone, dates := range map[string][]time.Time{
		"Africa/Cairo":   {time.Date(2026, 4, 23, 0, 0, 0, 0, time.UTC), time.Date(2026, 10, 29, 0, 0, 0, 0, time.UTC)}, // at midnight
		"America/Havana": {time.Date(2026, 3, 7, 12, 0, 0, 0, time.UTC), time.Date(2026, 10, 31, 12, 0, 0, 0, time.UTC)},
	} {
		loc, err := time.LoadLocation(zone)
		require.NoError(t, err)
		for _, d := range dates {
			days = append(days, d.In(loc))
		}
	}
	for _, day := range days {
		for _, length := range []time.Duration{15 * time.Minute, time.Hour, 2 * time.Hour, 6 * time.Hour, 24 * time.Hour} {
			var last time.Time
			for at := day; at.Before(day.Add(50 * time.Hour)); at = at.Add(5 * time.Minute) {
				start, end := span(at, length)
				require.False(t, at.Before(start) || !at.Before(end), "%s %s: %s to %s", at, length, start, end)
				if !last.IsZero() && !start.Equal(last) {
					_, before := span(at.Add(-5*time.Minute), length)
					require.True(t, before.Equal(start), "%s %s", at, length)
				}
				last = start
			}
		}
	}
}

func TestLimitsAndConfig(t *testing.T) {
	b := newBench(t, map[string]any{"window": "count", "count": 1e9, "result": "median"}, nil)
	b.n.held = maxValues
	assert.ErrorContains(t, b.give(registry.Msg{"payload": 1.0}), "every single value")
	for _, bad := range []any{nil, "x", true, []any{1.0}, map[string]any{}, map[string]any{"a": "b"}} {
		assert.Error(t, b.give(registry.Msg{"payload": bad}), "%v", bad)
	}
	assert.Error(t, b.give(registry.Msg{"payload": 1.0, "timestamp": "soon"}))
	for _, bad := range []map[string]any{{"window": "x"}, {"result": "x"}, {"length": 0.0}, {"length": 1e6}, {"late": -1.0}, {"window": "count", "count": 0.0}, {"window": "lastCount", "count": 1e6}, {"percentile": 101.0}} {
		assert.Error(t, (&Node{}).SetConfig(bad), "%v", bad)
	}
}
