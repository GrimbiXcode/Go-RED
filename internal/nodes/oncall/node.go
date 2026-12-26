// Package oncall provides the "on-call" config node: who has to act at a
// time, by turns or by a plan, with exceptions.
package oncall

import (
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/GrimbiXcode/Go-RED/internal/nodes/base"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

// The modes, and how long a turn is.
const (
	ModeTurns = "turns"
	ModePlan  = "plan"

	TurnDay  = "day"
	TurnWeek = "week"
)

// Person is somebody who can be on call.
type Person struct {
	Name  string
	Email string
	Phone string
}

// Map is the person as msg.onCall has it.
func (p Person) Map() map[string]any {
	return map[string]any{"name": p.Name, "email": p.Email, "phone": p.Phone}
}

// shift is a row of the plan: from start to end (minutes of the day) on
// days. One that ends at or before its start ends on the next day.
type shift struct {
	person     int
	days       [7]bool // time.Weekday
	start, end int
}

// exception puts person in charge from start until before end.
type exception struct {
	person     int
	start, end civil
}

// civil is a time as calendars and clocks show it: the minutes since
// 1970-01-01 00:00 without regard to the time zone. So a turn changes at the
// same time of day in summer and winter.
type civil int64

const dayMinutes = 24 * 60

func civilOf(t time.Time) civil {
	y, m, d := t.Date()
	days := time.Date(y, m, d, 0, 0, 0, 0, time.UTC).Unix() / 86400
	return civil(days*dayMinutes + int64(t.Hour()*60+t.Minute()))
}

// split returns the days since 1970 and the minute of the day.
func (c civil) split() (day int64, minute int) {
	return floorDiv(int64(c), dayMinutes), int(c) - int(floorDiv(int64(c), dayMinutes)*dayMinutes)
}

func floorDiv(a, b int64) int64 {
	q := a / b
	if a%b != 0 && a < 0 {
		q--
	}
	return q
}

// weekday of a day since 1970, which began with a Thursday.
func weekday(day int64) int { return int(((day+4)%7 + 7) % 7) }

// Node is the schedule.
type Node struct {
	people     []Person
	mode       string
	turn       int64 // days
	first      civil // when the first person's first turn begins
	plan       []shift
	exceptions []exception
}

// Schedule is what other nodes need of the "on-call" node.
type Schedule interface {
	// OnCall returns who is on call at t; false if nobody is.
	OnCall(t time.Time) (Person, bool)
}

// Find returns the schedule with the ID id.
func Find(rt *registry.NodeRuntime, id string) (Schedule, error) {
	found, ok := rt.GetNode(id)
	if !ok {
		return nil, fmt.Errorf("the on-call schedule %q does not exist or is disabled", id)
	}
	s, ok := found.(Schedule)
	if !ok {
		return nil, fmt.Errorf("node %q is not an on-call schedule", id)
	}
	return s, nil
}

// OnCall implements Schedule. It uses the time zone of t.
func (n *Node) OnCall(t time.Time) (Person, bool) {
	now := civilOf(t)
	// The last one counts: it was added later.
	for _, e := range slices.Backward(n.exceptions) {
		if now >= e.start && now < e.end {
			return n.people[e.person], true
		}
	}
	if n.mode == ModeTurns {
		turns := floorDiv(int64(now-n.first), n.turn*dayMinutes)
		count := int64(len(n.people))
		return n.people[((turns%count)+count)%count], true
	}
	day, minute := now.split()
	for _, s := range n.plan {
		today, yesterday := s.days[weekday(day)], s.days[weekday(day-1)]
		if s.end > s.start && today && minute >= s.start && minute < s.end ||
			s.end <= s.start && (today && minute >= s.start || yesterday && minute < s.end) {
			return n.people[s.person], true
		}
	}
	return Person{}, false
}

// SetConfig implements registry.Node.
func (n *Node) SetConfig(config map[string]any) error {
	c := base.Config(config)
	*n = Node{mode: c.String("mode", ModeTurns)}
	names := map[string]int{}
	for _, raw := range c.Slice("people") {
		p := row(raw)
		person := Person{text(p, "name"), text(p, "email"), text(p, "phone")}
		if person.Name == "" {
			return errors.New("on-call: a person has no name")
		}
		if _, twice := names[person.Name]; twice {
			return fmt.Errorf("on-call: %s is in the list twice", person.Name)
		}
		names[person.Name] = len(n.people)
		n.people = append(n.people, person)
	}
	if len(n.people) == 0 {
		return errors.New("on-call: a person is required")
	}
	find := func(where string, r base.Config) (int, error) {
		i, ok := names[text(r, "person")]
		if !ok {
			return 0, fmt.Errorf("on-call: %s: %q is not in the list of people", where, text(r, "person"))
		}
		return i, nil
	}
	switch n.mode {
	case ModeTurns:
		switch turn := c.String("turn", TurnWeek); turn {
		case TurnWeek:
			n.turn = 7
		case TurnDay:
			n.turn = 1
		default:
			return fmt.Errorf("on-call: unknown length %q of a turn", turn)
		}
		change, err := clock(c.String("change", "08:00"))
		if err != nil {
			return fmt.Errorf("on-call: the time of the change: %w", err)
		}
		// Without a first day it is a Monday, the same one for everybody.
		first := strings.TrimSpace(c.String("start", ""))
		if first == "" {
			first = "2024-01-01"
		}
		day, err := time.Parse(time.DateOnly, first)
		if err != nil {
			return fmt.Errorf("on-call: the first day %q must look like 2027-01-04", first)
		}
		n.first = civilOf(day) + civil(change)
	case ModePlan:
		for i, raw := range c.Slice("plan") {
			r, where := row(raw), fmt.Sprintf("row %d of the plan", i+1)
			s := shift{}
			var err error
			if s.person, err = find(where, r); err != nil {
				return err
			}
			if s.days, err = days(r.String("days", "*")); err != nil {
				return fmt.Errorf("on-call: %s: %w", where, err)
			}
			if s.start, err = clock(r.String("from", "00:00")); err != nil {
				return fmt.Errorf("on-call: %s: %w", where, err)
			}
			if s.end, err = clock(r.String("to", "00:00")); err != nil {
				return fmt.Errorf("on-call: %s: %w", where, err)
			}
			n.plan = append(n.plan, s)
		}
		if len(n.plan) == 0 {
			return errors.New("on-call: the plan is empty")
		}
	default:
		return fmt.Errorf("on-call: unknown mode %q", n.mode)
	}
	for i, raw := range c.Slice("exceptions") {
		r, where := row(raw), fmt.Sprintf("exception %d", i+1)
		e := exception{}
		var err error
		if e.person, err = find(where, r); err != nil {
			return err
		}
		if e.start, _, err = date(text(r, "from")); err != nil {
			return fmt.Errorf("on-call: %s: %w", where, err)
		}
		var whole bool
		if e.end, whole, err = date(text(r, "to")); err != nil {
			return fmt.Errorf("on-call: %s: %w", where, err)
		}
		if whole {
			e.end += dayMinutes // that day too
		}
		if e.end <= e.start {
			return fmt.Errorf("on-call: %s ends before it begins", where)
		}
		n.exceptions = append(n.exceptions, e)
	}
	return nil
}

func row(raw any) base.Config {
	m, _ := raw.(map[string]any)
	return m
}

func text(c base.Config, key string) string { return strings.TrimSpace(c.String(key, "")) }

// clock parses "08:00" to minutes.
func clock(s string) (int, error) {
	t, err := time.Parse("15:04", strings.TrimSpace(s))
	if err != nil {
		return 0, fmt.Errorf("%q is not a time like 08:00", s)
	}
	return t.Hour()*60 + t.Minute(), nil
}

// date parses "2027-01-04" or "2027-01-04 17:00"; whole says that it is a day
// without a time.
func date(s string) (c civil, whole bool, err error) {
	if t, err := time.Parse(time.DateOnly, s); err == nil {
		return civilOf(t), true, nil
	}
	for _, layout := range []string{"2006-01-02 15:04", "2006-01-02T15:04"} {
		if t, err := time.Parse(layout, s); err == nil {
			return civilOf(t), false, nil
		}
	}
	return 0, false, fmt.Errorf("%q is not a day like 2027-01-04, with or without a time like 17:00", s)
}

// days parses the list of the weekdays widget: "*", "1-5" or "0,6".
func days(list string) (out [7]bool, err error) {
	list = strings.TrimSpace(list)
	if list == "" || list == "*" {
		list = "0-6"
	}
	for _, part := range strings.Split(list, ",") {
		a, b, isRange := strings.Cut(strings.TrimSpace(part), "-")
		if !isRange {
			b = a
		}
		from, err1 := strconv.Atoi(a)
		to, err2 := strconv.Atoi(b)
		if err1 != nil || err2 != nil || from < 0 || to > 7 || to < from {
			return out, fmt.Errorf("%q are not weekdays like 1-5", list)
		}
		for d := from; d <= to; d++ {
			out[d%7] = true
		}
	}
	return out, nil
}

func init() {
	mode := func(m string) *registry.Condition { return &registry.Condition{Property: "mode", Values: []string{m}} }
	const clockPattern = `^([01]?\d|2[0-3]):[0-5]\d$`
	person := registry.Property{Type: "string", Default: "", Label: "Person", Order: 1, Widget: registry.WidgetText, Placeholder: "name as above"}
	err := registry.GetGlobalRegistry().RegisterFactory("on-call", func() registry.Node { return &Node{} }, registry.NodeMetadata{
		ID:          "on-call",
		Type:        "on-call",
		Name:        "On-call Schedule",
		Description: "Who has to act, by turns or by a plan",
		Category:    "config",
		Inputs:      []registry.Port{},
		Outputs:     []registry.Port{},
		ConfigSchema: registry.Schema{
			Properties: map[string]registry.Property{
				"people": {Type: "array", Default: []any{}, Label: "People", Order: 1, Widget: registry.WidgetList, Items: &registry.Schema{
					Properties: map[string]registry.Property{
						"name":  {Type: "string", Default: "", Label: "Name", Order: 1, Widget: registry.WidgetText},
						"email": {Type: "string", Default: "", Label: "E-mail", Order: 2, Widget: registry.WidgetText},
						"phone": {Type: "string", Default: "", Label: "Phone", Order: 3, Widget: registry.WidgetText},
					},
				}},
				"mode": {Type: "string", Default: ModeTurns, Label: "Who is on call", Order: 2, Widget: registry.WidgetSelect, Options: []registry.Option{
					{Value: ModeTurns, Label: "Everybody in turn"}, {Value: ModePlan, Label: "By weekday and time"},
				}},
				"turn": {Type: "string", Default: TurnWeek, Label: "A turn is", Order: 3, Widget: registry.WidgetSelect, VisibleWhen: mode(ModeTurns), Options: []registry.Option{
					{Value: TurnWeek, Label: "One week"}, {Value: TurnDay, Label: "One day"},
				}},
				"start": {Type: "string", Default: "", Label: "First day of the first person", Placeholder: "2027-01-04", Pattern: `^(\d{4}-\d{2}-\d{2})?$`, Order: 4, Widget: registry.WidgetText,
					VisibleWhen: mode(ModeTurns), Description: "Its weekday is when weekly turns change; empty: Monday"},
				"change": {Type: "string", Default: "08:00", Label: "Change at", Pattern: clockPattern, Order: 5, Widget: registry.WidgetTime, VisibleWhen: mode(ModeTurns)},
				"plan": {Type: "array", Default: []any{}, Label: "Plan", Order: 6, Widget: registry.WidgetList, VisibleWhen: mode(ModePlan),
					Description: "The first row that fits counts", Items: &registry.Schema{
						Properties: map[string]registry.Property{
							"person": person,
							"days":   {Type: "string", Default: "*", Label: "On days", Order: 2, Widget: registry.WidgetWeekdays},
							"from":   {Type: "string", Default: "00:00", Label: "From", Pattern: clockPattern, Order: 3, Widget: registry.WidgetTime},
							"to":     {Type: "string", Default: "00:00", Label: "Until", Pattern: clockPattern, Order: 4, Widget: registry.WidgetTime},
						},
					}},
				"exceptions": {Type: "array", Default: []any{}, Label: "Exceptions", Order: 7, Widget: registry.WidgetList,
					Description: "Holidays and swaps; they win over the rest", Items: &registry.Schema{
						Properties: map[string]registry.Property{
							"person": person,
							"from":   {Type: "string", Default: "", Label: "From", Placeholder: "2027-04-05 or 2027-04-05 17:00", Order: 2, Widget: registry.WidgetText},
							"to":     {Type: "string", Default: "", Label: "Until and including", Placeholder: "2027-04-09", Order: 3, Widget: registry.WidgetText},
						},
					}},
			},
			Required: []string{"people"},
		},
		Help: "**Who has to act right now.** Choose the schedule in a step of an `escalate` node; its messages then have `msg.onCall` with `name`, `email` and `phone`.\n\n" +
			"**Everybody in turn**: the people follow each other in the order of the list, a day or a week each. The first one begins on the day in *First day of the first person*, at the time in *Change at*.\n\n" +
			"**By weekday and time**: each row says who is on call on which days and from when until when. A row from 22:00 until 06:00 begins on the chosen days and ends the next morning; the same time twice is a whole day. The first row that fits counts, so a last row for all days catches the rest. If no row fits, nobody is on call, and `escalate` goes on with the next step at once.\n\n" +
			"**Exceptions** win over both, and later ones over earlier ones. `2027-04-05` until `2027-04-09` are five whole days; with a time, like `2027-04-09 17:00`, the exception ends then.\n\n" +
			"All times are those of the clock of the server. A change of the schedule needs a deploy.",
		Icon: "calendar-clock",
		Tags: []string{"config", "on-call", "duty", "shift", "rota", "roster", "standby", "escalation"},
	})
	if err != nil {
		panic(err)
	}
}
