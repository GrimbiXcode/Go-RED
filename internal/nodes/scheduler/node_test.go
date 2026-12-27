package scheduler

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/GrimbiXcode/Go-RED/internal/nodes/nodetest"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/workcalendar"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

type (
	list = []any
	obj  = map[string]any
)

var zurich, _ = time.LoadLocation("Europe/Zurich")

func at(s string) time.Time {
	t, err := time.ParseInLocation("2006-01-02 15:04", s, zurich)
	if err != nil {
		panic(err)
	}
	return t
}

func calendar(t *testing.T) *workcalendar.Node {
	c := &workcalendar.Node{}
	require.NoError(t, c.SetConfig(obj{"zone": "Europe/Zurich",
		"holidays": list{obj{"name": "x", "day": "2027-01-06"}},
		"shifts": list{obj{"name": "early", "from": "06:00", "to": "14:00"}, obj{"name": "late", "from": "14:00", "to": "22:00"},
			obj{"name": "guard", "days": "*", "from": "22:00", "to": "06:00", "holidays": true}}}))
	return c
}

// run lets the node run from one time to another, with a clock that jumps
// to where the node waits for, and returns what it sent as "port time".
func run(t *testing.T, store registry.ContextStore, from, to string, config obj) (sent []string, messages []registry.Msg, status string) {
	t.Helper()
	clock, end := at(from), at(to)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	n := &Node{now: func() time.Time { return clock }}
	n.after = func(d time.Duration) <-chan time.Time {
		if clock = clock.Add(d); clock.After(end) {
			cancel()
			return nil
		}
		c := make(chan time.Time, 1)
		c <- clock
		return c
	}
	require.NoError(t, n.SetConfig(config))
	c := calendar(t)
	rec := &nodetest.Recorder{}
	rt := nodetest.Runtime(rec, registry.RuntimeOptions{NodeContext: store,
		GetNode: func(id string) (registry.Node, bool) { return c, id == "c" },
		Status:  func(s registry.Status) { status = s.Text }})
	require.NoError(t, n.Start(registry.WithRuntime(ctx, rt), rec))
	for _, s := range rec.All() {
		planned := time.UnixMilli(int64(s.Msg["schedule"].(obj)["time"].(float64))).In(zurich)
		line := string(rune('0'+s.Port)) + " " + planned.Format("02 15:04")
		if s.Msg["schedule"].(obj)["missed"].(bool) {
			line += " missed"
		}
		sent, messages = append(sent, line), append(messages, s.Msg)
	}
	return sent, messages, status
}

func TestTimesAndCron(t *testing.T) {
	sent, messages, status := run(t, nil, "2027-01-04 05:00", "2027-01-08 05:00", obj{"zone": "Europe/Zurich", "plan": list{
		obj{"name": "report", "at": "06:00", "days": "1,3", "payload": obj{"type": "str", "value": "go"}},
		obj{"name": "noon", "when": "cron", "crontab": "0 12 6 * *", "payload": obj{"type": "jsonata", "value": "schedule.name & topic"}},
	}})
	assert.Equal(t, []string{"0 04 06:00", "0 06 06:00", "1 06 12:00"}, sent)
	assert.Equal(t, registry.Msg{"topic": "report", "payload": "go", "schedule": obj{"name": "report", "missed": false,
		"time": float64(at("2027-01-04 06:00").UnixMilli()), "next": float64(at("2027-01-06 06:00").UnixMilli())}}, messages[0])
	assert.Equal(t, "noonnoon", messages[2]["payload"])
	assert.Equal(t, "report 2027-01-11 06:00", status)
}

func TestDaysOfWork(t *testing.T) {
	plan := func(on string) obj {
		return obj{"calendar": "c", "plan": list{obj{"on": on, "when": "cron", "crontab": "0 */12 * * *"}}}
	}
	sent, _, _ := run(t, nil, "2027-01-05 13:00", "2027-01-10 13:00", plan("workdays"))
	assert.Equal(t, []string{"0 07 00:00", "0 07 12:00", "0 08 00:00", "0 08 12:00"}, sent)
	sent, _, _ = run(t, nil, "2027-01-05 13:00", "2027-01-09 13:00", plan("free"))
	assert.Equal(t, []string{"0 06 00:00", "0 06 12:00", "0 09 00:00", "0 09 12:00"}, sent)
}

func TestShifts(t *testing.T) {
	sent, messages, _ := run(t, nil, "2027-01-05 13:00", "2027-01-07 07:00", obj{"calendar": "c", "plan": list{
		obj{"when": "shiftStart"},
		obj{"when": "shiftEnd", "offset": -15.0, "shift": "late"},
		obj{"when": "shiftEnd", "offset": 10.0, "on": "free"},
	}})
	assert.Equal(t, []string{"0 05 14:00", "1 05 21:45", "0 05 22:00", "0 06 22:00", "0 07 06:00", "2 07 06:10"}, sent)
	assert.Equal(t, "late", messages[0]["shift"].(obj)["name"])
	assert.Equal(t, "late", messages[1]["shift"].(obj)["name"])
	assert.Equal(t, "guard", messages[5]["shift"].(obj)["name"], "the one that ended")
	assert.Equal(t, "2027-01-06", messages[5]["shift"].(obj)["day"])
}

func TestMissed(t *testing.T) {
	plan := func(missed float64) obj {
		return obj{"zone": "Europe/Zurich", "missed": missed, "plan": list{obj{"at": "06:00"}, obj{"at": "23:00"}}}
	}
	store := registry.NewMemoryContext()
	sent, _, _ := run(t, store, "2027-01-04 05:00", "2027-01-04 08:00", plan(86400))
	assert.Equal(t, []string{"0 04 06:00"}, sent, "nothing was missed before the first start")
	sent, _, _ = run(t, store, "2027-01-04 09:00", "2027-01-04 10:00", plan(86400))
	assert.Empty(t, sent)
	sent, _, _ = run(t, store, "2027-01-07 07:00", "2027-01-07 08:00", plan(3*3600))
	assert.Equal(t, []string{"0 07 06:00 missed"}, sent, "the other one is too old")
	sent, _, _ = run(t, store, "2027-01-09 07:00", "2027-01-09 08:00", plan(0))
	assert.Empty(t, sent)
}

func TestTheClockIsSet(t *testing.T) {
	clock := at("2027-01-04 05:00")
	ctx, cancel := context.WithCancel(context.Background())
	jumps := []string{"2027-01-04 07:00", "2027-01-03 05:59", "2027-01-03 06:00"}
	n := &Node{now: func() time.Time { return clock }}
	n.after = func(time.Duration) <-chan time.Time {
		if len(jumps) == 0 {
			cancel()
			return nil
		}
		clock, jumps = at(jumps[0]), jumps[1:]
		c := make(chan time.Time, 1)
		c <- clock
		return c
	}
	require.NoError(t, n.SetConfig(obj{"zone": "Europe/Zurich", "plan": list{obj{"at": "06:00"}}}))
	rec := &nodetest.Recorder{}
	require.NoError(t, n.Start(registry.WithRuntime(ctx, nodetest.Runtime(rec, registry.RuntimeOptions{})), rec))
	require.Equal(t, 1, rec.Len(), "an hour late is left out, and after the clock went back it is planned anew")
	assert.Equal(t, float64(at("2027-01-03 06:00").UnixMilli()), rec.Last()["schedule"].(obj)["time"])
}

func TestStartNeedsTheCalendar(t *testing.T) {
	c := calendar(t)
	ctx := nodetest.Context(nodetest.Nodes(map[string]registry.Node{"c": c}))
	for want, config := range map[string]obj{
		"does not exist":  {"calendar": "d", "plan": list{obj{}}},
		`no shift "Früh"`: {"calendar": "c", "plan": list{obj{"when": "shiftStart", "shift": "Früh"}}},
	} {
		n := &Node{now: time.Now, after: time.After}
		require.NoError(t, n.SetConfig(config))
		assert.ErrorContains(t, n.Start(ctx, &nodetest.Recorder{}), want)
	}
}

func TestNever(t *testing.T) {
	_, _, status := run(t, nil, "2027-01-04 05:00", "2027-01-04 06:00", obj{"plan": list{obj{"when": "cron", "crontab": "0 0 30 2 *"}}})
	assert.Equal(t, "nothing planned", status)
}

func TestMistakes(t *testing.T) {
	plan := func(o obj) obj { return obj{"plan": list{o}} }
	for want, config := range map[string]obj{
		"plan is empty": {}, "not a time zone": {"zone": "x"}, "cannot be negative": {"missed": -1.0},
		"row 1: \"x\" is not a time": plan(obj{"at": "x"}), "not weekdays": plan(obj{"days": "x"}), "cron": plan(obj{"when": "cron"}),
		"shifts need": plan(obj{"when": "shiftEnd"}), "days of work and free days need": plan(obj{"on": "free"}),
		"for when": plan(obj{"when": "x"}), "for on": plan(obj{"on": "x"}), "the payload": plan(obj{"payload": obj{"type": "num", "value": "x"}}),
		"a day earlier": {"calendar": "c", "plan": list{obj{"when": "shiftEnd", "offset": 2000.0}}},
	} {
		assert.ErrorContains(t, (&Node{}).SetConfig(config), want)
	}
}
