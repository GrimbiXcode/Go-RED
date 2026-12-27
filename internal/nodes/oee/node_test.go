package oee

import (
	"context"
	"testing"
	"testing/synctest"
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

type flow struct {
	t     *testing.T
	node  *Node
	rec   *nodetest.Recorder
	rt    *registry.NodeRuntime
	clock time.Time
}

func calendar(t *testing.T) registry.Node {
	t.Helper()
	c := &workcalendar.Node{}
	require.NoError(t, c.SetConfig(obj{"zone": "Europe/Zurich", "workdays": list{"mon", "tue", "wed", "thu", "fri"}, "shifts": list{
		obj{"name": "early", "from": "06:00", "to": "14:00"}, obj{"name": "late", "from": "14:00", "to": "22:00"},
	}}))
	return c
}

// run begins on Monday, 4 January 2027, at the hour of Zurich.
func run(t *testing.T, store registry.ContextStore, hour int, config obj) *flow {
	t.Helper()
	f := &flow{t: t, rec: &nodetest.Recorder{}, clock: time.Date(2027, 1, 4, hour-1, 0, 0, 0, time.UTC)}
	f.node = &Node{now: func() time.Time { return f.clock }}
	c := obj{"calendar": "c", "cycle": 10.0, "every": 60.0, "planned": list{"break"}}
	for k, v := range config {
		c[k] = v
	}
	require.NoError(t, f.node.SetConfig(c))
	cal := calendar(t)
	f.rt = nodetest.Runtime(f.rec, registry.RuntimeOptions{NodeContext: store, GetNode: func(id string) (registry.Node, bool) { return cal, id == "c" }})
	require.NoError(t, f.node.Open(f.rt))
	return f
}

func (f *flow) send(payload obj) {
	f.t.Helper()
	require.NoError(f.t, f.node.Receive(nodetest.Context(f.rt), registry.Msg{"topic": "press", "payload": payload}, f.rec))
}

// after goes on by some minutes and sends then.
func (f *flow) after(minutes int, payload obj) {
	f.t.Helper()
	f.clock = f.clock.Add(time.Duration(minutes) * time.Minute)
	f.send(payload)
}

// result is the last one that was sent now.
func (f *flow) result() obj {
	f.t.Helper()
	f.rec.Reset()
	f.node.tick(f.clock, true)
	require.NotZero(f.t, f.rec.Len())
	return f.rec.Last()["oee"].(obj)
}

func TestAShift(t *testing.T) {
	f := run(t, nil, 6, nil)
	f.send(obj{"running": true})
	f.after(60, obj{"good": 300.0, "bad": 0.0}) // 50 of 60 minutes
	f.after(60, obj{"running": 0.0})
	f.after(10, obj{"reason": "no material"}) // named later
	f.after(20, obj{"running": 12.5})
	f.after(60, obj{"running": false, "reason": "break"})
	f.after(30, obj{"running": true, "good": 60.0, "bad": 40.0})

	// Four hours, less the break: 3.5, of which 3 it ran.
	r := f.result()
	assert.Equal(t, 85.71, r["availability"])
	assert.Equal(t, 37.04, r["performance"]) // 400 pieces of 10 s in 3 hours
	assert.Equal(t, 90.0, r["quality"])
	assert.Equal(t, 28.57, r["oee"])
	assert.Equal(t, obj{"no material": 1800.0}, r["stops"])
	assert.Equal(t, obj{"break": 1800.0}, r["plannedStops"])
	assert.Equal(t, 12600.0, r["planned"])
	assert.Equal(t, 10800.0, r["running"])
	assert.Equal(t, "early", r["name"])
	assert.Equal(t, "2027-01-04", r["day"])
	assert.Equal(t, false, r["final"])

	// The rest of the shift it runs. The late shift begins with nothing.
	f.clock = f.clock.Add(4*time.Hour + 4*time.Second)
	f.rec.Reset()
	f.node.tick(f.clock, false)
	assert.Zero(t, f.rec.Len(), "messages can come late")
	f.clock = f.clock.Add(time.Second)
	f.node.tick(f.clock, false)
	require.Equal(t, 1, f.rec.Len())
	assert.Equal(t, portEnded, f.rec.All()[0].Port)
	msg := f.rec.Last()
	r = msg["oee"].(obj)
	assert.Equal(t, r["oee"], msg["payload"])
	assert.Equal(t, "press", msg["topic"])
	assert.Equal(t, true, r["final"])
	assert.Equal(t, 25200.0, r["running"])
	assert.Equal(t, r["start"].(float64)+8*3600*1000, r["end"])
	r = f.result()
	assert.Equal(t, "late", r["name"])
	assert.Equal(t, 5.0, r["running"])
	assert.Nil(t, r["quality"])
	assert.Equal(t, 0.0, r["oee"])
}

// Nights and weekends are no loss, and a message can end more than one shift.
func TestOutsideOfShifts(t *testing.T) {
	f := run(t, nil, 21, nil)
	f.send(obj{"running": false, "reason": "broken"})
	f.after(120, obj{"good": 5.0}) // 23:00
	require.Equal(t, 1, f.rec.Len())
	assert.Equal(t, 3600.0, f.rec.Last()["oee"].(obj)["stopped"])
	f.rec.Reset()
	f.node.tick(f.clock, true)
	assert.Zero(t, f.rec.Len(), "there is no shift")
	f.after(8*60, obj{"running": true}) // 7:00
	r := f.result()
	assert.Equal(t, 0.0, r["good"])
	assert.Equal(t, 3600.0, r["planned"])
	assert.Equal(t, obj{"broken": 3600.0}, r["stops"])
	f.rec.Reset()
	f.after(24*60, obj{"good": 1.0})
	assert.Equal(t, 2, f.rec.Len())
}

func TestADay(t *testing.T) {
	f := run(t, nil, 5, obj{"per": "day"})
	f.send(obj{"running": true, "good": 9.0})
	f.after(120, obj{"good": 6.0, "cycle": 60.0})
	f.after(0, obj{"good": 6.0})
	r := f.result()
	assert.Equal(t, "", r["name"])
	assert.Equal(t, 3600.0, r["planned"], "from 6:00 on")
	assert.Equal(t, 12.0, r["good"])
	assert.Equal(t, 20.0, r["performance"], "a new cycle counts for the pieces of its message")
	f.after(17*60, obj{"good": 0.0}) // midnight
	assert.Equal(t, 16*3600.0, f.rec.Last()["oee"].(obj)["planned"])

	f = run(t, nil, 13, obj{"per": "day", "calendar": ""})
	f.send(obj{"running": true})
	f.after(60, obj{"running": false})
	assert.Equal(t, 100.0, f.result()["availability"])
}

func TestReasonsAndCorrections(t *testing.T) {
	f := run(t, nil, 6, nil)
	f.send(obj{"running": false, "reason": "tool"})
	f.after(10, obj{"reason": "material"})
	f.after(10, obj{"running": false}) // the same again
	f.after(10, obj{"running": true, "reason": "ignored", "good": 10.0})
	f.after(10, obj{"running": false})
	f.after(10, obj{"good": -2.0, "bad": 2.0})
	r := f.result()
	assert.Equal(t, obj{"tool": 600.0, "material": 1200.0, "": 600.0}, r["stops"])
	assert.Equal(t, 80.0, r["quality"])
	assert.Equal(t, 16.67, r["performance"])
	f.send(obj{"good": -100.0})
	assert.Equal(t, 0.0, f.result()["good"])
}

func TestTimestampsAndReset(t *testing.T) {
	f := run(t, nil, 7, nil)
	at := func(minutes int, payload obj) {
		require.NoError(t, f.node.Receive(nodetest.Context(f.rt), registry.Msg{"timestamp": float64(f.clock.Add(time.Duration(minutes) * time.Minute).UnixMilli()), "payload": payload}, nil))
	}
	at(-60, obj{"running": true})
	at(-20, obj{"running": false})
	at(-30, obj{"good": 1.0}) // too late, but not lost
	at(60, obj{"running": true})
	r := f.result()
	assert.Equal(t, 66.67, r["availability"])
	assert.Equal(t, 1.0, r["good"])

	require.NoError(t, f.node.Receive(nodetest.Context(f.rt), registry.Msg{"reset": true}, nil))
	f.rec.Reset()
	f.node.tick(f.clock, true)
	assert.Zero(t, f.rec.Len())
}

func TestGoesOnAfterARestart(t *testing.T) {
	store := registry.NewMemoryContext()
	f := run(t, store, 6, nil)
	f.send(obj{"running": true, "good": 100.0})
	f = run(t, store, 8, nil)
	r := f.result()
	assert.Equal(t, 7200.0, r["running"])
	assert.Equal(t, 100.0, r["good"])
	// The shift ended meanwhile.
	f = run(t, store, 15, nil)
	f.rec.Reset()
	f.node.tick(f.clock, false)
	require.Equal(t, 1, f.rec.Len())
	assert.Equal(t, 8*3600.0, f.rec.Last()["oee"].(obj)["running"])
}

func TestStart(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		n := &Node{now: time.Now}
		require.NoError(t, n.SetConfig(obj{"per": "day", "cycle": 1.0, "every": 10.0}))
		rec := &nodetest.Recorder{}
		rt := nodetest.Runtime(rec, registry.RuntimeOptions{})
		require.NoError(t, n.Open(rt))
		ctx, cancel := context.WithCancel(nodetest.Context(rt))
		require.NoError(t, n.Receive(ctx, registry.Msg{"payload": obj{"running": true}}, rec))
		done := make(chan error, 1)
		go func() { done <- n.Start(ctx, rec) }()
		time.Sleep(35 * time.Second)
		synctest.Wait()
		assert.Equal(t, 3, rec.Len())
		cancel()
		require.NoError(t, <-done)
	})
}

func TestErrors(t *testing.T) {
	f := run(t, nil, 6, nil)
	for want, payload := range map[string]obj{
		"none of the values": {"x": 1.0}, "not true or false": {"running": "perhaps"}, "good is not a number": {"good": "x"}, "more than 0": {"cycle": 0.0},
	} {
		assert.ErrorContains(t, f.node.Receive(nodetest.Context(f.rt), registry.Msg{"payload": payload}, nil), want)
	}
	assert.Error(t, f.node.Receive(nodetest.Context(f.rt), registry.Msg{"payload": obj{"good": 1.0}, "timestamp": "x"}, nil))
	for want, config := range map[string]obj{
		"need a work calendar": {"cycle": 1.0}, "for per": {"per": "x"}, "more than 0": {"per": "day"}, "negative": {"per": "day", "cycle": 1.0, "every": -1.0},
		"good": {"goodValue": obj{"type": "num", "value": "x"}},
	} {
		assert.ErrorContains(t, (&Node{}).SetConfig(config), want)
	}
	n := &Node{now: time.Now}
	require.NoError(t, n.SetConfig(obj{"calendar": "gone", "cycle": 1.0}))
	assert.ErrorContains(t, n.Open(nodetest.Runtime(&nodetest.Recorder{}, registry.RuntimeOptions{GetNode: func(string) (registry.Node, bool) { return nil, false }})), "does not exist")
}
