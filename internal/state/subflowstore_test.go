package state

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/GrimbiXcode/Go-RED/internal/engine"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSubflowStore_RoundTrip(t *testing.T) {
	base := t.TempDir()
	store, err := NewSubflowStore(base, Options{BackupKeep: 2})
	require.NoError(t, err)

	sf := engine.NewSubflow("sf1", "Retry")
	sf.Nodes["d"] = &engine.Node{ID: "d", Type: "delay", Config: map[string]any{"timeout": 1.0}}
	sf.Connections = []engine.NodeConnection{
		{ID: "c1", SourceNode: engine.SubflowInputNode, SourcePort: "0", TargetNode: "d", TargetPort: "input"},
		{ID: "c2", SourceNode: "d", SourcePort: "output", TargetNode: engine.SubflowOutputNode, TargetPort: "0"},
	}
	sf.Env = []engine.EnvVar{{Name: "TRIES", Type: "num", Value: "3"}}
	sf.Groups = map[string]*engine.Group{"g": {ID: "g", Name: "Core", Nodes: []string{"d"}}}
	require.NoError(t, store.SaveSubflow(sf))

	raw := readRawFlowFile(t, filepath.Join(base, "subflows", "sf1.json"))
	assert.Equal(t, float64(currentSchemaVersion), raw[schemaVersionKey])

	all, err := store.LoadAllSubflows()
	require.NoError(t, err)
	require.Len(t, all, 1)
	got := all[0]
	assert.Equal(t, "Retry", got.Name)
	assert.Equal(t, sf.Connections, got.Connections)
	assert.Equal(t, sf.Env, got.Env)
	assert.Equal(t, []string{"d"}, got.Groups["g"].Nodes)
	assert.Len(t, got.Inputs, 1)
	assert.Len(t, got.Outputs, 1)

	// A second save backs the first version up under backups/subflows.
	store.now = func() time.Time { return time.Now().Add(time.Hour) }
	sf.Name = "Retry 2"
	require.NoError(t, store.SaveSubflow(sf))
	backups, err := store.backupList("sf1")
	require.NoError(t, err)
	require.Len(t, backups, 1)
	assert.Equal(t, filepath.Join(base, "backups", "subflows"), filepath.Dir(backups[0]))

	require.NoError(t, store.DeleteSubflow("sf1"))
	assert.ErrorIs(t, store.DeleteSubflow("sf1"), engine.ErrSubflowNotFound)
}

func TestSubflowStore_QuarantinesBadFiles(t *testing.T) {
	base := t.TempDir()
	store, err := NewSubflowStore(base, DefaultOptions())
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(base, "subflows", "bad.json"), []byte("{"), 0o644))

	all, err := store.LoadAllSubflows()
	require.NoError(t, err)
	assert.Empty(t, all)
	entries, err := os.ReadDir(filepath.Join(base, "quarantine", "subflows"))
	require.NoError(t, err)
	assert.Len(t, entries, 1)
}

func TestSubflowStore_RejectsUnsafeIDs(t *testing.T) {
	store, err := NewSubflowStore(t.TempDir(), DefaultOptions())
	require.NoError(t, err)
	assert.Error(t, store.SaveSubflow(&engine.Subflow{ID: "../x", Name: "x"}))
}

func TestFlowStore_KeepsGroups(t *testing.T) {
	store, err := NewFlowStore(t.TempDir())
	require.NoError(t, err)
	flow := engine.NewFlow("g", "Groups")
	flow.Nodes["a"] = &engine.Node{ID: "a", Type: "inject", Config: map[string]any{}}
	flow.Groups = map[string]*engine.Group{"g1": {ID: "g1", Name: "Input", Nodes: []string{"a"},
		Style: map[string]any{"fill": "#e3f3d3"}, Env: []engine.EnvVar{{Name: "HOST", Value: "x"}}, W: 200, H: 80}}
	require.NoError(t, store.SaveFlow(flow))
	got, err := store.LoadFlow("g")
	require.NoError(t, err)
	assert.Equal(t, flow.Groups, got.Groups)
}
