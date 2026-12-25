package bufferparser

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/GrimbiXcode/Go-RED/internal/nodes/nodetest"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

func fields(list ...map[string]any) []any {
	out := make([]any, len(list))
	for i, f := range list {
		out[i] = f
	}
	return out
}

func node(t *testing.T, config map[string]any) *Node {
	t.Helper()
	n := &Node{}
	require.NoError(t, n.SetConfig(config))
	return n
}

// Hidden settings of another type (value, bit, scale) stay without effect.
var telegram = fields(
	map[string]any{"name": "", "type": "fixed", "value": "02"},
	map[string]any{"name": "temperature", "type": "int16", "scale": 0.1, "value": "zz", "length": "9"},
	map[string]any{"name": "running", "type": "bits", "bit": 0.0},
	map[string]any{"name": "alarm", "type": "bits", "bit": 7.0},
	map[string]any{"name": "size", "type": "uint8", "at": "4"},
	map[string]any{"name": "text", "type": "string", "length": "size", "scale": 0.0},
)

var frameBytes = []byte{2, 0x00, 0xD7, 0x80, 2, 'o', 'k'}

func TestReceive_Object(t *testing.T) {
	msg, err := nodetest.Single(t, context.Background(), node(t, map[string]any{"fields": telegram}), registry.Msg{"payload": frameBytes, "topic": "a"})
	require.NoError(t, err)
	assert.Equal(t, map[string]any{"temperature": 21.5, "running": false, "alarm": true, "size": 2.0, "text": "ok"}, msg["payload"])
	assert.Equal(t, "a", msg["topic"])
}

func TestReceive_Each(t *testing.T) {
	msgs, err := nodetest.Run(context.Background(), node(t, map[string]any{"fields": telegram, "output": "each"}), registry.Msg{"payload": frameBytes, "unit": "x"})
	require.NoError(t, err)
	got := map[any]any{}
	for _, m := range msgs.Port(0) {
		got[m["topic"]] = m["payload"]
		assert.Equal(t, "x", m["unit"])
	}
	assert.Equal(t, map[any]any{"temperature": 21.5, "running": false, "alarm": true, "size": 2.0, "text": "ok"}, got)
}

func TestReceive_Records(t *testing.T) {
	n := node(t, map[string]any{"records": "many", "order": "DCBA", "property": map[string]any{"type": "msg", "path": "data.raw"},
		"fields": fields(map[string]any{"name": "id", "type": "uint8"}, map[string]any{"name": "v", "type": "uint16"}, map[string]any{"name": "w", "type": "uint16", "order": "ABCD"})})
	msg, err := nodetest.Single(t, context.Background(), n, registry.Msg{"data": map[string]any{"raw": []byte{1, 1, 0, 0, 1, 2, 2, 0, 0, 2}}})
	require.NoError(t, err)
	assert.Equal(t, []any{map[string]any{"id": 1.0, "v": 1.0, "w": 1.0}, map[string]any{"id": 2.0, "v": 2.0, "w": 2.0}}, msg["data"].(map[string]any)["raw"])
}

// Bytes that happen to be text arrive as text, unless the node before is set
// to buffers.
func TestReceive_Text(t *testing.T) {
	msg, err := nodetest.Single(t, context.Background(), node(t, map[string]any{"fields": fields(map[string]any{"name": "v", "type": "uint16"})}), registry.Msg{"payload": "AB"})
	require.NoError(t, err)
	assert.Equal(t, map[string]any{"v": 16706.0}, msg["payload"])
}

func TestReceive_Errors(t *testing.T) {
	one := map[string]any{"fields": fields(map[string]any{"name": "v", "type": "uint16"}), "exact": true, "checksum": "sum8"}
	for want, payload := range map[string]any{
		"checksum is wrong":      []byte{1, 2, 4},
		"3 bytes came, 2 are":    []byte{1, 2, 3, 6},
		"v: 1 bytes are too few": []byte{1, 1},
		"needs a buffer, not":    12.0,
		"there is no payload":    nil,
	} {
		msg := registry.Msg{"payload": payload}
		if payload == nil {
			msg = registry.Msg{}
		}
		msgs, err := nodetest.Run(context.Background(), node(t, one), msg)
		assert.ErrorContains(t, err, want)
		assert.Zero(t, msgs.Len())
	}
}

func TestSetConfig_Errors(t *testing.T) {
	for want, config := range map[string]map[string]any{
		"there are no fields":    {},
		"no field has a value":   {"fields": fields(map[string]any{"type": "fixed", "value": "02"})},
		"field 1: the position":  {"fields": fields(map[string]any{"type": "uint8", "at": "x"})},
		"v: the length must be":  {"fields": fields(map[string]any{"name": "v", "type": "buffer", "length": "0"})},
		"neither a number nor":   {"fields": fields(map[string]any{"name": "v", "type": "buffer", "length": "n"})},
		"v: the factor must not": {"fields": fields(map[string]any{"name": "v", "type": "uint8", "scale": 0.0})},
		`unknown checksum "md5"`: {"checksum": "md5", "fields": fields(map[string]any{"name": "v"})},
		`unknown output "x"`:     {"output": "x", "fields": fields(map[string]any{"name": "v"})},
	} {
		assert.ErrorContains(t, (&Node{}).SetConfig(config), want)
	}
}
