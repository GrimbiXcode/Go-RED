package typedvalue

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
)

func TestToTime(t *testing.T) {
	want := time.Date(2026, 1, 31, 12, 0, 0, 0, time.UTC)
	for _, v := range []any{want, float64(want.UnixMilli()), want.UnixMilli(), "2026-01-31T12:00:00Z", "2026-01-31T13:00:00+01:00", " 2026-01-31 12:00:00 ", "2026-01-31T12:00:00.000"} {
		got, err := ToTime(v)
		assert.NoError(t, err)
		assert.True(t, want.Equal(got), "%v: %s", v, got)
	}
	got, err := ToTime(1000) // an int, which has 32 bits on small devices
	assert.NoError(t, err)
	assert.True(t, time.Unix(1, 0).Equal(got))
	for _, v := range []any{nil, true, "", "soon", 1e300} {
		_, err := ToTime(v)
		assert.Error(t, err, "%v", v)
	}
}
