package change

import (
	"context"
	"testing"

	"github.com/GrimbiXcode/Go-RED/internal/nodes/nodetest"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func rule(action, path string, value map[string]interface{}) map[string]interface{} {
	r := map[string]interface{}{"action": action, "target": map[string]interface{}{"type": "msg", "path": path}}
	if value != nil {
		r["value"] = value
	}
	return r
}

func TestSetWithExpressionTimestampAndBuffer(t *testing.T) {
	n := &Node{}
	require.NoError(t, n.SetConfig(map[string]interface{}{"rules": []interface{}{
		rule("set", "total", map[string]interface{}{"type": "jsonata", "value": "$sum(payload.items.price)"}),
		rule("set", "stamp", map[string]interface{}{"type": "date", "value": ""}),
		rule("set", "raw", map[string]interface{}{"type": "bin", "value": "[104, 105]"}),
		rule("set", "payload.items[0].price", map[string]interface{}{"type": "num", "value": "1"}),
		rule("delete", "payload.items[1]", nil),
	}}))
	out, err := nodetest.Ports(context.Background(), n, map[string]interface{}{
		"payload": map[string]interface{}{"items": []interface{}{
			map[string]interface{}{"price": 5.0}, map[string]interface{}{"price": 7.0},
		}},
	})
	require.NoError(t, err)
	msg := out["0"]
	assert.EqualValues(t, 12, msg["total"])
	assert.IsType(t, float64(0), msg["stamp"])
	assert.Equal(t, []byte("hi"), msg["raw"])
	assert.Equal(t, []interface{}{map[string]interface{}{"price": 1.0}}, msg["payload"].(map[string]interface{})["items"])
}

func TestValidateRejectsBadRules(t *testing.T) {
	for name, r := range map[string]map[string]interface{}{
		"jsonata syntax": rule("set", "x", map[string]interface{}{"type": "jsonata", "value": "payload.("}),
		"empty target":   rule("set", "", map[string]interface{}{"type": "str", "value": "x"}),
		"bad path":       rule("delete", "a..b", nil),
		"bad regex":      {"action": "change", "target": map[string]interface{}{"type": "msg", "path": "p"}, "from": "(", "fromRegex": true},
		"unknown action": rule("swap", "x", nil),
	} {
		t.Run(name, func(t *testing.T) {
			assert.Error(t, (&Node{}).SetConfig(map[string]interface{}{"rules": []interface{}{r}}))
		})
	}
}
