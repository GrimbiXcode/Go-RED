// Package scheduler provides the node that sends messages by a plan: at
// times, by cron expressions and when shifts begin or end, on days of work,
// on free days or on all.
package scheduler

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/GrimbiXcode/Go-RED/internal/nodes/base"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/inject"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/workcalendar"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
	"github.com/GrimbiXcode/Go-RED/internal/typedvalue"
)

// Values of entry.when.
const (
	whenTime  = "time"
	whenCron  = "cron"
	whenStart = "shiftStart"
	whenEnd   = "shiftEnd"
)

// Values of entry.on.
const (
	onAll  = "all"
	onWork = "workdays"
	onFree = "free"
)

const (
	stateKey = "checked"
	// look is how often the clock is looked at: it can be set, and a
	// computer can sleep.
	look = time.Minute
	// late is how much later than planned a message counts as missed.
	late = 2 * look
	// searchDays bounds the search for a day that fits.
	searchDays = 3700
	// maxOffset is in minutes.
	maxOffset = 24 * 60
)

// entry is a row of the plan. Its output is its place in the plan.
type entry struct {
	name    string
	when    string
	cron    *inject.Cron
	shift   string
	offset  time.Duration
	on      string
	payload typedvalue.Value

	next time.Time // zero: never
}

// Node is a scheduler.
type Node struct {
	calendarID string
	zone       *time.Location
	plan       []*entry
	// missed is how far back something missed is made up for.
	missed time.Duration
	store  string

	now      func() time.Time
	after    func(time.Duration) <-chan time.Time
	calendar workcalendar.Calendar
	rt       *registry.NodeRuntime
	told     string
}

// Start implements registry.Starter.
func (n *Node) Start(ctx context.Context, out registry.Output) error {
	n.rt, _ = registry.RuntimeFromContext(ctx)
	if err := n.prepare(); err != nil {
		n.rt.Status(registry.Status{Fill: "red", Shape: "ring", Text: err.Error()})
		return fmt.Errorf("scheduler: %w", err)
	}
	store := n.rt.Context(registry.ContextScopeNode, n.store)
	now := n.now()
	from := now
	var checked int64
	if n.missed > 0 && base.LoadState(store, stateKey, &checked) {
		if from = time.UnixMilli(checked); from.Before(now.Add(-n.missed)) {
			from = now.Add(-n.missed)
		}
	}
	n.planFrom(from)
	for {
		last := now
		if now = n.now(); now.Before(last.Add(-time.Second)) {
			n.planFrom(now) // the clock was set back
		}
		for i, e := range n.plan {
			if e.next.IsZero() || e.next.After(now) {
				continue
			}
			planned := e.next
			e.next = n.next(e, now)
			delayed := now.Sub(planned) > late
			if delayed && now.Sub(planned) > n.missed {
				continue
			}
			n.fire(ctx, out, i, planned, delayed)
			if ctx.Err() != nil {
				return nil
			}
		}
		if n.missed > 0 {
			base.KeepState(store, stateKey, now.UnixMilli())
		}
		n.showStatus()
		wait := look
		for _, e := range n.plan {
			if !e.next.IsZero() {
				wait = min(wait, max(e.next.Sub(now), 0))
			}
		}
		select {
		case <-ctx.Done():
			return nil
		case <-n.after(wait):
		}
	}
}

// prepare finds the calendar and checks what needs it.
func (n *Node) prepare() error {
	if n.calendarID == "" {
		return nil
	}
	calendar, err := workcalendar.Find(n.rt, n.calendarID)
	if err != nil {
		return err
	}
	n.calendar, n.zone = calendar, calendar.Location()
	for _, e := range n.plan {
		if e.shift != "" && !calendar.HasShift(e.shift) {
			return fmt.Errorf("the calendar has no shift %q", e.shift)
		}
	}
	return nil
}

func (n *Node) planFrom(t time.Time) {
	for _, e := range n.plan {
		e.next = n.next(e, t)
	}
}

// next returns when e is due next after t, or zero.
func (n *Node) next(e *entry, t time.Time) time.Time {
	t = t.In(n.zone).Add(-e.offset)
	for end := t.AddDate(0, 0, searchDays); t.Before(end); {
		switch e.when {
		case whenStart, whenEnd:
			s, ok := n.calendar.NextShift(t, e.when == whenEnd, e.shift)
			if !ok {
				return time.Time{}
			}
			t = s.Start
			if e.when == whenEnd {
				t = s.End
			}
			if n.fits(e, s.Start) {
				return t.Add(e.offset)
			}
		default:
			if t = e.cron.Next(t); t.IsZero() {
				return t
			}
			if n.fits(e, t) {
				return t
			}
			// On to the next day.
			y, m, d := t.Date()
			t = time.Date(y, m, d+1, 0, 0, 0, 0, n.zone).Add(-time.Second)
		}
	}
	return time.Time{}
}

func (n *Node) fits(e *entry, t time.Time) bool {
	return e.on == onAll || n.calendar.Workday(t) == (e.on == onWork)
}

func (n *Node) fire(ctx context.Context, out registry.Output, port int, planned time.Time, missed bool) {
	e := n.plan[port]
	info := map[string]any{"name": e.name, "time": float64(planned.UnixMilli()), "missed": missed}
	if !e.next.IsZero() {
		info["next"] = float64(e.next.UnixMilli())
	}
	msg := registry.Msg{"topic": e.name, "schedule": info}
	if n.calendar != nil {
		at := planned.Add(-e.offset)
		if e.when == whenEnd {
			if s, ok := n.calendar.NextShift(at.Add(-time.Second), true, e.shift); ok {
				msg["shift"] = s.Map()
			}
		} else if s, ok := n.calendar.ShiftAt(at); ok {
			msg["shift"] = s.Map()
		}
	}
	value, err := e.payload.Resolve(base.Resolver(ctx, msg))
	if err != nil {
		n.rt.Error(fmt.Errorf("scheduler: %s: %w", e.name, err), nil)
		return
	}
	msg["payload"] = value
	// While the flow is full this waits, and with it the plan.
	_ = registry.SendWait(ctx, out, port, msg)
}

func (n *Node) showStatus() {
	var first *entry
	for _, e := range n.plan {
		if !e.next.IsZero() && (first == nil || e.next.Before(first.next)) {
			first = e
		}
	}
	status := registry.Status{Fill: "grey", Shape: "ring", Text: "nothing planned"}
	if first != nil {
		status = registry.Status{Fill: "green", Shape: "dot", Text: strings.TrimSpace(first.name + " " + first.next.In(n.zone).Format("2006-01-02 15:04"))}
	}
	if status.Text != n.told {
		n.told = status.Text
		n.rt.Status(status)
	}
}

// SetConfig implements registry.Node.
func (n *Node) SetConfig(config map[string]any) error {
	c := base.Config(config)
	n.calendarID, n.store, n.plan = strings.TrimSpace(c.String("calendar", "")), strings.TrimSpace(c.String("store", "")), nil
	n.missed = time.Duration(c.Int64("missed", 0)) * time.Second
	if n.missed < 0 {
		return errors.New("scheduler: the time for what was missed cannot be negative")
	}
	var err error
	if n.zone, err = workcalendar.Zone(c.String("zone", "")); err != nil {
		return fmt.Errorf("scheduler: %w", err)
	}
	for i, raw := range c.Slice("plan") {
		e, err := n.parse(raw)
		if err != nil {
			return fmt.Errorf("scheduler: row %d: %w", i+1, err)
		}
		n.plan = append(n.plan, e)
	}
	if len(n.plan) == 0 {
		return errors.New("scheduler: the plan is empty")
	}
	return nil
}

func (n *Node) parse(raw any) (*entry, error) {
	m, _ := raw.(map[string]any)
	c := base.Config(m)
	e := &entry{name: strings.TrimSpace(c.String("name", "")), when: c.String("when", whenTime), on: c.String("on", onAll), payload: typedvalue.Value{Type: typedvalue.TypeDate}}
	if c.Has("payload") {
		e.payload = base.ParseValue(m["payload"])
	}
	if err := e.payload.Validate(); err != nil {
		return nil, fmt.Errorf("the payload: %w", err)
	}
	if e.on != onAll && e.on != onWork && e.on != onFree {
		return nil, fmt.Errorf("unknown value %q for on", e.on)
	}
	if e.on != onAll && n.calendarID == "" {
		return nil, errors.New("days of work and free days need a work calendar")
	}
	switch e.when {
	case whenTime:
		at, err := base.ParseClock(c.String("at", "06:00"))
		if err != nil {
			return nil, err
		}
		days := strings.TrimSpace(c.String("days", "*"))
		if _, err := base.ParseWeekdays(days); err != nil {
			return nil, err
		}
		if days == "" {
			days = "*"
		}
		if e.cron, err = inject.ParseCron(fmt.Sprintf("%d %d * * %s", at%60, at/60, days)); err != nil {
			return nil, err
		}
	case whenCron:
		var err error
		if e.cron, err = inject.ParseCron(c.String("crontab", "")); err != nil {
			return nil, err
		}
	case whenStart, whenEnd:
		if n.calendarID == "" {
			return nil, errors.New("shifts need a work calendar")
		}
		e.shift = strings.TrimSpace(c.String("shift", ""))
		offset := c.Int("offset", 0)
		if offset < -maxOffset || offset > maxOffset {
			return nil, errors.New("a message can be a day earlier or later at most")
		}
		e.offset = time.Duration(offset) * time.Minute
	default:
		return nil, fmt.Errorf("unknown value %q for when", e.when)
	}
	return e, nil
}

func init() {
	when := func(values ...string) *registry.Condition {
		return &registry.Condition{Property: "when", Values: values}
	}
	err := registry.GetGlobalRegistry().RegisterFactory("scheduler", func() registry.Node { return &Node{now: time.Now, after: time.After, zone: time.Local} }, registry.NodeMetadata{
		ID:          "scheduler",
		Type:        "scheduler",
		Name:        "Scheduler",
		Description: "Sends messages by a plan with shifts and holidays",
		Category:    "input",
		Icon:        "calendar-clock",
		Tags:        []string{"input", "time", "cron", "schedule", "shift", "holiday", "calendar"},
		Inputs:      []registry.Port{},
		Outputs:     []registry.Port{{ID: "0", Name: "Row 1"}},
		ConfigSchema: registry.Schema{
			Properties: map[string]registry.Property{
				"calendar": workcalendar.Property(1),
				"zone": func() registry.Property {
					p := workcalendar.ZoneProperty(2)
					p.Description = "Empty: that of the server. A calendar has its own"
					p.VisibleWhen = &registry.Condition{Property: "calendar", Values: []string{""}}
					return p
				}(),
				"plan": {Type: "array", Label: "Plan", Order: 3, Widget: registry.WidgetList,
					Default: []any{map[string]any{"name": "", "when": whenTime, "at": "06:00", "days": "*", "on": onAll, "payload": map[string]any{"type": "date", "value": ""}}},
					Items: &registry.Schema{Properties: map[string]registry.Property{
						"name": {Type: "string", Default: "", Label: "Name", Order: 1, Widget: registry.WidgetText},
						"when": {Type: "string", Default: whenTime, Label: "When", Order: 2, Widget: registry.WidgetSelect, Options: []registry.Option{
							{Value: whenTime, Label: "At a time"}, {Value: whenStart, Label: "When a shift begins"}, {Value: whenEnd, Label: "When a shift ends"}, {Value: whenCron, Label: "By a cron expression"},
						}},
						"at":      {Type: "string", Default: "06:00", Label: "At", Pattern: `^([01]?\d|2[0-3]):[0-5]\d$`, Order: 3, Widget: registry.WidgetTime, VisibleWhen: when(whenTime)},
						"days":    {Type: "string", Default: "*", Label: "On days", Order: 4, Widget: registry.WidgetWeekdays, VisibleWhen: when(whenTime)},
						"crontab": {Type: "string", Default: "", Label: "Cron expression", Placeholder: "*/15 6-21 * * *", Order: 5, Widget: registry.WidgetText, VisibleWhen: when(whenCron)},
						"shift":   {Type: "string", Default: "", Label: "Shift", Placeholder: "every shift", Order: 6, Widget: registry.WidgetText, VisibleWhen: when(whenStart, whenEnd)},
						"offset": {Type: "number", Default: 0.0, Min: base.FloatPtr(-maxOffset), Max: base.FloatPtr(maxOffset), Label: "Minutes later (-15: before)", Order: 7, Widget: registry.WidgetNumber,
							VisibleWhen: when(whenStart, whenEnd)},
						"on": {Type: "string", Default: onAll, Label: "Only on", Order: 8, Widget: registry.WidgetSelect, Options: []registry.Option{
							{Value: onAll, Label: "All days"}, {Value: onWork, Label: "Days of work"}, {Value: onFree, Label: "Free days and holidays"},
						}},
						"payload": {Type: "object", Default: map[string]any{"type": "date", "value": ""}, Label: "Payload", Order: 9, Widget: registry.WidgetTypedInput,
							TypedInput: &registry.TypedInputOptions{Default: registry.TypedDate, Types: []string{
								registry.TypedDate, registry.TypedString, registry.TypedNumber, registry.TypedBool, registry.TypedJSON, registry.TypedJSONata, registry.TypedFlow, registry.TypedGlobal}}},
					}}},
				"missed": {Type: "number", Default: 0.0, Min: base.FloatPtr(0), Label: "Make up for what was missed within", Order: 4, Widget: registry.WidgetDuration, Unit: "s",
					Description: "While the server or the flow was stopped; 0: not"},
				"store": {Type: "string", Default: "", Label: "Context store", Placeholder: "default", Order: 5, Widget: registry.WidgetText,
					Description: "one on disk knows after a restart what was missed"},
			},
			Required: []string{"plan"},
		},
		OutputsFrom: &registry.OutputsFrom{Property: "plan", Label: "{{name}}", Min: 1},
		Help: "**Sends messages by a plan.** Each row has an output of its own: a report at six on days of work, the light off on holidays, a summary a quarter of an hour before a shift ends.\n\n" +
			"The `work-calendar` knows the days of work, the holidays, the shifts and the time zone. Without one, times and cron expressions work on all days, in the time zone chosen here.\n\n" +
			"**Shifts.** Without a name in *Shift* the row is for every shift. *Only on* goes by the day on which the shift begins.\n\n" +
			"**The message** has the name in `msg.topic` and the *Payload*. `msg.schedule` has `name`, `time` (as planned, in ms), `next` and `missed`; `msg.shift` has the shift with `name`, `start`, `end` and `day`, when a shift ends the one that ended.\n\n" +
			"**After a stop.** With *Make up for what was missed* each row sends once after a start if its time came meanwhile, however often it was, with `msg.schedule.missed = true`. After a crash a message can come twice.\n\n" +
			"When the clocks go forward, a time that does not exist is left out; when they go back, one that comes twice is sent twice by a cron expression or time. Plan nothing important between two and three at night.",
	})
	if err != nil {
		panic(err)
	}
}
