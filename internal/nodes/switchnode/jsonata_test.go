package switchnode

import (
	"context"
	"testing"

	"github.com/GrimbiXcode/Go-RED/internal/nodes/nodetest"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func configured(t *testing.T, config map[string]interface{}) *Node {
	t.Helper()
	n := &Node{}
	require.NoError(t, n.SetConfig(config))
	return n
}

func TestJSONataPropertyAndRules(t *testing.T) {
	n := configured(t, map[string]interface{}{
		"property": map[string]interface{}{"type": "jsonata", "value": "$sum(payload.items.price)"},
		"rules": []interface{}{
			map[string]interface{}{"operator": "gt", "value": map[string]interface{}{"type": "num", "value": "20"}},
			map[string]interface{}{"operator": "jsonata_exp", "value": map[string]interface{}{"type": "jsonata", "value": `topic = "kitchen"`}},
			map[string]interface{}{"operator": "eq", "value": map[string]interface{}{"type": "jsonata", "value": "payload.limit * 2"}},
		},
	})
	msg := map[string]interface{}{
		"topic": "kitchen",
		"payload": map[string]interface{}{
			"limit": 15.0,
			"items": []interface{}{map[string]interface{}{"price": 10.0}, map[string]interface{}{"price": 20.0}},
		},
	}
	out, err := nodetest.Ports(context.Background(), n, msg)
	require.NoError(t, err)
	assert.Contains(t, out, "0")
	assert.Contains(t, out, "1")
	assert.Contains(t, out, "2")

	msg["topic"] = "hall"
	msg["payload"].(map[string]interface{})["limit"] = 1.0
	out, err = nodetest.Ports(context.Background(), n, msg)
	require.NoError(t, err)
	assert.Contains(t, out, "0")
	assert.NotContains(t, out, "1")
	assert.NotContains(t, out, "2")
}

func TestEnvProperty(t *testing.T) {
	t.Setenv("SWITCH_TEST_MODE", "on")
	n := configured(t, map[string]interface{}{
		"property": map[string]interface{}{"type": "env", "value": "SWITCH_TEST_MODE"},
		"rules": []interface{}{
			map[string]interface{}{"operator": "eq", "value": map[string]interface{}{"type": "str", "value": "on"}},
		},
	})
	out, err := nodetest.Ports(context.Background(), n, map[string]interface{}{})
	require.NoError(t, err)
	assert.Contains(t, out, "0")
}

func TestIndexedPropertyPath(t *testing.T) {
	n := configured(t, map[string]interface{}{
		"property": map[string]interface{}{"type": "msg", "path": "payload[1].v"},
		"rules": []interface{}{
			map[string]interface{}{"operator": "eq", "value": map[string]interface{}{"type": "num", "value": "2"}},
		},
	})
	out, err := nodetest.Ports(context.Background(), n, map[string]interface{}{
		"payload": []interface{}{map[string]interface{}{"v": 1.0}, map[string]interface{}{"v": 2.0}},
	})
	require.NoError(t, err)
	assert.Contains(t, out, "0")
}

func TestValidateRejectsBadRules(t *testing.T) {
	for name, cfg := range map[string]map[string]interface{}{
		"unknown operator":          {"rules": []interface{}{map[string]interface{}{"operator": "nope"}}},
		"jsonata syntax":            {"rules": []interface{}{map[string]interface{}{"operator": "eq", "value": map[string]interface{}{"type": "jsonata", "value": "payload.("}}}},
		"jsonata_exp needs jsonata": {"rules": []interface{}{map[string]interface{}{"operator": "jsonata_exp", "value": map[string]interface{}{"type": "str", "value": "x"}}}},
		"bad property path":         {"property": map[string]interface{}{"type": "msg", "path": "a..b"}},
		"bad property expression":   {"property": map[string]interface{}{"type": "jsonata", "value": "("}},
	} {
		t.Run(name, func(t *testing.T) {
			assert.Error(t, (&Node{}).SetConfig(cfg))
		})
	}
}
