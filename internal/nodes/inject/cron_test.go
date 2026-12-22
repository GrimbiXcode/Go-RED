package inject

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestParseCronErrors(t *testing.T) {
	for _, expr := range []string{
		"", "* * * *", "* * * * * * * *", "60 * * * *", "* 24 * * *", "* * 0 * *",
		"* * * 13 *", "* * * * 8", "*/0 * * * *", "1-5-1 * * * *", "a * * * *", "* * * * MONDAY",
	} {
		_, err := ParseCron(expr)
		assert.Error(t, err, expr)
	}
}

func TestCronNext(t *testing.T) {
	// 2026-12-08 is a Tuesday.
	base := time.Date(2026, 12, 8, 10, 15, 30, 0, time.UTC)
	cases := []struct {
		expr string
		want time.Time
	}{
		{"* * * * *", time.Date(2026, 12, 8, 10, 16, 0, 0, time.UTC)},
		{"*/5 * * * *", time.Date(2026, 12, 8, 10, 20, 0, 0, time.UTC)},
		{"0 12 * * *", time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)},
		{"0 9 * * *", time.Date(2026, 12, 9, 9, 0, 0, 0, time.UTC)},
		{"30 8 * * 1,3,5", time.Date(2026, 12, 9, 8, 30, 0, 0, time.UTC)},
		{"0 0 * * SAT,SUN", time.Date(2026, 12, 12, 0, 0, 0, 0, time.UTC)},
		{"0 0 * * 7", time.Date(2026, 12, 13, 0, 0, 0, 0, time.UTC)},
		{"0 0 1 JAN *", time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)},
		{"*/10 * * * * *", time.Date(2026, 12, 8, 10, 15, 40, 0, time.UTC)},
		{"0 0 29 2 *", time.Date(2028, 2, 29, 0, 0, 0, 0, time.UTC)},
		{"*/20 9-17 * * 1-5", time.Date(2026, 12, 8, 10, 20, 0, 0, time.UTC)},
		{"5/20 * * * *", time.Date(2026, 12, 8, 10, 25, 0, 0, time.UTC)},
		// Day of month and day of week both restricted: either matches.
		{"0 0 10 * 4", time.Date(2026, 12, 10, 0, 0, 0, 0, time.UTC)},
		{"0 0 9 * 5", time.Date(2026, 12, 9, 0, 0, 0, 0, time.UTC)},
	}
	for _, tc := range cases {
		c, err := ParseCron(tc.expr)
		require.NoError(t, err, tc.expr)
		assert.Equal(t, tc.want, c.Next(base), tc.expr)
	}
}

func TestCronNextImpossible(t *testing.T) {
	c, err := ParseCron("0 0 31 2 *")
	require.NoError(t, err)
	assert.True(t, c.Next(time.Now()).IsZero())
}

func TestCronNextIsStrictlyLater(t *testing.T) {
	c, err := ParseCron("0 12 * * *")
	require.NoError(t, err)
	at := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)
	assert.Equal(t, at.AddDate(0, 0, 1), c.Next(at))
	assert.Equal(t, at.AddDate(0, 0, 1), c.Next(at.Add(500*time.Millisecond)))
}

func TestCronNextDaylightSaving(t *testing.T) {
	berlin, err := time.LoadLocation("Europe/Berlin")
	if err != nil {
		t.Skip("no time zone data")
	}
	// Spring forward: 2026-03-29 02:00 does not exist.
	c, err := ParseCron("30 2 * * *")
	require.NoError(t, err)
	next := c.Next(time.Date(2026, 3, 28, 12, 0, 0, 0, berlin))
	assert.Equal(t, time.Date(2026, 3, 30, 2, 30, 0, 0, berlin), next, "the missing 02:30 is skipped")

	// Fall back: every hour still advances.
	hourly, err := ParseCron("0 * * * *")
	require.NoError(t, err)
	at := time.Date(2026, 10, 25, 1, 30, 0, 0, berlin)
	seen := 0
	for i := 0; i < 4; i++ {
		n := hourly.Next(at)
		require.True(t, n.After(at))
		at = n
		seen++
	}
	assert.Equal(t, 4, seen)
}
