package inject

import (
	"context"
	"testing"

	"github.com/GrimbiXcode/Go-RED/internal/nodes/nodetest"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func prop(path, typ, value string) map[string]interface{} {
	return map[string]interface{}{"property": path, "value": map[string]interface{}{"type": typ, "value": value}}
}

func TestPropsAreSetEachTimeTheNodeFires(t *testing.T) {
	t.Setenv("INJECT_TEST_SITE", "plant-1")
	n := NewInjectNode()
	require.NoError(t, n.SetConfig(map[string]interface{}{
		"payload": map[string]interface{}{"payload": "", "kept": true},
		"topic":   "tick",
		"props": []interface{}{
			prop("payload", "date", ""),
			prop("site", "env", "INJECT_TEST_SITE"),
			prop("data.list[1]", "num", "2"),
			prop("doubled", "jsonata", "data.list[1] * 2"),
			prop("raw", "bin", "[1, 2]"),
		},
		"repeat": RepeatNone,
	}))

	out, err := nodetest.Ports(context.Background(), n, nil)
	require.NoError(t, err)
	msg := out["output"]
	if msg == nil {
		msg = out["0"]
	}
	require.NotNil(t, msg, "got %v", out)
	assert.IsType(t, float64(0), msg["payload"])
	assert.Equal(t, true, msg["kept"])
	assert.Equal(t, "plant-1", msg["site"])
	assert.Equal(t, []interface{}{nil, 2.0}, msg["data"].(map[string]interface{})["list"])
	assert.EqualValues(t, 4, msg["doubled"])
	assert.Equal(t, []byte{1, 2}, msg["raw"])
	assert.Equal(t, "tick", msg["topic"])

	// The configured message is not changed by firing.
	assert.Equal(t, map[string]interface{}{"payload": "", "kept": true}, n.config.Payload)
}

func TestPropsAreValidated(t *testing.T) {
	for name, p := range map[string]map[string]interface{}{
		"empty property": prop("", "str", "x"),
		"bad path":       prop("a..b", "str", "x"),
		"msg value":      prop("payload", "msg", "topic"),
		"bad jsonata":    prop("payload", "jsonata", "payload.("),
		"bad number":     prop("payload", "num", "ten"),
	} {
		t.Run(name, func(t *testing.T) {
			err := NewInjectNode().SetConfig(map[string]interface{}{"props": []interface{}{p}, "repeat": RepeatNone})
			assert.Error(t, err)
		})
	}
}

func TestAFailingExpressionFailsTheManualInjection(t *testing.T) {
	n := NewInjectNode()
	require.NoError(t, n.SetConfig(map[string]interface{}{
		"props":  []interface{}{prop("payload", "jsonata", `$number("x")`)},
		"repeat": RepeatNone,
	}))
	_, err := nodetest.Ports(context.Background(), n, nil)
	assert.Error(t, err)
}
