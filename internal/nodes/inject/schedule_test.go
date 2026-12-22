package inject

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

// fakeClock is a Clock that only moves when the test advances it.
type fakeClock struct {
	mu      sync.Mutex
	now     time.Time
	timers  []*fakeTimer
	changed chan struct{}
}

type fakeTimer struct {
	at time.Time
	c  chan time.Time
}

func newFakeClock(now time.Time) *fakeClock {
	return &fakeClock{now: now, changed: make(chan struct{}, 100)}
}

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *fakeClock) After(d time.Duration) (<-chan time.Time, func()) {
	c.mu.Lock()
	defer c.mu.Unlock()
	t := &fakeTimer{at: c.now.Add(d), c: make(chan time.Time, 1)}
	c.timers = append(c.timers, t)
	c.changed <- struct{}{}
	return t.c, func() {
		c.mu.Lock()
		defer c.mu.Unlock()
		for i, other := range c.timers {
			if other == t {
				c.timers = append(c.timers[:i], c.timers[i+1:]...)
				return
			}
		}
	}
}

// waitTimer blocks until the node armed a timer and returns its deadline.
func (c *fakeClock) waitTimer(t *testing.T) time.Time {
	t.Helper()
	select {
	case <-c.changed:
	case <-time.After(2 * time.Second):
		t.Fatal("the node armed no timer")
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	require.NotEmpty(t, c.timers)
	return c.timers[len(c.timers)-1].at
}

// advanceTo moves the clock and fires every timer that is due.
func (c *fakeClock) advanceTo(at time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = at
	kept := c.timers[:0]
	for _, t := range c.timers {
		if !t.at.After(at) {
			t.c <- at
			continue
		}
		kept = append(kept, t)
	}
	c.timers = kept
}

func startScheduled(t *testing.T, config map[string]any, clock *fakeClock) (chanOutput, context.CancelFunc) {
	t.Helper()
	node := NewInjectNode()
	node.clock = clock
	require.NoError(t, node.SetConfig(config))
	out := make(chanOutput, 10)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = node.Start(ctx, out)
	}()
	t.Cleanup(func() {
		cancel()
		<-done
	})
	return out, cancel
}

func receive(t *testing.T, out chanOutput) registry.Msg {
	t.Helper()
	select {
	case msg := <-out:
		return msg
	case <-time.After(2 * time.Second):
		t.Fatal("no message injected")
		return nil
	}
}

// Tuesday 2026-12-08 10:15:30 local time.
var scheduleBase = time.Date(2026, 12, 8, 10, 15, 30, 0, time.Local)

func TestScheduleAtTimeOnWeekdays(t *testing.T) {
	clock := newFakeClock(scheduleBase)
	out, _ := startScheduled(t, map[string]any{"repeat": "time", "at": "08:30", "days": "1,3,5",
		"payload": map[string]any{"payload": "wake"}}, clock)

	want := []time.Time{
		time.Date(2026, 12, 9, 8, 30, 0, 0, time.Local),  // Wednesday
		time.Date(2026, 12, 11, 8, 30, 0, 0, time.Local), // Friday
		time.Date(2026, 12, 14, 8, 30, 0, 0, time.Local), // Monday
	}
	for _, at := range want {
		assert.Equal(t, at, clock.waitTimer(t))
		clock.advanceTo(at)
		assert.Equal(t, "wake", receive(t, out)["payload"])
	}
}

func TestScheduleIntervalBetweenTimes(t *testing.T) {
	clock := newFakeClock(time.Date(2026, 12, 8, 16, 50, 0, 0, time.Local))
	out, _ := startScheduled(t, map[string]any{"repeat": "between", "betweenEvery": 20.0,
		"betweenStart": 9.0, "betweenEnd": 17.0, "days": "1-5"}, clock)

	for _, at := range []time.Time{
		time.Date(2026, 12, 9, 9, 0, 0, 0, time.Local), // 17:00 is the end, next day 9:00
		time.Date(2026, 12, 9, 9, 20, 0, 0, time.Local),
		time.Date(2026, 12, 9, 9, 40, 0, 0, time.Local),
	} {
		assert.Equal(t, at, clock.waitTimer(t))
		clock.advanceTo(at)
		receive(t, out)
	}
}

func TestScheduleCron(t *testing.T) {
	clock := newFakeClock(scheduleBase)
	out, _ := startScheduled(t, map[string]any{"repeat": "cron", "crontab": "*/15 * * * * *"}, clock)
	for _, at := range []time.Time{
		scheduleBase.Add(15 * time.Second),
		scheduleBase.Add(30 * time.Second),
	} {
		assert.Equal(t, at, clock.waitTimer(t))
		clock.advanceTo(at)
		receive(t, out)
	}
}

func TestScheduleIntervalUsesClock(t *testing.T) {
	clock := newFakeClock(scheduleBase)
	out, _ := startScheduled(t, map[string]any{"interval": 60000.0}, clock)
	at := clock.waitTimer(t)
	assert.Equal(t, scheduleBase.Add(time.Minute), at)
	clock.advanceTo(at)
	receive(t, out)
	assert.Equal(t, at.Add(time.Minute), clock.waitTimer(t))
}

func TestScheduleOnceDelay(t *testing.T) {
	clock := newFakeClock(scheduleBase)
	out, _ := startScheduled(t, map[string]any{"injectOnce": true, "onceDelay": 2000.0, "repeat": "none"}, clock)
	at := clock.waitTimer(t)
	assert.Equal(t, scheduleBase.Add(2*time.Second), at)
	select {
	case <-out:
		t.Fatal("injected before the delay")
	default:
	}
	clock.advanceTo(at)
	receive(t, out)
}

func TestScheduleConfigErrors(t *testing.T) {
	for name, cfg := range map[string]map[string]any{
		"bad repeat":    {"repeat": "sometimes"},
		"bad time":      {"repeat": "time", "at": "25:00"},
		"bad days":      {"repeat": "time", "at": "10:00", "days": "mon"},
		"bad every":     {"repeat": "between", "betweenEvery": 0.0},
		"bad hours":     {"repeat": "between", "betweenEvery": 5.0, "betweenStart": 25.0},
		"bad cron":      {"repeat": "cron", "crontab": "every minute"},
		"negative once": {"onceDelay": -1.0},
	} {
		assert.Error(t, NewInjectNode().SetConfig(cfg), name)
	}
}

func TestCronExpression(t *testing.T) {
	cases := []struct {
		cfg  InjectConfig
		want string
	}{
		{InjectConfig{Repeat: RepeatTime, At: "8:05", Days: "*"}, "5 8 * * *"},
		{InjectConfig{Repeat: RepeatTime, At: "23:59", Days: "1-5"}, "59 23 * * 1-5"},
		{InjectConfig{Repeat: RepeatBetween, BetweenEvery: 10, BetweenStart: 9, BetweenEnd: 17, Days: "*"}, "*/10 9-16 * * *"},
		{InjectConfig{Repeat: RepeatBetween, BetweenEvery: 10, BetweenStart: 9, BetweenEnd: 10}, "*/10 9 * * *"},
		{InjectConfig{Repeat: RepeatBetween, BetweenEvery: 10, BetweenStart: 9, BetweenEnd: 9}, "*/10 9 * * *"},
		{InjectConfig{Repeat: RepeatBetween, BetweenEvery: 30, BetweenStart: 22, BetweenEnd: 0}, "*/30 22-23 * * *"},
		{InjectConfig{Repeat: RepeatBetween, BetweenEvery: 30, BetweenStart: 22, BetweenEnd: 6}, "*/30 22-23,0-5 * * *"},
		{InjectConfig{Repeat: RepeatCron, Crontab: " 0 * * * * "}, "0 * * * *"},
		{InjectConfig{Repeat: RepeatInterval}, ""},
	}
	for _, tc := range cases {
		got, err := tc.cfg.CronExpression()
		require.NoError(t, err)
		assert.Equal(t, tc.want, got)
	}
}
