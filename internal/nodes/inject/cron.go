package inject

import (
	"fmt"
	"strconv"
	"strings"
	"time"
)

// Cron is a parsed cron expression. It understands what Node-RED's inject
// node writes and what its crontab field accepts in practice:
//
//	[second] minute hour day-of-month month day-of-week
//
// Five fields, or six with a leading seconds field (as cronosjs, Node-RED's
// cron library, allows). Every field takes "*", "?" (same as "*"), numbers,
// ranges "a-b", lists "a,b" and steps "*/n" or "a-b/n"; month and weekday
// also take English three-letter names (JAN, MON). Weekday 7 is Sunday like
// 0. As in Vixie cron, when both day-of-month and day-of-week are
// restricted a day matches if either matches. Not supported: L, W, # and
// the year field.
//
// The implementation is small and self-contained on purpose (see
// docs/NODE_RED_PARITY_PLAN.md, phase 3): the inject node needs Next and
// nothing else, the widely used Go cron libraries bundle a scheduler with
// its own goroutines and clock (which would make the node untestable with
// an injected clock), and the most common one has not been maintained for
// years.
type Cron struct {
	second, minute, hour, dom, month, dow uint64
	// domStar and dowStar record an unrestricted field ("*" or "?"), which
	// decides how day-of-month and day-of-week combine.
	domStar, dowStar bool
}

type cronField struct {
	min, max int
	names    map[string]int
}

var (
	fieldSecond = cronField{min: 0, max: 59}
	fieldMinute = cronField{min: 0, max: 59}
	fieldHour   = cronField{min: 0, max: 23}
	fieldDom    = cronField{min: 1, max: 31}
	fieldMonth  = cronField{min: 1, max: 12, names: map[string]int{
		"jan": 1, "feb": 2, "mar": 3, "apr": 4, "may": 5, "jun": 6,
		"jul": 7, "aug": 8, "sep": 9, "oct": 10, "nov": 11, "dec": 12,
	}}
	// Weekday allows 7 (Sunday) and folds it onto 0 after parsing.
	fieldDow = cronField{min: 0, max: 7, names: map[string]int{
		"sun": 0, "mon": 1, "tue": 2, "wed": 3, "thu": 4, "fri": 5, "sat": 6,
	}}
)

// ParseCron parses a cron expression (see Cron).
func ParseCron(expr string) (*Cron, error) {
	fields := strings.Fields(expr)
	switch len(fields) {
	case 5:
		fields = append([]string{"0"}, fields...)
	case 6:
	default:
		return nil, fmt.Errorf("cron: %q needs 5 or 6 fields, has %d", expr, len(fields))
	}
	c := &Cron{}
	var err error
	parse := func(dst *uint64, s string, f cronField, star *bool) {
		if err != nil {
			return
		}
		var all bool
		*dst, all, err = f.parse(s)
		if star != nil {
			*star = all
		}
	}
	parse(&c.second, fields[0], fieldSecond, nil)
	parse(&c.minute, fields[1], fieldMinute, nil)
	parse(&c.hour, fields[2], fieldHour, nil)
	parse(&c.dom, fields[3], fieldDom, &c.domStar)
	parse(&c.month, fields[4], fieldMonth, nil)
	parse(&c.dow, fields[5], fieldDow, &c.dowStar)
	if err != nil {
		return nil, fmt.Errorf("cron: %q: %w", expr, err)
	}
	if c.dow&(1<<7) != 0 {
		c.dow = c.dow&^(1<<7) | 1
	}
	return c, nil
}

// parse turns one field into a bit set; all reports "*" or "?".
func (f cronField) parse(s string) (uint64, bool, error) {
	if s == "*" || s == "?" {
		return f.span(f.min, f.max, 1), true, nil
	}
	var bits uint64
	for _, part := range strings.Split(s, ",") {
		rng, stepStr, hasStep := strings.Cut(part, "/")
		step := 1
		if hasStep {
			n, err := strconv.Atoi(stepStr)
			if err != nil || n < 1 {
				return 0, false, fmt.Errorf("invalid step %q", part)
			}
			step = n
		}
		lo, hi := f.min, f.max
		switch {
		case rng == "*" || rng == "?":
		default:
			a, b, isRange := strings.Cut(rng, "-")
			var err error
			if lo, err = f.value(a); err != nil {
				return 0, false, err
			}
			hi = lo
			if isRange {
				if hi, err = f.value(b); err != nil {
					return 0, false, err
				}
			} else if hasStep {
				// "5/15" means from 5 to the end in steps of 15.
				hi = f.max
			}
			if hi < lo {
				return 0, false, fmt.Errorf("range %q runs backwards", rng)
			}
		}
		bits |= f.span(lo, hi, step)
	}
	return bits, false, nil
}

func (f cronField) value(s string) (int, error) {
	if v, ok := f.names[strings.ToLower(s)]; ok {
		return v, nil
	}
	n, err := strconv.Atoi(s)
	if err != nil {
		return 0, fmt.Errorf("invalid value %q", s)
	}
	if n < f.min || n > f.max {
		return 0, fmt.Errorf("value %d out of range %d-%d", n, f.min, f.max)
	}
	return n, nil
}

func (cronField) span(lo, hi, step int) uint64 {
	var bits uint64
	for i := lo; i <= hi; i += step {
		bits |= 1 << uint(i)
	}
	return bits
}

func has(bits uint64, v int) bool { return bits&(1<<uint(v)) != 0 }

// dayMatches applies the Vixie cron rule for day-of-month and day-of-week.
func (c *Cron) dayMatches(t time.Time) bool {
	dom, dow := has(c.dom, t.Day()), has(c.dow, int(t.Weekday()))
	if c.domStar || c.dowStar {
		return dom && dow
	}
	return dom || dow
}

// Next returns the first time strictly after t that matches, in t's
// location, or the zero time if there is none within five years (an
// impossible date such as 31 February).
func (c *Cron) Next(t time.Time) time.Time {
	loc := t.Location()
	t = t.Truncate(time.Second).Add(time.Second)
	limit := t.AddDate(5, 0, 0)

	for t.Before(limit) {
		if !has(c.month, int(t.Month())) {
			t = time.Date(t.Year(), t.Month()+1, 1, 0, 0, 0, 0, loc)
			continue
		}
		if !c.dayMatches(t) {
			t = time.Date(t.Year(), t.Month(), t.Day()+1, 0, 0, 0, 0, loc)
			continue
		}
		if !has(c.hour, t.Hour()) {
			// Step by absolute time to the next full hour: wall-clock
			// arithmetic would loop when daylight saving folds an hour back.
			t = t.Add(time.Duration(60-t.Minute())*time.Minute - time.Duration(t.Second())*time.Second)
			continue
		}
		if !has(c.minute, t.Minute()) {
			t = t.Add(time.Duration(60-t.Second()) * time.Second)
			continue
		}
		if !has(c.second, t.Second()) {
			t = t.Add(time.Second)
			continue
		}
		return t
	}
	return time.Time{}
}
