package counter

import (
	"math"
	"time"
)

// The events, msg.counter.event. Without one the reading simply counted.
const (
	eventFirst    = "first"    // nothing to compare with yet
	eventOverflow = "overflow" // the meter started over at its end
	eventReset    = "reset"    // the meter counts from another value now
	eventLower    = "lower"    // not counted: lower than before
	eventJump     = "jump"     // not counted: more than it can be
)

// rules are the settings a meter is read with.
type rules struct {
	factor float64
	// size is the value at which the meter starts over, 0 = never.
	size float64
	// perHour is the most the meter can count in an hour, in raw units;
	// 0 = unknown.
	perHour float64
	// fromZero means that a meter that was reset started at 0.
	fromZero bool
}

type reading struct {
	Value float64   `json:"value"`
	At    time.Time `json:"at"`
}

// meter is the state of one topic, kept in the node's context.
type meter struct {
	Last  reading `json:"last"`
	Total float64 `json:"total"`
	// Doubt is a reading that did not follow from Last. If the next one
	// follows from it, the meter was reset; if it follows from Last, the
	// reading was wrong.
	Doubt *reading `json:"doubt,omitempty"`
}

// result is what a reading means. counted is false for the events first,
// lower and jump.
type result struct {
	event    string
	counted  bool
	delta    float64
	previous reading
}

// step says how much a meter counted from one reading to the next.
func (r rules) step(from, to reading) (delta float64, event string, ok bool) {
	most := math.Inf(1)
	if r.perHour > 0 {
		// Never less than for one hour: a meter counts in steps, and two
		// readings may be close together.
		most = r.perHour * max(1, to.At.Sub(from.At).Hours())
	}
	delta = tidy(to.Value-from.Value, max(math.Abs(to.Value), math.Abs(from.Value)))
	if delta >= 0 {
		return delta, eventJump, delta <= most
	}
	if r.size > 0 {
		over := tidy(r.size-from.Value+to.Value, r.size)
		if r.perHour <= 0 {
			// Otherwise it is rather a reset.
			most = r.size / 10
		}
		if over <= most {
			return over, eventOverflow, true
		}
	}
	return delta, eventLower, false
}

// read takes the next reading. m is nil for the first one.
func (r rules) read(m *meter, now reading) (*meter, result) {
	if m == nil {
		return &meter{Last: now}, result{event: eventFirst, previous: now}
	}
	res := result{previous: m.Last}
	delta, event, ok := r.step(m.Last, now)
	switch {
	case ok:
		res.delta = delta
		if event == eventOverflow {
			res.event = event
		}
	case m.Doubt != nil:
		var follows bool
		if delta, _, follows = r.step(*m.Doubt, now); follows {
			if r.fromZero {
				delta = tidy(delta+m.Doubt.Value, max(delta, m.Doubt.Value))
			}
			res.delta, res.event, res.previous, ok = delta, eventReset, *m.Doubt, true
		}
	}
	next := *m
	if !ok {
		next.Doubt = &now
		res.event = event
		return &next, res
	}
	res.counted = true
	res.delta = tidy(res.delta*r.factor, res.delta*r.factor)
	next.Last, next.Doubt = now, nil
	next.Total = tidy(m.Total+res.delta, max(math.Abs(m.Total), math.Abs(res.delta)))
	return &next, res
}

// tidy removes what floating point adds: 1234.6 - 1234.5 is 0.1. The
// numbers it was made from were as large as size.
func tidy(v, size float64) float64 {
	if v == 0 || size == 0 {
		return v
	}
	digits := 14 - int(math.Ceil(math.Log10(math.Abs(size))))
	if digits < 0 || digits > 300 {
		return v
	}
	p := math.Pow(10, float64(digits))
	if r := math.Round(v*p) / p; !math.IsInf(r, 0) && !math.IsNaN(r) {
		return r
	}
	return v
}
