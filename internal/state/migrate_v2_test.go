package state

import (
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestMigrateV2_DropsUnusedFields(t *testing.T) {
	manager, err := NewFlowStore(t.TempDir())
	require.NoError(t, err)

	writeRawFlowFile(t, manager.dir.Base(), "a", `{"schemaVersion":2,"id":"a","name":"A","version":"1.0",
		"config":{"timeout":30000000000,"maxConcurrency":4,"retryPolicy":{"maxRetries":3},"environment":{"HOST":"x"}}}`)

	flow, err := manager.LoadFlow("a")
	require.NoError(t, err)
	assert.Equal(t, 4, flow.Config.MaxConcurrency)
	assert.Equal(t, map[string]string{"HOST": "x"}, flow.Config.Environment)

	require.NoError(t, manager.SaveFlow(flow))
	raw := readRawFlowFile(t, filepath.Join(manager.dir.Base(), "flows", "a.json"))
	assert.Equal(t, float64(currentSchemaVersion), raw[schemaVersionKey])
	assert.NotContains(t, raw, "version")
	config := raw["config"].(map[string]any)
	assert.NotContains(t, config, "timeout")
	assert.NotContains(t, config, "retryPolicy")
	assert.Equal(t, float64(4), config["maxConcurrency"])
}

func TestMigrateV2_WithoutConfig(t *testing.T) {
	raw := map[string]any{"id": "a", "version": "1.0"}
	require.NoError(t, migrateV2(raw))
	assert.Equal(t, map[string]any{"id": "a"}, raw)
}
