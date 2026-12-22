package timeline

import (
	"math"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/GrimbiXcode/Go-RED/internal/state"
)

// clock is a time the test sets. Its start lies on a 5 min border.
type clock struct{ t time.Time }

func (c *clock) now() time.Time { return c.t }

func (c *clock) step(d time.Duration) time.Time { c.t = c.t.Add(d); return c.t }

func openAt(t testing.TB, file string, c *clock) *Store {
	t.Helper()
	s, err := open(file, c.now)
	require.NoError(t, err)
	go s.run()
	return s
}

func setup(t testing.TB) (*Store, *clock, string) {
	c := &clock{time.Date(2026, 1, 10, 12, 0, 0, 0, time.UTC)}
	file := filepath.Join(t.TempDir(), "history #1.db")
	return openAt(t, file, c), c, file
}

func track(t testing.TB, s *Store, path string, days int) *Series {
	t.Helper()
	x, err := s.Track(path, days)
	require.NoError(t, err)
	x.SetActive(true, nil)
	return x
}

func gaps(n Numbers) (count int) {
	for _, v := range n.Mean {
		if math.IsNaN(v) {
			count++
		}
	}
	return count
}

func TestNumbersSurviveARestart(t *testing.T) {
	s, c, file := setup(t)
	x := track(t, s, "t", 30)
	from := c.t
	for i := range 360 { // an hour, every 10 s, with one spike
		v := 20.0
		if i == 100 {
			v = 90
		}
		x.Add(v, c.step(10*time.Second))
	}
	before, err := s.Numbers("t", from, c.t, 60, 0)
	require.NoError(t, err)
	assert.Zero(t, gaps(before))
	assert.LessOrEqual(t, len(before.Times), 62)
	high := 0.0
	for _, v := range before.Max {
		high = max(high, v)
	}
	assert.Equal(t, 90.0, high, "condensing keeps the spike")

	require.NoError(t, s.Close())
	s = openAt(t, file, c)
	defer s.Close()
	after, err := s.Numbers("t", from, c.t, 60, 0)
	require.NoError(t, err)
	assert.Equal(t, before, after)

	long, err := s.Numbers("t", c.t.AddDate(0, 0, -30), c.t, 300, 0)
	require.NoError(t, err)
	assert.Contains(t, long.Max, 90.0, "also in the rows of 5 min")
	none, err := s.Numbers("other", from, c.t, 60, 0)
	require.NoError(t, err)
	assert.Empty(t, none.Times)
}

func TestGaps(t *testing.T) {
	s, c, _ := setup(t)
	defer s.Close()
	from := c.t
	x := track(t, s, "t", 30)
	x.Add(1.0, c.t)
	// A deploy is no gap.
	x.SetActive(false, 1.0)
	c.step(5 * time.Second)
	x.SetActive(true, 1.0)
	x.Add(1.0, c.step(20*time.Minute))
	n, err := s.Numbers("t", from, c.t, 100, 0)
	require.NoError(t, err)
	assert.Zero(t, gaps(n), "a value holds until the next one")
	n, err = s.Numbers("t", from, c.t, 100, 5*time.Minute)
	require.NoError(t, err)
	assert.Equal(t, 1, gaps(n), "but not longer than expected")

	// A stopped flow is.
	x.SetActive(false, 1.0)
	c.step(time.Hour)
	n, err = s.Numbers("t", from, c.t, 100, 0)
	require.NoError(t, err)
	assert.Equal(t, 1, gaps(n))
	assert.True(t, math.IsNaN(n.Mean[len(n.Mean)-1]), "nothing is claimed up to now")
	x.SetActive(true, 1.0)
	x.Add(2.0, c.t)
	c.step(time.Hour)
	n, err = s.Numbers("t", from, c.t, 100, 0)
	require.NoError(t, err)
	assert.Equal(t, 1, gaps(n))
	assert.Equal(t, 2.0, n.Mean[len(n.Mean)-1])

	// A value from before the range holds in it.
	c.step(48 * time.Hour)
	n, err = s.Numbers("t", c.t.Add(-time.Hour), c.t, 100, 0)
	require.NoError(t, err)
	assert.Equal(t, []float64{2, 2}, n.Mean)
}

func TestCrashLeavesAGap(t *testing.T) {
	s, c, file := setup(t)
	from := c.t
	number, boolean := track(t, s, "n", 30), track(t, s, "b", 30)
	number.Add(1.0, c.t)
	boolean.Add(true, c.t)
	s.flush()
	require.NoError(t, s.db.Close()) // no Close: nobody says goodbye
	c.step(time.Hour)
	s = openAt(t, file, c)
	defer s.Close()
	track(t, s, "n", 30).Add(2.0, c.t)
	n, err := s.Numbers("n", from, c.t, 100, 0)
	require.NoError(t, err)
	assert.Equal(t, 1, gaps(n))
	spans, on, err := s.Spans("b", from, c.t)
	require.NoError(t, err)
	assert.Len(t, spans, 1)
	assert.Equal(t, time.Millisecond, on, "not the hour in which nobody looked")
}

func TestSpans(t *testing.T) {
	s, c, _ := setup(t)
	defer s.Close()
	from := c.t
	x := track(t, s, "b", 1)
	x.Add(true, c.t)
	x.Add(true, c.step(time.Minute))
	x.Add(false, c.step(9*time.Minute))
	x.SetActive(false, false)
	x.SetActive(true, false)
	c.step(20 * time.Minute)
	x.SetActive(false, false)
	c.step(10 * time.Minute)
	x.SetActive(true, false) // the point still has its value
	c.step(10 * time.Minute)
	spans, on, err := s.Spans("b", from, c.t)
	require.NoError(t, err)
	at := func(minutes int) int64 { return from.Add(time.Duration(minutes) * time.Minute).UnixMilli() }
	assert.Equal(t, []Span{{at(0), at(10), true}, {at(10), at(30), false}, {at(40), at(50), false}}, spans)
	assert.Equal(t, 10*time.Minute, on)

	// The state from before the range, also after old changes were removed.
	c.step(72 * time.Hour)
	s.flush()
	require.NoError(t, s.prune())
	spans, _, err = s.Spans("b", c.t.Add(-time.Hour), c.t)
	require.NoError(t, err)
	assert.Equal(t, []Span{{c.t.Add(-time.Hour).UnixMilli(), c.t.UnixMilli(), false}}, spans)
}

func TestManyChanges(t *testing.T) {
	s, c, _ := setup(t)
	defer s.Close()
	x := track(t, s, "b", 30)
	from := c.t
	for i := range 5000 {
		x.Add(i%2 == 0, c.step(2*time.Second))
	}
	x.Add(true, c.step(time.Hour))
	c.step(time.Hour)
	spans, on, err := s.Spans("b", from, c.t)
	require.NoError(t, err)
	assert.Less(t, len(spans), maxSpans)
	assert.InDelta(t, (time.Hour + 5000*time.Second).Seconds(), on.Seconds(), 5, "the sum is exact")
	last := spans[len(spans)-1]
	assert.True(t, last.On)
	assert.Equal(t, time.Hour.Milliseconds(), last.To-last.From)
	for i := 1; i < len(spans); i++ {
		assert.Equal(t, spans[i-1].To, spans[i].From, "nothing is lost")
	}
}

func TestPruneAndDrop(t *testing.T) {
	s, c, _ := setup(t)
	defer s.Close()
	x := track(t, s, "t", 7)
	for range 10 * 24 {
		x.Add(1.0, c.step(time.Hour))
	}
	s.flush()
	require.NoError(t, s.prune())
	count := func(table string) (n int) {
		require.NoError(t, s.db.QueryRow("SELECT count(*) FROM "+table).Scan(&n))
		return n
	}
	assert.InDelta(t, 7*24, count("coarse"), 1)
	assert.InDelta(t, 49, count("fine"), 1)
	x.Add(1.0, c.t)
	require.NoError(t, s.Drop("t"))
	for _, table := range []string{"series", "fine", "coarse", "changes"} {
		assert.Zero(t, count(table), table)
	}
}

func TestWriteIsTriedAgain(t *testing.T) {
	s, c, _ := setup(t)
	defer s.Close()
	x := track(t, s, "t", 7)
	from := c.t
	_, err := s.db.Exec("ALTER TABLE coarse RENAME TO away")
	require.NoError(t, err)
	x.Add(3.0, c.t)
	s.flush()
	_, err = s.db.Exec("ALTER TABLE away RENAME TO coarse")
	require.NoError(t, err)
	n, err := s.Numbers("t", from, c.step(time.Minute), 10, 0)
	require.NoError(t, err)
	assert.Equal(t, 3.0, n.Mean[0])
}

func TestDamagedFile(t *testing.T) {
	data, err := state.OpenDataDir(t.TempDir())
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(data.History(), []byte("this is no database, but long enough to look at"), 0o644))
	s, err := Open(data)
	require.NoError(t, err)
	_, err = s.Track("t", 1)
	require.NoError(t, err)
	_, err = s.db.Exec("PRAGMA user_version = 99")
	require.NoError(t, err)
	require.NoError(t, s.Close())
	s, err = Open(data)
	require.NoError(t, err, "a newer file is kept too")
	require.NoError(t, s.Close())
	kept, err := filepath.Glob(filepath.Join(data.Quarantine(), "history.*.db"))
	require.NoError(t, err)
	assert.Len(t, kept, 2)
}

// fill writes days of a value every 10 s.
func fill(b *testing.B, days int) (*Store, *clock) {
	s, c, _ := setup(b)
	x := track(b, s, "t", MaxDays)
	for i := range days * 8640 {
		x.Add(20+math.Sin(float64(i)/500), c.step(10*time.Second))
	}
	s.flush()
	require.NoError(b, s.prune())
	return s, c
}

func BenchmarkQuery30Days(b *testing.B) {
	s, c := fill(b, 30)
	defer s.Close()
	for b.Loop() {
		if _, err := s.Numbers("t", c.t.AddDate(0, 0, -30), c.t, 300, 0); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkQuery24Hours(b *testing.B) {
	s, c := fill(b, 3)
	defer s.Close()
	for b.Loop() {
		if _, err := s.Numbers("t", c.t.Add(-24*time.Hour), c.t, 300, 0); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkAdd(b *testing.B) {
	s, c, _ := setup(b)
	defer s.Close()
	x := track(b, s, "t", 30)
	for b.Loop() {
		x.Add(1.5, c.t)
	}
}
