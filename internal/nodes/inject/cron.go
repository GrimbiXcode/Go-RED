package inject

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Cron is a parsed cron expression with the syntax of cronosjs, the cron
// library of Node-RED's inject node:
//
//	[second] minute hour day-of-month month day-of-week [year]
//
// Five fields; six with a leading seconds field; seven with a trailing year
// field. Or one of @yearly, @annually, @monthly, @weekly, @daily, @midnight
// and @hourly. Every field takes "*", numbers, ranges "a-b", lists "a,b" and
// steps "*/n", "a/n" and "a-b/n"; month and weekday also take English
// three-letter names (JAN, MON), and weekday 7 is Sunday like 0. Ranges
// wrap around in the cyclic fields (second, minute, hour, month, weekday):
// FRI-MON is Fri, Sat, Sun, Mon.
//
// The day fields add, as cronosjs does:
//
//   - "?" for "*";
//   - day of month: L (the last day), LW (the last weekday, Mon-Fri) and a
//     suffix W on any expression (the nearest weekday in the same month:
//     15W, *W, 5-12W);
//   - day of week: a suffix L on any expression (the last such weekday of
//     the month: 5L, FRIL, *L) and #n with n from 1 to 5 (the n-th such
//     weekday: TUE#3, *#2).
//
// Day of month and day of week combine as a union of everything both list;
// "*" in a list there means nothing, and only both fields "*" select every
// day.
//
// The implementation is small and self-contained on purpose (see
// docs/NODE_RED_PARITY_PLAN.md, phase 3): the inject node needs Next and
// nothing else, the widely used Go cron libraries bundle a scheduler with
// its own goroutines and clock (which would make the node untestable with
// an injected clock), and none of them knows cronosjs's day syntax.
type Cron struct {
	second, minute, hour, month uint64
	// years is nil for every year.
	years []cronItem

	// allDays is "*" (or "?") in both day fields.
	allDays bool
	// dom: days of month (bits 1-31); nearest: days whose nearest weekday
	// matches (W); dow: weekdays (bits 0-6); lastDow: weekdays matching on
	// their last occurrence (L); nth[n]: weekdays matching on their n-th
	// occurrence (#n).
	dom, nearest         uint64
	lastDay, lastWeekday bool
	dow, lastDow         uint64
	nth                  [6]uint64
}

// cronItem is one item of a field list: a range with a step. A missing
// range is the whole field ("*"); to < 0 is "from the start to the end".
type cronItem struct {
	from, to int
	hasRange bool
	step     int
}

// any reports a plain "*", which the day fields leave out.
func (it cronItem) any() bool { return !it.hasRange && it.step == 1 }

// bits sets the values of it in a field from first to last; a range
// running backwards wraps around (cyclic fields only get past parsing with
// one).
func (it cronItem) bits(first, last int) uint64 {
	start, end := first, last
	if it.hasRange {
		start = it.from
		if it.to >= 0 {
			end = it.to
		}
	}
	size := last - first + 1
	length := end - start
	if end < start {
		length = last - start + (end - first) + 1
	}
	var bits uint64
	for i := 0; i <= length/it.step; i++ {
		bits |= 1 << uint(first+(start-first+it.step*i)%size)
	}
	return bits
}

var (
	cronItemPattern = regexp.MustCompile(`^(?:(\*)|([0-9]+)|([0-9]+)-([0-9]+))(?:/([1-9][0-9]*))?$`)
	monthNames      = []string{"jan", "feb", "mar", "apr", "may", "jun", "jul", "aug", "sep", "oct", "nov", "dec"}
	weekdayNames    = []string{"sun", "mon", "tue", "wed", "thu", "fri", "sat"}
	monthName       = regexp.MustCompile(strings.Join(monthNames, "|"))
	weekdayName     = regexp.MustCompile(strings.Join(weekdayNames, "|"))
	nthOfMonth      = regexp.MustCompile(`^[1-5]$`)

	predefinedCron = map[string]string{
		"@yearly":   "0 0 0 1 1 * *",
		"@annually": "0 0 0 1 1 * *",
		"@monthly":  "0 0 0 1 * * *",
		"@weekly":   "0 0 0 * * 0 *",
		"@daily":    "0 0 0 * * * *",
		"@midnight": "0 0 0 * * * *",
		"@hourly":   "0 0 * * * * *",
	}
)

// maxCronYear is the last year cronosjs accepts.
const maxCronYear = 275759

// parseCronItem parses one list item of a field with values from first to
// last; cyclic allows ranges that wrap around, sunday folds 7 onto 0.
func parseCronItem(s string, first, last int, cyclic, sunday bool) (cronItem, error) {
	m := cronItemPattern.FindStringSubmatch(s)
	if m == nil {
		return cronItem{}, fmt.Errorf("invalid item %q", s)
	}
	it := cronItem{step: 1, to: -1}
	if m[5] != "" {
		n, err := strconv.Atoi(m[5])
		if err != nil {
			return cronItem{}, fmt.Errorf("invalid step in %q", s)
		}
		it.step = n
	}
	value := func(v string) (int, error) {
		n, err := strconv.Atoi(v)
		if err == nil && sunday && n == 7 {
			n = 0
		}
		if err != nil || n < first || n > last {
			return 0, fmt.Errorf("value %s in %q out of range %d-%d", v, s, first, last)
		}
		return n, nil
	}
	var err error
	switch {
	case m[2] != "":
		it.hasRange = true
		if it.from, err = value(m[2]); err != nil {
			return cronItem{}, err
		}
		if m[5] == "" {
			it.to = it.from
		}
	case m[3] != "":
		it.hasRange = true
		if it.from, err = value(m[3]); err != nil {
			return cronItem{}, err
		}
		if it.to, err = value(m[4]); err != nil {
			return cronItem{}, err
		}
		if it.to < it.from && !cyclic {
			return cronItem{}, fmt.Errorf("range %q runs backwards", s)
		}
	}
	return it, nil
}

// parseCronField parses a plain field into a bit set.
func parseCronField(s string, first, last int) (uint64, error) {
	var bits uint64
	for _, part := range strings.Split(s, ",") {
		it, err := parseCronItem(part, first, last, true, false)
		if err != nil {
			return 0, err
		}
		bits |= it.bits(first, last)
	}
	return bits, nil
}

// ParseCron parses a cron expression (see Cron).
func ParseCron(expr string) (*Cron, error) {
	c, err := parseCron(expr)
	if err != nil {
		return nil, fmt.Errorf("cron: %q: %w", expr, err)
	}
	return c, nil
}

func parseCron(expr string) (*Cron, error) {
	lower := strings.ToLower(strings.TrimSpace(expr))
	if p, ok := predefinedCron[lower]; ok {
		lower = p
	}
	fields := strings.Fields(lower)
	switch len(fields) {
	case 5:
		fields = append([]string{"0"}, fields...)
		fields = append(fields, "*")
	case 6:
		fields = append(fields, "*")
	case 7:
	default:
		return nil, fmt.Errorf("needs 5 to 7 fields, has %d", len(fields))
	}
	c := &Cron{}
	var err error
	if c.second, err = parseCronField(fields[0], 0, 59); err != nil {
		return nil, err
	}
	if c.minute, err = parseCronField(fields[1], 0, 59); err != nil {
		return nil, err
	}
	if c.hour, err = parseCronField(fields[2], 0, 23); err != nil {
		return nil, err
	}
	months := monthName.ReplaceAllStringFunc(fields[4], func(m string) string {
		return strconv.Itoa(indexOf(monthNames, m) + 1)
	})
	if c.month, err = parseCronField(months, 1, 12); err != nil {
		return nil, err
	}
	if err = c.parseDays(fields[3], fields[5]); err != nil {
		return nil, err
	}
	if fields[6] != "*" {
		for _, part := range strings.Split(fields[6], ",") {
			it, err := parseCronItem(part, 0, maxCronYear, false, false)
			if err != nil {
				return nil, err
			}
			c.years = append(c.years, it)
		}
	}
	return c, nil
}

func indexOf(list []string, s string) int {
	for i, v := range list {
		if v == s {
			return i
		}
	}
	return -1
}

// parseDays parses the day-of-month and day-of-week fields together, as
// they combine.
func (c *Cron) parseDays(domField, dowField string) error {
	domAny, dowAny := 0, 0
	domItems := strings.Split(domField, ",")
	for _, item := range domItems {
		if item == "?" {
			item = "*"
		}
		switch {
		case item == "l":
			c.lastDay = true
		case item == "lw":
			c.lastWeekday = true
		case strings.HasSuffix(item, "w"):
			it, err := parseCronItem(strings.TrimSuffix(item, "w"), 1, 31, false, false)
			if err != nil {
				return err
			}
			c.nearest |= it.bits(1, 31)
		default:
			it, err := parseCronItem(item, 1, 31, false, false)
			if err != nil {
				return err
			}
			if it.any() {
				domAny++
				continue
			}
			c.dom |= it.bits(1, 31)
		}
	}
	dowField = weekdayName.ReplaceAllStringFunc(dowField, func(m string) string {
		return strconv.Itoa(indexOf(weekdayNames, m))
	})
	dowItems := strings.Split(dowField, ",")
	weekday := func(s string) (cronItem, error) { return parseCronItem(s, 0, 6, true, true) }
	for _, item := range dowItems {
		if item == "?" {
			item = "*"
		}
		hash := strings.LastIndex(item, "#")
		switch {
		case strings.HasSuffix(item, "l"):
			it, err := weekday(strings.TrimSuffix(item, "l"))
			if err != nil {
				return err
			}
			c.lastDow |= it.bits(0, 6)
		case hash >= 0:
			n := item[hash+1:]
			if !nthOfMonth.MatchString(n) {
				return fmt.Errorf("nth of month in %q must be 1-5", item)
			}
			it, err := weekday(item[:hash])
			if err != nil {
				return err
			}
			c.nth[n[0]-'0'] |= it.bits(0, 6)
		default:
			it, err := weekday(item)
			if err != nil {
				return err
			}
			if it.any() {
				dowAny++
				continue
			}
			c.dow |= it.bits(0, 6)
		}
	}
	c.allDays = len(domItems) == 1 && domAny == 1 && len(dowItems) == 1 && dowAny == 1
	return nil
}

func has(bits uint64, v int) bool { return bits&(1<<uint(v)) != 0 }

// daysIn is the number of days of t's month.
func daysIn(t time.Time) int {
	return time.Date(t.Year(), t.Month()+1, 0, 0, 0, 0, 0, time.UTC).Day()
}

// nearestWeekday is the weekday (Mon-Fri) nearest to day in t's month,
// staying in that month; days past its end count as its last day.
func nearestWeekday(t time.Time, day, last int) int {
	if day > last {
		day = last
	}
	first := int(time.Date(t.Year(), t.Month(), 1, 0, 0, 0, 0, time.UTC).Weekday())
	switch (day + first - 1) % 7 {
	case 0:
		day++
	case 6:
		day--
	}
	if day < 1 {
		return day + 3
	}
	if day > last {
		return day - 3
	}
	return day
}

// dayMatches reports whether t's day is selected by the day fields.
func (c *Cron) dayMatches(t time.Time) bool {
	if c.allDays {
		return true
	}
	day, wd, last := t.Day(), int(t.Weekday()), daysIn(t)
	switch {
	case has(c.dom, day), has(c.dow, wd):
		return true
	case c.lastDay && day == last:
		return true
	case c.lastWeekday && nearestWeekday(t, last, last) == day:
		return true
	case has(c.lastDow, wd) && day+7 > last:
		return true
	}
	if n := (day-1)/7 + 1; has(c.nth[n], wd) {
		return true
	}
	for d := 1; c.nearest>>uint(d) != 0; d++ {
		if has(c.nearest, d) && nearestWeekday(t, d, last) == day {
			return true
		}
	}
	return false
}

// nextYear is the first selected year from y on, or -1.
func (c *Cron) nextYear(y int) int {
	if c.years == nil {
		return y
	}
	best := -1
	for _, it := range c.years {
		var cand int
		switch {
		case it.any():
			cand = y
		case it.hasRange && it.to == it.from:
			cand = it.from
			if cand < y {
				continue
			}
		default:
			start, end := 1970, maxCronYear
			if it.hasRange {
				start = it.from
				if it.to >= 0 {
					end = it.to
				}
			}
			cand = start
			if start <= y {
				cand = start + (y-start+it.step-1)/it.step*it.step
			}
			if cand > end {
				continue
			}
		}
		if best < 0 || cand < best {
			best = cand
		}
	}
	return best
}

// cronSearchYears bounds the search of Next for a matching date: more than
// the eight years between two 29 Februaries.
const cronSearchYears = 9

// Next returns the first time strictly after t that matches, in t's
// location, or the zero time if there is none (no selected year is left,
// or no date within cronSearchYears of a selected year matches, as for 31
// February).
func (c *Cron) Next(t time.Time) time.Time {
	loc := t.Location()
	t = t.Truncate(time.Second).Add(time.Second)
	limit := t.AddDate(cronSearchYears, 0, 0)

	for t.Before(limit) {
		if y := c.nextYear(t.Year()); y != t.Year() {
			if y < 0 {
				return time.Time{}
			}
			t = time.Date(y, 1, 1, 0, 0, 0, 0, loc)
			limit = t.AddDate(cronSearchYears, 0, 0)
			continue
		}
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
