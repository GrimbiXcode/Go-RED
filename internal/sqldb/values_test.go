package sqldb

import (
	"math"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestArgument(t *testing.T) {
	noon := time.Date(2026, 1, 31, 12, 0, 0, 5e6, time.UTC)
	for _, tt := range []struct {
		d         Dialect
		value     any
		as        string
		want      any
		wantError bool
	}{
		// The driver for PostgreSQL would cut 5.5 to 5 for an integer.
		{Postgres, 5.5, AsIs, "5.5", false}, {Postgres, 5.0, AsIs, "5", false}, {Postgres, 1e21, AsIs, "1e+21", false}, {Postgres, true, AsIs, "true", false},
		{MySQL, 5.5, AsIs, 5.5, false}, {MySQL, 5.0, AsIs, int64(5), false}, {MySQL, true, AsIs, true, false},
		{MySQL, math.NaN(), AsIs, nil, true}, {Postgres, math.Inf(1), AsIs, nil, true},
		{MySQL, nil, AsIs, nil, false}, {MySQL, nil, AsTime, nil, false}, {MySQL, nil, AsJSON, nil, false}, {MySQL, []byte{1}, AsIs, []byte{1}, false},
		{MySQL, map[string]any{"a": 1.0}, AsIs, `{"a":1}`, false}, {MySQL, []any{1.0, "x"}, AsIs, `[1,"x"]`, false}, {MySQL, "x", AsJSON, `"x"`, false},
		{Postgres, float64(noon.UnixMilli()), AsTime, "2026-01-31T12:00:00.005Z", false}, {MySQL, float64(noon.UnixMilli()), AsTime, noon, false}, {SQLite, "2026-01-31T13:00:00.005+01:00", AsTime, "2026-01-31 12:00:00.005", false},
		{MySQL, "2026-01-31 12:00:00.005", AsTime, noon, false}, {MySQL, "yesterday", AsTime, nil, true}, {MySQL, true, AsTime, nil, true}, {MySQL, 1.0, "x", nil, true},
	} {
		got, err := tt.d.Argument(tt.value, tt.as)
		if tt.wantError {
			assert.Error(t, err, "%v", tt.value)
			continue
		}
		require.NoError(t, err)
		assert.Equal(t, tt.want, got, "%s %v", tt.d, tt.value)
	}
}

// SQL Server cannot run in the tests; these are the values its driver gives.
func TestValue_SQLServer(t *testing.T) {
	at := time.Date(2026, 1, 31, 12, 0, 0, 5e8, time.UTC)
	for _, tt := range []struct {
		value any
		kind  string
		want  any
	}{
		{[]byte("12.34"), "DECIMAL", 12.34}, {[]byte("12.34"), "MONEY", 12.34}, {int64(7), "INT", 7.0}, {true, "BIT", true}, {"x", "NVARCHAR", "x"}, {[]byte{1, 2}, "VARBINARY", []byte{1, 2}},
		{[]byte{0x33, 0x22, 0x11, 0, 0x55, 0x44, 0x77, 0x66, 0x88, 0x99, 0xaa, 0xbb, 0xcc, 0xdd, 0xee, 0xff}, "UNIQUEIDENTIFIER", "00112233-4455-6677-8899-AABBCCDDEEFF"},
		{at, "DATETIME2", "2026-01-31T12:00:00.5"}, {at.In(time.FixedZone("", 3600)), "DATETIMEOFFSET", "2026-01-31T12:00:00.5Z"}, {at, "DATE", "2026-01-31"}, {at, "TIME", "12:00:00.5"}, {nil, "INT", nil},
	} {
		got, err := SQLServer.value(tt.value, tt.kind)
		require.NoError(t, err)
		assert.Equal(t, tt.want, got, tt.kind)
	}
}
