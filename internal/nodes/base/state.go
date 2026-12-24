package base

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/GrimbiXcode/Go-RED/internal/registry"
	"github.com/GrimbiXcode/Go-RED/internal/typedvalue"
)

// KeepState stores v, anything JSON can hold, as a plain value in a context
// store. A nil store keeps nothing.
func KeepState(store registry.ContextStore, key string, v any) {
	if store == nil {
		return
	}
	raw, err := json.Marshal(v)
	var plain any
	if err == nil {
		err = json.Unmarshal(raw, &plain)
	}
	if err != nil {
		slog.Error("a node's state cannot be kept", "key", key, "error", err)
		return
	}
	store.Set(key, plain)
}

// LoadState reads into v what KeepState stored. It reports whether there was
// something; a value that does not fit is ignored.
func LoadState(store registry.ContextStore, key string, v any) bool {
	if store == nil {
		return false
	}
	kept, ok := store.Get(key)
	if !ok {
		return false
	}
	raw, err := json.Marshal(kept)
	if err == nil {
		err = json.Unmarshal(raw, v)
	}
	if err != nil {
		slog.Warn("the kept state of a node is not readable and is ignored", "key", key, "error", err)
		return false
	}
	return true
}

// ToReading converts a measured value: a number, or a text with one as many
// devices and brokers send it. NaN and infinity are none.
func ToReading(v any) (float64, bool) {
	if text, ok := v.(string); ok {
		v = strings.TrimSpace(text)
	}
	f, ok := ParseFloat(v)
	return f, ok && !math.IsNaN(f) && !math.IsInf(f, 0)
}

// Quoted is a value for an error message, shortened.
func Quoted(v any) string {
	if v == nil {
		return "nothing"
	}
	text := []rune(ToString(v))
	if len(text) > 40 {
		text = append(text[:40], '…')
	}
	return strconv.Quote(string(text))
}

// ReadingTime is when the value of msg was measured: msg.timestamp, or now
// if there is none.
func ReadingTime(msg registry.Msg, now time.Time) (time.Time, error) {
	raw, ok := msg["timestamp"]
	if !ok || raw == nil {
		return now, nil
	}
	t, err := typedvalue.ToTime(raw)
	if err != nil {
		return now, fmt.Errorf("msg.timestamp: %w", err)
	}
	return t, nil
}
