package aggregate

import (
	"math"
	"slices"
	"time"
)

// The results.
const (
	fnAvg        = "avg"
	fnMin        = "min"
	fnMax        = "max"
	fnSum        = "sum"
	fnCount      = "count"
	fnFirst      = "first"
	fnLast       = "last"
	fnRange      = "range"
	fnStddev     = "stddev"
	fnMedian     = "median"
	fnPercentile = "percentile"
	fnAll        = "all"
)

// all are the results of fnAll, which needs no single values.
var all = []string{fnAvg, fnMin, fnMax, fnSum, fnCount, fnFirst, fnLast, fnStddev}

// needsValues says whether a result needs every value and not only sums.
func needsValues(fn string) bool { return fn == fnMedian || fn == fnPercentile }

// series is what is known of the values of one name in one window. The
// fields are exported because the state is kept as JSON.
type series struct {
	Count int     `json:"count"`
	Min   float64 `json:"min"`
	Max   float64 `json:"max"`
	First float64 `json:"first"`
	Last  float64 `json:"last"`
	// Sum and Rest are a sum that does not lose small values (Neumaier).
	Sum  float64 `json:"sum"`
	Rest float64 `json:"rest"`
	// Mean and Squares give the standard deviation (Welford).
	Mean    float64 `json:"mean"`
	Squares float64 `json:"squares"`
	// Values are all of them, if the result needs them.
	Values []float64 `json:"values,omitempty"`
}

func (s *series) add(v float64, keep bool) {
	if s.Count == 0 {
		s.Min, s.Max, s.First = v, v, v
	}
	s.Count++
	s.Min, s.Max, s.Last = min(s.Min, v), max(s.Max, v), v
	sum := s.Sum + v
	if math.Abs(s.Sum) >= math.Abs(v) {
		s.Rest += s.Sum - sum + v
	} else {
		s.Rest += v - sum + s.Sum
	}
	s.Sum = sum
	delta := v - s.Mean
	s.Mean += delta / float64(s.Count)
	s.Squares += delta * (v - s.Mean)
	if keep {
		s.Values = append(s.Values, v)
	}
}

func (s *series) result(fn string, percentile float64) float64 {
	switch fn {
	case fnAvg:
		return (s.Sum + s.Rest) / float64(s.Count)
	case fnMin:
		return s.Min
	case fnMax:
		return s.Max
	case fnSum:
		return s.Sum + s.Rest
	case fnCount:
		return float64(s.Count)
	case fnFirst:
		return s.First
	case fnLast:
		return s.Last
	case fnRange:
		return s.Max - s.Min
	case fnStddev:
		if s.Count < 2 {
			return 0
		}
		return math.Sqrt(s.Squares / float64(s.Count-1))
	case fnMedian:
		return quantile(s.Values, 0.5)
	case fnPercentile:
		return quantile(s.Values, percentile/100)
	}
	return math.NaN()
}

// quantile interpolates between the two nearest values.
func quantile(values []float64, q float64) float64 {
	sorted := slices.Sorted(slices.Values(values))
	at := q * float64(len(sorted)-1)
	low := int(math.Floor(at))
	if low+1 >= len(sorted) {
		return sorted[len(sorted)-1]
	}
	return sorted[low] + (at-float64(low))*(sorted[low+1]-sorted[low])
}

// span returns the window of a length that t is in. Windows start at
// midnight of t's time zone, so 15 minutes are 12:00, 12:15 and so on; the
// last one of a day ends at midnight in any case.
func span(t time.Time, length time.Duration) (start, end time.Time) {
	midnight, next := onWall(t, 0, 0), onWall(t, 1, 0)
	if length <= time.Hour {
		start = midnight.Add(t.Sub(midnight).Truncate(length))
		end = start.Add(length)
	} else {
		// By the clock on the wall, also on the days when it is changed.
		wall := time.Duration(t.Hour())*time.Hour + time.Duration(t.Minute())*time.Minute + time.Duration(t.Second())*time.Second
		at := wall.Truncate(length)
		start, end = onWall(t, 0, at), onWall(t, 0, at+length)
	}
	if end.After(next) {
		end = next
	}
	return start, end
}

// onWall is when the clock on the wall shows a time, some days after t. A
// time that comes twice is the first one; one that is skipped is when the
// clock goes on.
func onWall(t time.Time, days int, clock time.Duration) time.Time {
	y, m, d := t.Date()
	at := time.Date(y, m, d+days, 0, 0, int(clock/time.Second), 0, t.Location())
	want := time.Date(y, m, d+days, 0, 0, int(clock/time.Second), 0, time.UTC)
	shown := func(t time.Time) time.Time {
		return time.Date(t.Year(), t.Month(), t.Day(), t.Hour(), t.Minute(), t.Second(), 0, time.UTC)
	}
	if shown(at).Before(want) {
		return at.Add(time.Hour)
	}
	if earlier := at.Add(-time.Hour); shown(earlier).Equal(want) {
		return earlier
	}
	return at
}
