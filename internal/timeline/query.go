package timeline

import (
	"database/sql"
	"errors"
	"math"
	"time"
)

// Numbers are the values of a time range, condensed to buckets. Where Mean
// is NaN nothing is known until the next entry.
type Numbers struct {
	Times          []int64 // ms since 1970
	Mean, Min, Max []float64
}

func (n *Numbers) add(t int64, mean, low, high float64) {
	n.Times, n.Mean, n.Min, n.Max = append(n.Times, t), append(n.Mean, mean), append(n.Min, low), append(n.Max, high)
}

func (n *Numbers) gap(t int64) { n.add(t, math.NaN(), math.NaN(), math.NaN()) }

// Numbers returns the history of a number in at most about this many
// buckets. longest is how long a value holds without a new one; 0 means for
// as long as the point has a writer.
func (s *Store) Numbers(path string, from, to time.Time, buckets int, longest time.Duration) (Numbers, error) {
	s.flush()
	var out Numbers
	id, err := s.id(path)
	if err != nil || id == 0 {
		return out, err
	}
	a, b := from.UnixMilli(), to.UnixMilli()
	table, step := "coarse", coarseStep
	if to.Sub(from) <= fineSpan {
		table, step = "fine", fineStep
	}
	if n := (b - a + int64(buckets)*step - 1) / (int64(buckets) * step); n > 1 {
		step *= n
	}
	marks, err := s.marks(id, a, b)
	if err != nil {
		return out, err
	}
	// broken says whether the value of t1 did not hold until t2.
	broken := func(t1, t2 int64) bool {
		if t2-t1 <= step {
			return false
		}
		for len(marks) > 0 && marks[0] < t1 {
			marks = marks[1:]
		}
		return len(marks) > 0 && marks[0] <= t2 || longest > 0 && t2-t1 > longest.Milliseconds()+step
	}

	// The value from before the range holds until the first one in it.
	var last int64
	var mean float64
	have := false
	err = s.db.QueryRow("SELECT t, sum / n FROM coarse WHERE series = ? AND t < ? ORDER BY t DESC LIMIT 1", id, a).Scan(&last, &mean)
	switch {
	case err == nil:
		if have = !broken(last, a); have {
			out.add(a, mean, mean, mean)
			last = a
		}
	case !errors.Is(err, sql.ErrNoRows):
		return out, err
	}

	rows, err := s.db.Query("SELECT t / ?1 * ?1 AS b, min(min), max(max), sum(sum) / sum(n) FROM "+table+" WHERE series = ?2 AND t >= ?3 AND t <= ?4 GROUP BY b ORDER BY b", step, id, a, b)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		var t int64
		var low, high float64
		if err := rows.Scan(&t, &low, &high, &mean); err != nil {
			return out, err
		}
		t = max(t, a)
		if have && t == a {
			out = Numbers{}
		} else if have && broken(last, t) {
			out.gap(last + 1)
		}
		out.add(t, mean, low, high)
		last, have = t, true
	}
	if err := rows.Err(); err != nil {
		return out, err
	}
	if have && b > last {
		if broken(last, b) {
			out.gap(last + 1)
		} else {
			out.add(b, mean, mean, mean)
		}
	}
	return out, nil
}

// Span is a time in which a boolean had one value.
type Span struct {
	From, To int64 // ms since 1970
	On       bool
}

// maxSpans is how many spans a query returns before short ones are left out.
const maxSpans = 1000

// Spans returns the history of a boolean. Times in which nothing is known
// are left out. on is how long it was true.
func (s *Store) Spans(path string, from, to time.Time) (spans []Span, on time.Duration, err error) {
	s.flush()
	id, err := s.id(path)
	if err != nil || id == 0 {
		return nil, 0, err
	}
	a, b := from.UnixMilli(), to.UnixMilli()
	rows, err := s.db.Query("SELECT t, v FROM changes WHERE series = ?1 AND t <= ?3 AND t >= ifnull((SELECT max(t) FROM changes WHERE series = ?1 AND t <= ?2), 0) ORDER BY t", id, a, b)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	var state sql.NullBool
	var since int64
	add := func(until int64) {
		if !state.Valid || until <= since {
			return
		}
		if state.Bool {
			on += time.Duration(until-since) * time.Millisecond
		}
		if n := len(spans); n > 0 && spans[n-1].To == since && spans[n-1].On == state.Bool {
			spans[n-1].To = until
			return
		}
		spans = append(spans, Span{From: since, To: until, On: state.Bool})
	}
	for rows.Next() {
		var t int64
		var v sql.NullBool
		if err := rows.Scan(&t, &v); err != nil {
			return nil, 0, err
		}
		t = max(t, a)
		add(t)
		state, since = v, t
	}
	if err := rows.Err(); err != nil {
		return nil, 0, err
	}
	add(b)
	if len(spans) > maxSpans {
		spans = condense(spans, (b-a)/maxSpans)
	}
	return spans, on, nil
}

// condense turns runs of spans that are too short to be seen into one of
// the value that prevailed.
func condense(in []Span, shortest int64) []Span {
	var out []Span
	add := func(x Span) {
		if n := len(out); n > 0 && out[n-1].To == x.From && out[n-1].On == x.On {
			out[n-1].To = x.To
			return
		}
		out = append(out, x)
	}
	for i := 0; i < len(in); {
		run, on := in[i], int64(0)
		for ; i < len(in) && in[i].From <= run.To; i++ {
			if i > 0 && in[i].From != run.From && (in[i].To-in[i].From >= shortest || run.To-run.From >= shortest) {
				break
			}
			run.To = in[i].To
			if in[i].On {
				on += in[i].To - in[i].From
			}
		}
		run.On = on*2 >= run.To-run.From
		add(run)
	}
	return out
}

func (s *Store) id(path string) (int64, error) {
	var id int64
	err := s.db.QueryRow("SELECT id FROM series WHERE path = ?", path).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	return id, err
}

// marks returns when the values ended, from the last one before a on.
func (s *Store) marks(id, a, b int64) ([]int64, error) {
	rows, err := s.db.Query("SELECT t FROM changes WHERE series = ?1 AND v IS NULL AND t <= ?3 AND t >= ifnull((SELECT max(t) FROM changes WHERE series = ?1 AND v IS NULL AND t <= ?2), 0) ORDER BY t", id, a, b)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []int64
	for rows.Next() {
		var t int64
		if err := rows.Scan(&t); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}
