package main

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/GrimbiXcode/Go-RED/internal/nodered"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
	"github.com/GrimbiXcode/Go-RED/internal/state"
)

// The user directory in testdata was written by Node-RED 4.1.20 with a
// localfilesystem context store: a function node set node, flow and
// global context.
var nodeRED4UserDir = filepath.Join("..", "..", "internal", "nodered", "testdata", "nodered4-userdir")

func TestImportNodeREDContext(t *testing.T) {
	dataDir := t.TempDir()
	raw, err := os.ReadFile(filepath.Join(nodeRED4UserDir, "flows.json"))
	require.NoError(t, err)
	result, err := nodered.Import(raw)
	require.NoError(t, err)
	require.Len(t, result.Flows, 1)
	flow := result.Flows[0]
	flow.ID = "imported" // the import gives every flow a new ID
	flows, err := state.NewFlowStore(dataDir)
	require.NoError(t, err)
	require.NoError(t, flows.SaveFlow(flow))

	cfg := defaultConfig()
	cfg.DataDir = dataDir
	cfg.ContextStorage = map[string]ContextStoreConfig{"default": {Alias: "file"}, "file": {Module: contextModuleFile}}
	cfg.ImportContext = filepath.Join(nodeRED4UserDir, "context")
	report, err := importNodeREDContext(cfg)
	require.NoError(t, err)
	assert.Equal(t, &contextImportReport{Global: 1, Flows: 1, Nodes: 1}, report)

	data, err := state.OpenDataDir(dataDir)
	require.NoError(t, err)
	store, err := state.NewFileContextStorage(data, "file", time.Hour)
	require.NoError(t, err)
	defer store.Close()
	v, _ := store.Open(registry.ContextScopeGlobal, "").Get("globalValue")
	assert.Equal(t, 42.0, v)
	v, _ = store.Open(registry.ContextScopeFlow, "imported").Get("flowValue")
	assert.Equal(t, "hello", v)
	v, _ = store.Open(registry.ContextScopeNode, "imported/bb22bb22bb22bb22").Get("list")
	assert.Equal(t, []any{1.0, map[string]any{"a": "x"}}, v)
}

func TestImportNodeREDContextSkipsWhatHasNoFlow(t *testing.T) {
	cfg := defaultConfig()
	cfg.DataDir = t.TempDir()
	cfg.ContextStorage = map[string]ContextStoreConfig{"default": {Module: contextModuleFile}}
	cfg.ImportContext = filepath.Join(nodeRED4UserDir, "context")
	report, err := importNodeREDContext(cfg)
	require.NoError(t, err, "no flows imported yet")
	assert.Equal(t, 1, report.Global)
	assert.Zero(t, report.Flows)
	assert.Zero(t, report.Nodes)
	assert.Len(t, report.Skipped, 2)
}

func TestImportNodeREDContextNeedsAFileStore(t *testing.T) {
	cfg := defaultConfig()
	cfg.DataDir = t.TempDir()
	cfg.ImportContext = filepath.Join(nodeRED4UserDir, "context")
	_, err := importNodeREDContext(cfg)
	assert.ErrorContains(t, err, "not configured")
	cfg.ContextStorage = map[string]ContextStoreConfig{"default": {Module: contextModuleMemory}}
	_, err = importNodeREDContext(cfg)
	assert.ErrorContains(t, err, "localfilesystem")
}

func TestImportContextFlags(t *testing.T) {
	cfg, _, err := loadConfig([]string{"-import-context", "/nr/context", "-import-context-store", "file"}, func(string) string { return "" })
	require.NoError(t, err)
	assert.Equal(t, "/nr/context", cfg.ImportContext)
	assert.Equal(t, "file", cfg.ImportContextStore)
}
