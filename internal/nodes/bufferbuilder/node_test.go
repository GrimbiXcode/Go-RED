package bufferbuilder

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/GrimbiXcode/Go-RED/internal/nodes/nodetest"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

var config = map[string]any{
	"checksum": "crc16-modbus",
	"fields": []any{
		map[string]any{"type": "fixed", "value": "02"},
		map[string]any{"name": "temperature", "type": "int16", "scale": 0.1},
		map[string]any{"name": "run", "type": "bits", "bit": 0.0},
		map[string]any{"name": "mode", "type": "bits", "bit": 1.0, "count": 3.0},
		map[string]any{"name": "size", "type": "uint8"},
		map[string]any{"name": "text", "type": "string", "length": "size"},
	},
}

func node(t *testing.T, config map[string]any) *Node {
	t.Helper()
	n := &Node{}
	require.NoError(t, n.SetConfig(config))
	return n
}

func TestReceive(t *testing.T) {
	msg, err := nodetest.Single(t, context.Background(), node(t, config), registry.Msg{"topic": "a", "payload": map[string]any{
		"temperature": "21.5", "run": true, "mode": 5, "text": 42.0, "other": "x",
	}})
	require.NoError(t, err)
	data := msg["payload"].([]byte)
	assert.Equal(t, []byte{2, 0, 0xD7, 0x0B, 2, '4', '2'}, data[:7])
	assert.Len(t, data, 9)
	assert.Equal(t, "a", msg["topic"])
}

func TestReceive_Records(t *testing.T) {
	n := node(t, map[string]any{"fields": []any{map[string]any{"name": "v", "type": "uint16"}, map[string]any{"name": "raw", "type": "buffer", "length": "2"}}})
	msg, err := nodetest.Single(t, context.Background(), n, registry.Msg{"payload": []any{map[string]any{"v": 1.0, "raw": []byte{0xFF, 0}}, map[string]any{"v": 2.0, "raw": "ab"}}})
	require.NoError(t, err)
	assert.Equal(t, []byte{0, 1, 0xFF, 0, 0, 2, 'a', 'b'}, msg["payload"])
}

func TestReceive_Errors(t *testing.T) {
	good := map[string]any{"temperature": 1.0, "run": true, "mode": 1.0, "text": ""}
	with := func(name string, v any) map[string]any {
		m := map[string]any{}
		for k, old := range good {
			m[k] = old
		}
		m[name] = v
		return m
	}
	for want, payload := range map[string]any{
		"temperature: there is no value":    with("temperature", nil),
		"temperature: 4000 is out of range": with("temperature", 4000.0),
		"temperature: cannot write string":  with("temperature", "warm"),
		"mode: 8 does not fit into 3 bits":  with("mode", 8.0),
		"needs an object with values":       12.0,
		"record 1 is not an object":         []any{1.0},
	} {
		msgs, err := nodetest.Run(context.Background(), node(t, config), registry.Msg{"payload": payload})
		assert.ErrorContains(t, err, want)
		assert.Zero(t, msgs.Len())
	}
}
