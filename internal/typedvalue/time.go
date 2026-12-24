package typedvalue

import (
	"fmt"
	"math"
	"strings"
	"time"
)

// timeLayouts are the texts ToTime understands.
var timeLayouts = []string{time.RFC3339Nano, "2006-01-02T15:04:05.999999999", "2006-01-02 15:04:05.999999999Z07:00", "2006-01-02 15:04:05.999999999", "2006-01-02"}

// ToTime reads a time. A text without a zone is UTC.
func ToTime(value any) (time.Time, error) {
	switch v := value.(type) {
	case time.Time:
		return v, nil
	case string:
		for _, layout := range timeLayouts {
			if t, err := time.Parse(layout, strings.TrimSpace(v)); err == nil {
				return t, nil
			}
		}
	case float64:
		if math.Abs(v) < 1<<53 {
			return time.UnixMicro(int64(math.Round(v * 1000))), nil
		}
	case int64:
		return time.UnixMilli(v), nil
	case int:
		return time.UnixMilli(int64(v)), nil
	}
	return time.Time{}, fmt.Errorf("%v is not a time (milliseconds since 1970, or a text like 2026-01-31T12:00:00Z)", value)
}
