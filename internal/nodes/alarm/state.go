package alarm

import (
	"time"

	"github.com/GrimbiXcode/Go-RED/internal/notices"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

// The events, msg.alarm.event.
const (
	eventRaised       = "raised"
	eventLowered      = "lowered"
	eventCleared      = "cleared"
	eventAcknowledged = "acknowledged"
	eventShelved      = "shelved"
	eventUnshelved    = "unshelved"
)

// condition is one reason for an alarm. Each has its own hysteresis and
// delays, so a value that jumps between two limits still gets reported.
type condition struct {
	id    string // stored: keep
	level notices.Level
	side  string // "high", "low" or "" without a limit
	limit float64
}

func (c condition) rank() int {
	if c.level == notices.LevelAlarm {
		return 2
	}
	return 1
}

// reached says whether value fulfils the condition; on is what it was.
func (c condition) reached(value any, on bool, hysteresis float64) bool {
	if !on {
		hysteresis = 0
	}
	switch v := value.(type) {
	case bool:
		return v
	case float64:
		if c.side == "low" {
			return v <= c.limit || on && v < c.limit+hysteresis
		}
		return v >= c.limit || on && v > c.limit-hysteresis
	}
	return false
}

// rules are the settings the state follows.
type rules struct {
	conditions        []condition // the most urgent first
	hysteresis        float64
	onDelay, offDelay time.Duration
	acknowledge       bool
}

// alarm is the state of one topic. The exported fields are kept in the
// node's context; the others start anew with the node.
type alarm struct {
	Topic string `json:"topic"`
	// On are the IDs of the conditions that hold, delays included.
	On []string `json:"on,omitempty"`
	// Current is the condition that is reported, empty if there is none.
	Current string `json:"current,omitempty"`
	// Last is the condition reported last, for an alarm that is over but not
	// acknowledged.
	Last  string        `json:"last,omitempty"`
	Level notices.Level `json:"level,omitempty"`
	// Value is the newest one while the alarm lasts, then the one that
	// ended it.
	Value any       `json:"value,omitempty"`
	Since time.Time `json:"since"`
	// Open means that somebody still has to acknowledge the alarm.
	Open           bool      `json:"open,omitempty"`
	Acknowledged   bool      `json:"acknowledged,omitempty"`
	AcknowledgedBy string    `json:"acknowledgedBy,omitempty"`
	ShelvedUntil   time.Time `json:"shelvedUntil"`
	// All, at the topic "", means that every topic is shelved until then.
	All bool `json:"all,omitempty"`
	// Told means that the flow knows of the alarm and wants to hear when it
	// is over.
	Told bool `json:"told,omitempty"`

	// waiting is since when a condition is other than in On.
	waiting map[string]time.Time
	// latest is the message with the newest value, for what happens without
	// one: a delay that ends, somebody at a dashboard.
	latest registry.Msg
	// serial tells what the button of a notice was for from what came later.
	serial int
}

// event is something the flow gets to know.
type event struct {
	kind string
	a    alarm // a copy
	user string
	at   time.Time
}

func (a *alarm) event(kind, user string, now time.Time) event {
	return event{kind: kind, a: *a, user: user, at: now}
}

func (a *alarm) active() bool { return a.Current != "" }

func (a *alarm) shelved() bool { return !a.ShelvedUntil.IsZero() }

// idle means that there is nothing to remember.
func (a *alarm) idle() bool {
	return !a.active() && !a.Open && !a.shelved() && len(a.waiting) == 0 && len(a.On) == 0
}

func (a *alarm) holds(id string) bool {
	for _, on := range a.On {
		if on == id {
			return true
		}
	}
	return false
}

func (r rules) find(id string) (condition, bool) {
	for _, c := range r.conditions {
		if c.id == id {
			return c, true
		}
	}
	return condition{}, false
}

// update takes a value, or the time that has passed with the same value.
func (r rules) update(a *alarm, value any, now time.Time) []event {
	var on []string
	waiting := map[string]time.Time{}
	var current condition
	for _, c := range r.conditions {
		is := a.holds(c.id)
		if want := c.reached(value, is, r.hysteresis); want != is {
			since, ok := a.waiting[c.id]
			if !ok {
				since = now
			}
			delay := r.onDelay
			if is {
				delay = r.offDelay
			}
			if now.Sub(since) >= delay {
				is = want
			} else {
				waiting[c.id] = since
			}
		}
		if is {
			on = append(on, c.id)
			if current.id == "" {
				current = c
			}
		}
	}
	a.On, a.waiting = on, waiting

	// With a limit that was removed from the settings the old condition is
	// unknown: then only the level counts.
	before, known := r.find(a.Current)
	if !known && a.Current != "" {
		before = condition{id: a.Current, level: a.Level, side: current.side}
	}
	if current.id != "" || a.Current != "" {
		a.Value = value
	}
	if current.id == a.Current {
		return nil
	}
	was := a.active()
	a.Current = current.id
	switch {
	case current.id == "":
		if !a.Told && a.shelved() {
			// Came and went while it was shelved.
			a.Open = false
		}
		return a.tell(eventCleared, now)
	case was && current.side == before.side && current.rank() < before.rank():
		a.Last, a.Level = current.id, current.level
		return a.tell(eventLowered, now)
	default:
		if !was {
			a.Since = now
		}
		a.Last, a.Level = current.id, current.level
		a.Open, a.Acknowledged, a.AcknowledgedBy = r.acknowledge, false, ""
		return a.tell(eventRaised, now)
	}
}

// tell reports an event unless the alarm is shelved.
func (a *alarm) tell(kind string, now time.Time) []event {
	if a.shelved() {
		return nil
	}
	e := a.event(kind, "", now)
	a.Told = a.active()
	return []event{e}
}

// ack acknowledges the alarm, if there is something to acknowledge.
func (a *alarm) ack(user string, now time.Time) []event {
	if !a.Open {
		return nil
	}
	a.Open, a.Acknowledged, a.AcknowledgedBy = false, true, user
	return []event{a.event(eventAcknowledged, user, now)}
}

// shelve silences the topic until a time.
func (a *alarm) shelve(until time.Time, user string, now time.Time) []event {
	a.ShelvedUntil = until
	return []event{a.event(eventShelved, user, now)}
}

// unshelve ends that, and tells what is still to be told.
func (a *alarm) unshelve(user string, now time.Time) []event {
	if !a.shelved() {
		return nil
	}
	a.ShelvedUntil, a.All = time.Time{}, false
	events := []event{a.event(eventUnshelved, user, now)}
	switch {
	case a.active() && !a.Acknowledged:
		events = append(events, a.tell(eventRaised, now)...)
	case !a.active() && a.Told:
		events = append(events, a.tell(eventCleared, now)...)
	}
	return events
}

// due is when something happens without a new value, zero if nothing does.
func (r rules) due(a *alarm) time.Time {
	due := a.ShelvedUntil
	for id, since := range a.waiting {
		delay := r.onDelay
		if a.holds(id) {
			delay = r.offDelay
		}
		if at := since.Add(delay); due.IsZero() || at.Before(due) {
			due = at
		}
	}
	return due
}
