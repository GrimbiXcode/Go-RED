package state

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Flows that sent to every WebSocket client go on doing so.
func TestMigrateV7_WebSocketOutKeepsSendingToAll(t *testing.T) {
	manager, err := NewFlowStore(t.TempDir())
	require.NoError(t, err)
	writeRawFlowFile(t, manager.dir.Base(), "a", `{"schemaVersion":7,"id":"a","name":"A","nodes":{
		"o":{"id":"o","type":"websocket out","config":{"server":"s"}},
		"p":{"id":"p","type":"websocket out"},
		"q":{"id":"q","type":"websocket out","config":{"to":"sender"}},
		"i":{"id":"i","type":"websocket in","config":{"server":"s"}}}}`)
	flow, err := manager.LoadFlow("a")
	require.NoError(t, err)
	assert.Equal(t, map[string]any{"server": "s", "to": "all"}, flow.Nodes["o"].Config)
	assert.Equal(t, "all", flow.Nodes["p"].Config["to"])
	assert.Equal(t, "sender", flow.Nodes["q"].Config["to"])
	assert.NotContains(t, flow.Nodes["i"].Config, "to")
}
