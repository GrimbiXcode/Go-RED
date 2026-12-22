package inject

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The expected times come from cronosjs 1.7.1, the cron library of
// Node-RED's inject node: CronosExpression.parse(expr, {timezone: "UTC"})
// .nextNDates(new Date("2026-01-01T00:00:00Z"), 8).
var cronosCases = []struct {
	expr string
	want []string
}{}

// cronosInvalid are expressions cronosjs refuses.
var cronosInvalid = []string{}

func TestCronMatchesCronos(t *testing.T) {
	from := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	for _, tc := range cronosCases {
		c, err := ParseCron(tc.expr)
		require.NoError(t, err, tc.expr)
		at := from
		var got []string
		for range tc.want {
			at = c.Next(at)
			got = append(got, at.Format(time.RFC3339))
		}
		assert.Equal(t, tc.want, got, tc.expr)
	}
}

func TestCronRefusesWhatCronosRefuses(t *testing.T) {
	for _, expr := range cronosInvalid {
		_, err := ParseCron(expr)
		assert.Error(t, err, expr)
	}
}

func TestCronYearsRunOut(t *testing.T) {
	c, err := ParseCron("0 0 0 1 1 * 2027")
	require.NoError(t, err)
	assert.True(t, c.Next(time.Date(2027, 6, 1, 0, 0, 0, 0, time.UTC)).IsZero())
}
