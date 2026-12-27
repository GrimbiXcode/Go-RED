package oee

import (
	"math"
	"slices"
	"time"

	"github.com/GrimbiXcode/Go-RED/internal/nodes/workcalendar"
)

// period is what one result is about: a shift, or a day.
type period struct {
	Name  string    `json:"name,omitempty"`
	Day   string    `json:"day"`
	Start time.Time `json:"start"`
}

func (p *period) same(other *period) bool {
	return p == nil && other == nil || p != nil && other != nil && p.Name == other.Name && p.Start.Equal(other.Start)
}

// machine is what is known of one topic. Times count only as far as they
// were planned, so not outside of the shifts.
type machine struct {
	Period *period   `json:"period"`
	At     time.Time `json:"at"` // counted up to here

	Running bool    `json:"running"`
	Reason  string  `json:"reason,omitempty"`
	Cycle   float64 `json:"cycle"` // ideal seconds for a piece

	Run float64 `json:"run"`
	// Stop is the stop that lasts. It gets its reason when it ends, since
	// people name it later than it begins.
	Stop  float64            `json:"stop"`
	Stops map[string]float64 `json:"stops"` // by reason

	Good  float64 `json:"good"`
	Bad   float64 `json:"bad"`
	Ideal float64 `json:"ideal"` // seconds the pieces should have taken

	ends time.Time // of the period, if it was looked up
}

func (m *machine) clone() *machine {
	c := *m
	c.Stops = make(map[string]float64, len(m.Stops))
	for reason, seconds := range m.Stops {
		c.Stops[reason] = seconds
	}
	return &c
}

// begin starts a period with nothing in it.
func (m *machine) begin(p *period) {
	m.Period, m.Run, m.Stop, m.Stops, m.Good, m.Bad, m.Ideal = p, 0, 0, map[string]float64{}, 0, 0, 0
	m.ends = time.Time{}
}

func (m *machine) endStop() {
	if m.Stop > 0 {
		m.Stops[m.Reason] += m.Stop
	}
	m.Stop = 0
}

// plan divides the time into periods.
type plan struct {
	calendar workcalendar.Calendar // nil without one
	zone     *time.Location
	shifts   bool // a period is a shift, not a day
}

// at returns the period t is in, nil if in none, whether the machine should
// work then, and until when both hold.
func (p plan) at(t time.Time) (now *period, planned bool, until time.Time) {
	planned = true
	var shift workcalendar.Shift
	if p.calendar != nil {
		shift, planned = p.calendar.ShiftAt(t)
		if planned {
			until = shift.End
		}
		if next, ok := p.calendar.NextShift(t, false, ""); ok && (until.IsZero() || next.Start.Before(until)) {
			until = next.Start
		}
	}
	if p.shifts {
		if !planned {
			return nil, false, until
		}
		return &period{Name: shift.Name, Day: shift.Start.Format(time.DateOnly), Start: shift.Start}, true, until
	}
	y, m, d := t.In(p.zone).Date()
	if end := time.Date(y, m, d+1, 0, 0, 0, 0, p.zone); until.IsZero() || end.Before(until) {
		until = end
	}
	start := time.Date(y, m, d, 0, 0, 0, 0, p.zone)
	return &period{Day: start.Format(time.DateOnly), Start: start}, planned, until
}

// ends returns when the period of t ends, or the next one begins; zero if
// that is not in sight.
func (p plan) ends(t time.Time) time.Time {
	first, _, until := p.at(t)
	for !until.IsZero() {
		next, _, after := p.at(until)
		if !next.same(first) {
			return until
		}
		until = after
	}
	return time.Time{}
}

// advance counts up to a time and returns the results of the periods that
// ended.
func (p plan) advance(m *machine, to time.Time, skip []string) (ended []result) {
	for {
		now, planned, until := p.at(m.At)
		if !now.same(m.Period) {
			if m.Period != nil {
				m.endStop()
				ended = append(ended, m.result(m.At, skip))
			}
			m.begin(now)
		}
		if !m.At.Before(to) {
			return ended
		}
		end := to
		if !until.IsZero() && until.Before(to) {
			end = until
		}
		if now != nil && planned {
			if seconds := end.Sub(m.At).Seconds(); m.Running {
				m.Run += seconds
			} else {
				m.Stop += seconds
			}
		}
		m.At = end
	}
}

// result is what came of a period, or of one until now. The factors are in
// per cent and nil if they cannot be known.
type result struct {
	period                                  period
	end                                     time.Time
	availability, performance, quality, oee any
	planned, run, stopped                   float64
	stops, plannedStops                     map[string]any
	good, bad                               float64
}

// result needs a period. Stops with a reason in skip were planned: the
// machine should not have worked then.
func (m *machine) result(end time.Time, skip []string) result {
	m = m.clone()
	m.endStop()
	r := result{period: *m.Period, end: end, run: m.Run, good: m.Good, bad: m.Bad, stops: map[string]any{}, plannedStops: map[string]any{}}
	for reason, seconds := range m.Stops {
		if slices.Contains(skip, reason) {
			r.plannedStops[reason] = round(seconds, 1000)
			continue
		}
		r.stopped += seconds
		r.stops[reason] = round(seconds, 1000)
	}
	r.planned = r.run + r.stopped
	total := r.good + r.bad
	if r.planned > 0 {
		r.availability = percent(r.run / r.planned)
		// The product of the three: what the good pieces should have taken.
		good := 0.0
		if total > 0 {
			good = m.Ideal * r.good / total
		}
		r.oee = percent(good / r.planned)
	}
	if r.run > 0 {
		r.performance = percent(m.Ideal / r.run)
	}
	if total > 0 {
		r.quality = percent(r.good / total)
	}
	return r
}

func percent(share float64) any { return round(share*100, 100) }

func round(v, steps float64) float64 { return math.Round(v*steps) / steps }

// Map is the result as msg.oee has it.
func (r result) Map(final bool) map[string]any {
	return map[string]any{
		"name": r.period.Name, "day": r.period.Day, "start": float64(r.period.Start.UnixMilli()), "end": float64(r.end.UnixMilli()), "final": final,
		"availability": r.availability, "performance": r.performance, "quality": r.quality, "oee": r.oee,
		"planned": round(r.planned, 1000), "running": round(r.run, 1000), "stopped": round(r.stopped, 1000), "stops": r.stops, "plannedStops": r.plannedStops,
		"good": r.good, "bad": r.bad,
	}
}
