package dto

import (
	"encoding/json"
	"math"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/GrimbiXcode/Go-RED/internal/engine"
)

func TestViewable(t *testing.T) {
	value := map[string]any{
		"data":  []byte{0xff, 1, 2},
		"empty": []byte{},
		"list":  []any{[]byte("ab"), math.NaN(), 1.5},
		"rows":  []map[string]any{{"raw": []byte("x")}},
		"none":  nil,
	}
	data, err := json.Marshal(Viewable(value, 2))
	require.NoError(t, err)
	assert.JSONEq(t, `{
		"data": {"type":"Buffer","length":3,"base64":"/wE="},
		"empty": {"type":"Buffer","length":0,"base64":""},
		"list": [{"type":"Buffer","length":2,"base64":"YWI="}, "NaN", 1.5],
		"rows": [{"raw": {"type":"Buffer","length":1,"base64":"eA=="}}],
		"none": null
	}`, string(data))
	assert.Equal(t, []byte{0xff, 1, 2}, value["data"], "the message itself stays")

	loop := map[string]any{}
	loop["self"] = loop
	_, err = json.Marshal(Viewable(loop, 0))
	assert.NoError(t, err)
}

func TestDebugToWire_Buffers(t *testing.T) {
	data, err := json.Marshal(DebugToWire(engine.DebugEvent{Payload: []byte(strings.Repeat("x", 5000))}))
	require.NoError(t, err)
	assert.Contains(t, string(data), `"payload":{"type":"Buffer","length":5000,`)
	assert.Less(t, len(data), 2000, "only the start is sent")
}
