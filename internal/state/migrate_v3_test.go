package state

import (
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestMigrateV3_FunctionNodes(t *testing.T) {
	manager, err := NewFlowStore(t.TempDir())
	require.NoError(t, err)

	writeRawFlowFile(t, manager.dir.Base(), "a", `{"schemaVersion":3,"id":"a","name":"A",
		"nodes":{
			"fn":{"id":"fn","type":"function","config":{"code":"return input;"}},
			"fm":{"id":"fm","type":"function","config":{"code":"return msg;","useMsg":true}},
			"fc":{"id":"fc","type":"function"},
			"sw":{"id":"sw","type":"switch","config":{}},
			"dbg":{"id":"dbg","type":"debug","config":{}}},
		"connections":[
			{"id":"c1","sourceNode":"fn","sourcePort":"output","targetNode":"dbg","targetPort":"input"},
			{"id":"c2","sourceNode":"fm","sourcePort":"","targetNode":"dbg","targetPort":"input"},
			{"id":"c3","sourceNode":"sw","sourcePort":"output","targetNode":"fn","targetPort":"input"}]}`)

	flow, err := manager.LoadFlow("a")
	require.NoError(t, err)
	assert.Equal(t, false, flow.Nodes["fn"].Config["useMsg"], "a missing useMsg keeps the legacy mode")
	assert.Equal(t, true, flow.Nodes["fm"].Config["useMsg"])
	assert.Equal(t, false, flow.Nodes["fc"].Config["useMsg"])
	assert.Equal(t, "0", flow.Connections[0].SourcePort)
	assert.Equal(t, "0", flow.Connections[1].SourcePort)
	assert.Equal(t, "output", flow.Connections[2].SourcePort, "other nodes keep their ports")

	require.NoError(t, manager.SaveFlow(flow))
	raw := readRawFlowFile(t, filepath.Join(manager.dir.Base(), "flows", "a.json"))
	assert.Equal(t, float64(currentSchemaVersion), raw[schemaVersionKey])
}

func TestMigrateV3_WithoutNodes(t *testing.T) {
	raw := map[string]any{"id": "a"}
	require.NoError(t, migrateV3(raw))
	assert.Equal(t, map[string]any{"id": "a"}, raw)
}
