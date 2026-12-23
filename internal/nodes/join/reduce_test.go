package join

import (
	"context"
	"testing"

	"github.com/GrimbiXcode/Go-RED/internal/nodes/nodetest"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func part(i, n int, payload interface{}) map[string]interface{} {
	return map[string]interface{}{
		"payload": payload,
		"topic":   "t",
		"parts":   map[string]interface{}{"id": "g", "index": float64(i), "count": float64(n), "type": "array"},
	}
}

func feed(t *testing.T, n *Node, msgs ...map[string]interface{}) map[string]interface{} {
	t.Helper()
	var last map[string]map[string]interface{}
	for _, m := range msgs {
		out, err := nodetest.Ports(context.Background(), n, m)
		require.NoError(t, err)
		last = out
	}
	for _, m := range last {
		return m
	}
	return nil
}

func TestReduceAveragesASequence(t *testing.T) {
	n := &Node{}
	require.NoError(t, n.SetConfig(map[string]interface{}{
		"mode":        "reduce",
		"reduceExp":   "$A + payload",
		"reduceInit":  map[string]interface{}{"type": "num", "value": "0"},
		"reduceFixup": "$A / $N",
	}))
	// Out of order arrival does not matter: the group is folded by index.
	out := feed(t, n, part(2, 3, 30.0), part(0, 3, 10.0), part(1, 3, 20.0))
	require.NotNil(t, out)
	assert.EqualValues(t, 20, out["payload"])
	assert.NotContains(t, out, "parts")
	assert.Equal(t, "t", out["topic"])
}

func TestReduceUsesIndexAndReverseOrder(t *testing.T) {
	n := &Node{}
	require.NoError(t, n.SetConfig(map[string]interface{}{
		"mode":        "reduce",
		"reduceExp":   `$A & payload & $string($I)`,
		"reduceInit":  map[string]interface{}{"type": "str", "value": ">"},
		"reduceRight": true,
	}))
	out := feed(t, n, part(0, 3, "a"), part(1, 3, "b"), part(2, 3, "c"))
	assert.Equal(t, ">c2b1a0", out["payload"])
}

func TestReduceValidation(t *testing.T) {
	for name, cfg := range map[string]map[string]interface{}{
		"no expression": {"mode": "reduce"},
		"bad syntax":    {"mode": "reduce", "reduceExp": "$A +"},
		"bad fixup":     {"mode": "reduce", "reduceExp": "$A", "reduceFixup": "("},
		"bad init":      {"mode": "reduce", "reduceExp": "$A", "reduceInit": map[string]interface{}{"type": "num", "value": "x"}},
		"unknown mode":  {"mode": "custom"},
	} {
		t.Run(name, func(t *testing.T) {
			assert.Error(t, (&Node{}).SetConfig(cfg))
		})
	}
	assert.NoError(t, (&Node{}).SetConfig(map[string]interface{}{}))
}

func TestReduceReportsEvaluationErrors(t *testing.T) {
	n := &Node{}
	require.NoError(t, n.SetConfig(map[string]interface{}{"mode": "reduce", "reduceExp": `$number("x")`}))
	_, err := nodetest.Ports(context.Background(), n, part(0, 1, 1.0))
	assert.Error(t, err)
}

func TestReduceToTheWholeMessage(t *testing.T) {
	n := &Node{}
	require.NoError(t, n.SetConfig(map[string]interface{}{"mode": "reduce", "reduceExp": "$"}))
	out := feed(t, n, part(0, 2, 1.0), part(1, 2, 2.0))
	inner := registry.CloneMsg(out)["payload"].(map[string]interface{}) // endless if out contained itself
	assert.Equal(t, 2.0, inner["payload"])
}
