package base

import (
	"fmt"
	"strconv"
	"strings"
	"time"
)

// ParseClock parses "08:00" to minutes.
func ParseClock(s string) (int, error) {
	t, err := time.Parse("15:04", strings.TrimSpace(s))
	if err != nil {
		return 0, fmt.Errorf("%q is not a time like 08:00", s)
	}
	return t.Hour()*60 + t.Minute(), nil
}

// ParseWeekdays parses the list of the weekdays widget: "*", "1-5" or "0,6". The
// result is by time.Weekday.
func ParseWeekdays(list string) (out [7]bool, err error) {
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
