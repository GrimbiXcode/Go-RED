// Package workcalendar provides the "work-calendar" config node: on which
// days people work, the holidays and the shifts, in a time zone.
package workcalendar

import (
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/GrimbiXcode/Go-RED/internal/nodes/base"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

// searchDays is how far ahead a next shift is looked for.
const searchDays = 800

// Shift is one shift of a certain day.
type Shift struct {
	Name       string
	Start, End time.Time
}

// Map is the shift as msg.shift has it.
func (s Shift) Map() map[string]any {
	return map[string]any{"name": s.Name, "start": float64(s.Start.UnixMilli()), "end": float64(s.End.UnixMilli()), "day": s.Start.Format(time.DateOnly)}
}

// Calendar is what other nodes need of the "work-calendar" node.
type Calendar interface {
	Location() *time.Location
	// ShiftAt returns the shift at t; false if there is none.
	ShiftAt(t time.Time) (Shift, bool)
	// NextShift returns the shift that begins next after t, or ends next.
	// With a name only shifts of that name count.
	NextShift(t time.Time, ends bool, name string) (Shift, bool)
	// HasShift reports whether there is a shift of that name.
	HasShift(name string) bool
	// Holiday returns the name of the holiday on the day of t.
	Holiday(t time.Time) (string, bool)
	// Workday reports whether the day of t is a day of work.
	Workday(t time.Time) bool
}

// Find returns the calendar with the ID id.
func Find(rt *registry.NodeRuntime, id string) (Calendar, error) {
	found, ok := rt.GetNode(id)
	if !ok {
		return nil, fmt.Errorf("the work calendar %q does not exist or is disabled", id)
	}
	c, ok := found.(Calendar)
	if !ok {
		return nil, fmt.Errorf("node %q is not a work calendar", id)
	}
	return c, nil
}

// Property is the choice of a calendar.
func Property(order int) registry.Property {
	return registry.Property{Type: "string", Default: "", Label: "Work calendar", Order: order, Widget: registry.WidgetNodeSelect, NodeTypes: []string{"work-calendar"}}
}

// holiday is a day or some. With year 0 it is each year; easter counts from
// Easter Sunday.
type holiday struct {
	name       string
	year       int
	month, day int
	easter     bool
	offset     int
	until      time.Time // the last day (UTC), if there are several
}

// row is a shift of the plan, start and end in minutes of the day. One that
// ends at or before its start ends on the next day.
type row struct {
	name       string
	days       [7]bool
	start, end int
	holidays   bool // takes place on holidays, too
}

// Node is the calendar.
type Node struct {
	zone     *time.Location
	workdays [7]bool
	holidays []holiday
	shifts   []row
	extra    []Shift
}

// Location implements Calendar.
func (n *Node) Location() *time.Location { return n.zone }

// easterSunday is that of the Gregorian calendar (Meeus, Jones, Butcher).
func easterSunday(year int) (month, day int) {
	a, b, c := year%19, year/100, year%100
	d, e := b/4, b%4
	g := (8*b + 13) / 25
	h := (19*a + b - d - g + 15) % 30
	i, k := c/4, c%4
	l := (32 + 2*e + 2*i - h - k) % 7
	m := (a + 11*h + 22*l) / 451
	return (h + l - 7*m + 114) / 31, (h+l-7*m+114)%31 + 1
}

func date(year, month, day int) time.Time {
	return time.Date(year, time.Month(month), day, 0, 0, 0, 0, time.UTC)
}

// Holiday implements Calendar.
func (n *Node) Holiday(t time.Time) (string, bool) {
	y, m, d := t.In(n.zone).Date()
	return n.holidayOn(date(y, int(m), d))
}

func (n *Node) holidayOn(day time.Time) (string, bool) {
	for _, h := range n.holidays {
		var first time.Time
		switch {
		case h.easter:
			month, d := easterSunday(day.Year())
			first = date(day.Year(), month, d+h.offset)
		case h.year == 0:
			first = date(day.Year(), h.month, h.day)
			if first.Day() != h.day { // 29 February
				continue
			}
		default:
			first = date(h.year, h.month, h.day)
		}
		if day.Equal(first) || day.After(first) && !day.After(h.until) {
			return h.name, true
		}
	}
	return "", false
}

// Workday implements Calendar.
func (n *Node) Workday(t time.Time) bool {
	t = t.In(n.zone)
	_, free := n.Holiday(t)
	return n.workdays[t.Weekday()] && !free
}

// on returns the shift of r that begins on day; false if there is none.
func (n *Node) on(r row, day time.Time) (Shift, bool) {
	if !r.days[day.Weekday()] {
		return Shift{}, false
	}
	if _, free := n.holidayOn(day); free && !r.holidays {
		return Shift{}, false
	}
	y, m, d := day.Date()
	end := d
	if r.end <= r.start {
		end++
	}
	return Shift{r.name, time.Date(y, m, d, 0, r.start, 0, 0, n.zone), time.Date(y, m, end, 0, r.end, 0, 0, n.zone)}, true
}

func (n *Node) dayOf(t time.Time, later int) time.Time {
	y, m, d := t.In(n.zone).Date()
	return date(y, int(m), d+later)
}

// ShiftAt implements Calendar.
func (n *Node) ShiftAt(t time.Time) (Shift, bool) {
	in := func(s Shift) bool { return !t.Before(s.Start) && t.Before(s.End) }
	for _, s := range slices.Backward(n.extra) {
		if in(s) {
			return s, true
		}
	}
	for _, r := range n.shifts {
		for _, later := range []int{0, -1} {
			if s, ok := n.on(r, n.dayOf(t, later)); ok && in(s) {
				return s, true
			}
		}
	}
	return Shift{}, false
}

// NextShift implements Calendar.
func (n *Node) NextShift(t time.Time, ends bool, name string) (next Shift, found bool) {
	at := func(s Shift) time.Time {
		if ends {
			return s.End
		}
		return s.Start
	}
	take := func(s Shift) {
		if (name == "" || s.Name == name) && at(s).After(t) && (!found || at(s).Before(at(next))) {
			next, found = s, true
		}
	}
	for _, s := range n.extra {
		take(s)
	}
	planned := false
	for later := -2; later < searchDays; later++ {
		// Shifts that begin a day later can still end earlier.
		last := planned
		for _, r := range n.shifts {
			if s, ok := n.on(r, n.dayOf(t, later)); ok && (name == "" || r.name == name) {
				take(s)
				planned = planned || at(s).After(t)
			}
		}
		if last {
			break
		}
	}
	return next, found
}

// HasShift implements Calendar.
func (n *Node) HasShift(name string) bool {
	return slices.ContainsFunc(n.shifts, func(r row) bool { return r.name == name }) || slices.ContainsFunc(n.extra, func(s Shift) bool { return s.Name == name })
}

// Zone returns the time zone of that name, "" for that of the server.
func Zone(name string) (*time.Location, error) {
	if name = strings.TrimSpace(name); name == "" {
		return time.Local, nil
	}
	zone, err := time.LoadLocation(name)
	if err != nil {
		return nil, fmt.Errorf("%q is not a time zone like Europe/Zurich", name)
	}
	return zone, nil
}

// ZoneProperty is the choice of a time zone.
func ZoneProperty(order int) registry.Property {
	return registry.Property{Type: "string", Default: "", Label: "Time zone", Placeholder: "Europe/Zurich", Order: order, Widget: registry.WidgetText,
		Description: "Empty: that of the server"}
}

var (
	easterForm = regexp.MustCompile(`^easter(?:\s*([+-])\s*(\d{1,3}))?$`)
	yearlyForm = regexp.MustCompile(`^(\d{2})-(\d{2})$`)
)

func parseHoliday(name, day, until string) (holiday, error) {
	h := holiday{name: name}
	day = strings.ToLower(day)
	switch m, y := easterForm.FindStringSubmatch(day), yearlyForm.FindStringSubmatch(day); {
	case m != nil:
		h.easter = true
		h.offset, _ = strconv.Atoi(m[1] + m[2])
	case y != nil:
		h.month, _ = strconv.Atoi(y[1])
		h.day, _ = strconv.Atoi(y[2])
		if d := date(2024, h.month, h.day); int(d.Month()) != h.month || d.Day() != h.day { // a leap year
			return h, fmt.Errorf("%q is not a day of the year", day)
		}
	default:
		d, err := time.Parse(time.DateOnly, day)
		if err != nil {
			return h, fmt.Errorf("%q is not a day like 2027-12-24, 12-25 or easter+1", day)
		}
		h.year, h.month, h.day = d.Year(), int(d.Month()), d.Day()
		if until != "" {
			if h.until, err = time.Parse(time.DateOnly, until); err != nil {
				return h, fmt.Errorf("%q is not a day like 2027-12-24", until)
			}
			if h.until.Before(d) {
				return h, errors.New("it ends before it begins")
			}
		}
		return h, nil
	}
	if until != "" {
		return h, errors.New("only a day with a year can have a last day")
	}
	return h, nil
}

func item(raw any) base.Config {
	m, _ := raw.(map[string]any)
	return m
}

func text(c base.Config, key string) string { return strings.TrimSpace(c.String(key, "")) }

// SetConfig implements registry.Node.
func (n *Node) SetConfig(config map[string]any) error {
	c := base.Config(config)
	*n = Node{}
	var err error
	if n.zone, err = Zone(c.String("zone", "")); err != nil {
		return fmt.Errorf("work-calendar: %w", err)
	}
	if n.workdays, err = base.ParseWeekdays(c.String("workdays", "1-5")); err != nil {
		return fmt.Errorf("work-calendar: the days of work: %w", err)
	}
	for i, raw := range c.Slice("holidays") {
		r := item(raw)
		h, err := parseHoliday(text(r, "name"), text(r, "day"), text(r, "until"))
		if err != nil {
			return fmt.Errorf("work-calendar: holiday %d: %w", i+1, err)
		}
		n.holidays = append(n.holidays, h)
	}
	for i, raw := range c.Slice("shifts") {
		r := item(raw)
		s := row{name: text(r, "name"), holidays: r.Bool("holidays", false)}
		wrap := func(err error) error { return fmt.Errorf("work-calendar: shift %d: %w", i+1, err) }
		if s.name == "" {
			return wrap(errors.New("it has no name"))
		}
		if s.days, err = base.ParseWeekdays(r.String("days", "1-5")); err != nil {
			return wrap(err)
		}
		if s.start, err = base.ParseClock(r.String("from", "06:00")); err != nil {
			return wrap(err)
		}
		if s.end, err = base.ParseClock(r.String("to", "14:00")); err != nil {
			return wrap(err)
		}
		n.shifts = append(n.shifts, s)
	}
	for i, raw := range c.Slice("extra") {
		r := item(raw)
		s := Shift{Name: text(r, "name")}
		wrap := func(err error) error { return fmt.Errorf("work-calendar: extra shift %d: %w", i+1, err) }
		if s.Name == "" {
			return wrap(errors.New("it has no name"))
		}
		if s.Start, err = moment(text(r, "from"), n.zone); err != nil {
			return wrap(err)
		}
		if s.End, err = moment(text(r, "to"), n.zone); err != nil {
			return wrap(err)
		}
		if !s.End.After(s.Start) {
			return wrap(errors.New("it ends before it begins"))
		}
		n.extra = append(n.extra, s)
	}
	return nil
}

func moment(s string, zone *time.Location) (time.Time, error) {
	t, err := time.ParseInLocation("2006-01-02 15:04", strings.Replace(s, "T", " ", 1), zone)
	if err != nil {
		return t, fmt.Errorf("%q is not a time like 2027-01-09 06:00", s)
	}
	return t, nil
}

func init() {
	const clockPattern = `^([01]?\d|2[0-3]):[0-5]\d$`
	name := registry.Property{Type: "string", Default: "", Label: "Name", Order: 1, Widget: registry.WidgetText}
	err := registry.GetGlobalRegistry().RegisterFactory("work-calendar", func() registry.Node { return &Node{zone: time.Local} }, registry.NodeMetadata{
		ID:          "work-calendar",
		Type:        "work-calendar",
		Name:        "Work Calendar",
		Description: "Days of work, holidays and shifts",
		Category:    "config",
		Inputs:      []registry.Port{},
		Outputs:     []registry.Port{},
		ConfigSchema: registry.Schema{Properties: map[string]registry.Property{
			"zone":     ZoneProperty(1),
			"workdays": {Type: "string", Default: "1-5", Label: "Days of work", Order: 2, Widget: registry.WidgetWeekdays},
			"holidays": {Type: "array", Default: []any{}, Label: "Holidays", Order: 3, Widget: registry.WidgetList, Items: &registry.Schema{Properties: map[string]registry.Property{
				"name":  name,
				"day":   {Type: "string", Default: "", Label: "Day", Placeholder: "12-25, easter+1 or 2027-12-24", Order: 2, Widget: registry.WidgetText},
				"until": {Type: "string", Default: "", Label: "Until and including", Placeholder: "2028-01-02, only with a year", Order: 3, Widget: registry.WidgetText},
			}}},
			"shifts": {Type: "array", Default: []any{}, Label: "Shifts", Order: 4, Widget: registry.WidgetList, Description: "The first one that fits counts", Items: &registry.Schema{Properties: map[string]registry.Property{
				"name":     name,
				"days":     {Type: "string", Default: "1-5", Label: "Begins on", Order: 2, Widget: registry.WidgetWeekdays},
				"from":     {Type: "string", Default: "06:00", Label: "From", Pattern: clockPattern, Order: 3, Widget: registry.WidgetTime},
				"to":       {Type: "string", Default: "14:00", Label: "Until", Pattern: clockPattern, Order: 4, Widget: registry.WidgetTime},
				"holidays": {Type: "boolean", Default: false, Label: "On holidays, too", Order: 5, Widget: registry.WidgetBoolean},
			}}},
			"extra": {Type: "array", Default: []any{}, Label: "Extra shifts", Order: 5, Widget: registry.WidgetList, Description: "Once; they win over the others", Items: &registry.Schema{Properties: map[string]registry.Property{
				"name": name,
				"from": {Type: "string", Default: "", Label: "From", Placeholder: "2027-01-09 06:00", Order: 2, Widget: registry.WidgetText},
				"to":   {Type: "string", Default: "", Label: "Until", Placeholder: "2027-01-09 14:00", Order: 3, Widget: registry.WidgetText},
			}}},
		}},
		Help: "**When the plant works.** The nodes `scheduler` and `shift` use it. Set it to *all flows* to have one calendar for everything.\n\n" +
			"**Holidays.** `12-25` is that day each year, `2027-12-24` once, on request until another day. `easter+1` counts from Easter Sunday (western churches): `easter-2` is Good Friday, `easter+1` Easter Monday, `easter+39` Ascension Day, `easter+50` Whit Monday, `easter+60` Corpus Christi.\n\n" +
			"**Shifts.** A shift that ends at or before the time it begins ends on the next day. It belongs to the day on which it begins: the night shift from Friday to Saturday is one of Friday, and it takes place if Friday is no holiday. The same time twice is a whole day.\n\n" +
			"**Extra shifts** are single ones, such as a Saturday, also on a holiday.\n\n" +
			"When the clocks change, a shift is an hour shorter or longer. A change of the calendar needs a deploy.",
		Icon: "calendar-clock",
		Tags: []string{"config", "calendar", "shift", "holiday", "time", "plan"},
	})
	if err != nil {
		panic(err)
	}
}
