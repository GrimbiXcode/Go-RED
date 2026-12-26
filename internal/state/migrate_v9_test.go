package state

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestMigrateV9_SplitLinesIsAValueOfSplit(t *testing.T) {
	node := func(typ string, config map[string]any) map[string]any {
		return map[string]any{"type": typ, "config": config}
	}
	raw := map[string]any{"schemaVersion": 9.0, "nodes": map[string]any{
		"lines": node("tcp in", map[string]any{"port": 1.0, "splitLines": true}),
		"raw":   node("tcp in", map[string]any{"port": 1.0, "splitLines": false}),
		"empty": map[string]any{"type": "tcp in"},
		"other": node("x", map[string]any{"splitLines": true}),
	}}
	_, err := migrate(raw)
	require.NoError(t, err)
	assert.Equal(t, map[string]any{
		"lines": node("tcp in", map[string]any{"port": 1.0, "split": "line"}),
		"raw":   node("tcp in", map[string]any{"port": 1.0}),
		"empty": map[string]any{"type": "tcp in"},
		"other": node("x", map[string]any{"splitLines": true}),
	}, raw["nodes"])
}
