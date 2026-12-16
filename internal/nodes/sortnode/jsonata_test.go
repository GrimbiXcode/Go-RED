package sortnode

import (
	"context"
	"testing"

	"github.com/GrimbiXcode/Go-RED/internal/registry"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type collect struct{ msgs []registry.Msg }

func (c *collect) Send(_ int, m registry.Msg) { c.msgs = append(c.msgs, m) }

func seq(i, n int, payload map[string]interface{}) registry.Msg {
	return registry.Msg{"payload": payload, "parts": map[string]interface{}{"id": "s", "index": float64(i), "count": float64(n)}}
}

func TestSortByJSONataKey(t *testing.T) {
	n := &Node{}
	require.NoError(t, n.SetConfig(map[string]interface{}{
		"property":   map[string]interface{}{"type": "jsonata", "value": "payload.price * payload.qty"},
		"descending": true,
	}))
	out := &collect{}
	in := []map[string]interface{}{
		{"name": "a", "price": 2.0, "qty": 3.0}, // 6
		{"name": "b", "price": 5.0, "qty": 2.0}, // 10
		{"name": "c", "price": 1.0, "qty": 1.0}, // 1
	}
	for i, p := range in {
		require.NoError(t, n.Receive(context.Background(), seq(i, 3, p), out))
	}
	var names []string
	for _, m := range out.msgs {
		names = append(names, m["payload"].(map[string]interface{})["name"].(string))
	}
	assert.Equal(t, []string{"b", "a", "c"}, names)
}

func TestSortValidation(t *testing.T) {
	assert.Error(t, (&Node{}).SetConfig(map[string]interface{}{"property": map[string]interface{}{"type": "jsonata", "value": "("}}))
	assert.Error(t, (&Node{}).SetConfig(map[string]interface{}{"property": map[string]interface{}{"type": "msg", "path": "a..b"}}))
}
