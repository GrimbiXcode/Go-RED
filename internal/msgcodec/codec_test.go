package msgcodec

import (
	"math"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

func TestCodec_KeepsWhatAMessageHolds(t *testing.T) {
	at := time.Date(2026, 1, 2, 3, 4, 5, 6789, time.UTC)
	type level string
	msg := registry.Msg{
		"payload":  []byte{0, 1, 255},
		"topic":    "a/b",
		"at":       at,
		"big":      int64(math.MaxInt64),
		"int":      7,
		"list":     []any{1.5, nil, true, map[string]any{"deep": []byte("x")}},
		"strings":  []string{"a", "b"},
		"headers":  map[string]string{"k": "v"},
		"looks":    map[string]any{"$bytes": "no base64!"},
		"dollar":   map[string]any{"$x": 1.0, "y": 2.0},
		"kind":     level("high"),
		"infinite": math.Inf(-1),
		"empty":    map[string]any{},
		"none":     []string(nil),
		"parts":    map[string]any{"id": "s", "index": 0.0},
		"_queue":   "other/1/0",
	}
	data, left, err := Encode(msg, "_queue")
	require.NoError(t, err)
	assert.Empty(t, left)
	got, err := Decode(data)
	require.NoError(t, err)
	assert.Equal(t, registry.Msg{
		"payload":  []byte{0, 1, 255},
		"topic":    "a/b",
		"at":       at,
		"big":      int64(math.MaxInt64),
		"int":      7.0,
		"list":     []any{1.5, nil, true, map[string]any{"deep": []byte("x")}},
		"strings":  []any{"a", "b"},
		"headers":  map[string]any{"k": "v"},
		"looks":    map[string]any{"$bytes": "no base64!"},
		"dollar":   map[string]any{"$x": 1.0, "y": 2.0},
		"kind":     "high",
		"infinite": math.Inf(-1),
		"empty":    map[string]any{},
		"none":     nil,
		"parts":    map[string]any{"id": "s", "index": 0.0},
	}, got)
}

func TestCodec_LeavesOutWhatCannotBeStored(t *testing.T) {
	loop := map[string]any{}
	loop["self"] = loop
	data, left, err := Encode(registry.Msg{"payload": 1.0, "conn": struct{ a int }{1}, "call": func() {}, "loop": loop, "list": []any{make(chan int)}})
	require.NoError(t, err)
	assert.Equal(t, []string{"call", "conn", "list", "loop"}, left)
	got, err := Decode(data)
	require.NoError(t, err)
	assert.Equal(t, registry.Msg{"payload": 1.0}, got)
}

func TestCodec_DamagedData(t *testing.T) {
	for _, data := range []string{"{", "[]", `{"a":{"$bytes":"%"}}`, `{"a":{"$time":1}}`, `{"a":[{"$int":"x"}]}`, `{"a":{"$object":1}}`} {
		_, err := Decode([]byte(data))
		assert.Error(t, err, data)
	}
}
