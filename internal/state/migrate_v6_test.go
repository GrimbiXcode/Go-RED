package state

import (
	"testing"

	"github.com/GrimbiXcode/Go-RED/internal/engine"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestMigrateV6_DeliverySettingsAreOptional(t *testing.T) {
	manager, err := NewFlowStore(t.TempDir())
	require.NoError(t, err)
	writeRawFlowFile(t, manager.dir.Base(), "a", `{"schemaVersion":6,"id":"a","name":"A","nodes":{"n":{"id":"n","type":"debug"}},"config":{"maxConcurrency":0}}`)

	flow, err := manager.LoadFlow("a")
	require.NoError(t, err)
	assert.Equal(t, engine.ProcessingAuto, flow.Nodes["n"].Processing)
	assert.Equal(t, engine.OverflowWait, flow.Config.Overflow)

	flow.Nodes["n"].Processing = engine.ProcessingOrdered
	flow.Config.Overflow = engine.OverflowDrop
	require.NoError(t, manager.SaveFlow(flow))
	flow, err = manager.LoadFlow("a")
	require.NoError(t, err)
	assert.Equal(t, engine.ProcessingOrdered, flow.Nodes["n"].Processing)
	assert.Equal(t, engine.OverflowDrop, flow.Config.Overflow)
}
