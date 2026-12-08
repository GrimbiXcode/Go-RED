package main

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/GrimbiXcode/Go-RED/internal/engine"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

// A Function node writing to the localfilesystem store keeps its count
// across a redeploy and across a restart of the whole engine.
func TestFileContextSurvivesRestart(t *testing.T) {
	cfg := defaultConfig()
	cfg.DataDir = t.TempDir()
	cfg.ContextFlushInterval = time.Hour // only undeploy and shutdown write
	cfg.ContextStorage = map[string]ContextStoreConfig{"default": {Module: "memory"}, "file": {Module: "localfilesystem"}}

	var file registry.ContextStorage
	start := func() *engine.FlowEngine {
		stores, def, err := openContextStores(cfg)
		require.NoError(t, err)
		file = stores["file"]
		e := engine.NewFlowEngine(engine.EngineConfig{MessageBufferSize: 10, DefaultTimeout: 5 * time.Second,
			ContextStores: stores, DefaultContextStore: def}, registry.GetGlobalRegistry())
		require.NoError(t, e.Start())
		return e
	}
	flow := func() *engine.Flow {
		f := engine.NewFlow("counter", "counter")
		f.Nodes["fn"] = &engine.Node{ID: "fn", Type: "function", Config: map[string]any{"code": `
var n = (flow.get('count', 'file') || 0) + 1;
flow.set('count', n, 'file');
global.set('#:(file)::last', n);
context.set('mine', n, 'file');
flow.set('volatile', n);
return msg;`}}
		return f
	}
	// inject runs the function once and waits until it counted.
	inject := func(e *engine.FlowEngine, want float64) {
		require.NoError(t, e.InjectMessage("counter", "fn", registry.Msg{}))
		require.Eventually(t, func() bool {
			v, _ := file.Open(registry.ContextScopeFlow, "counter").Get("count")
			return v == want
		}, 2*time.Second, time.Millisecond)
	}
	countIn := func(e *engine.FlowEngine) func() any {
		return func() any {
			stores, _, err := openContextStores(cfg)
			require.NoError(t, err)
			defer func() {
				for _, s := range stores {
					_ = s.Close()
				}
			}()
			v, _ := stores["file"].Open(registry.ContextScopeFlow, "counter").Get("count")
			return v
		}
	}

	e := start()
	require.NoError(t, e.Deploy(flow()))
	inject(e, 1)
	require.NoError(t, e.DeployFlow("counter")) // redeploy keeps context
	inject(e, 2)
	require.NoError(t, e.Undeploy("counter")) // flushes
	assert.Equal(t, 2.0, countIn(e)())
	require.NoError(t, e.Stop())

	e = start()
	defer e.Stop()
	require.NoError(t, e.Deploy(flow()))
	inject(e, 3)
	require.NoError(t, e.Stop())
	assert.Equal(t, 3.0, countIn(e)(), "the count survived the restart")

	stores, _, err := openContextStores(cfg)
	require.NoError(t, err)
	last, _ := stores["file"].Open(registry.ContextScopeGlobal, "").Get("last")
	mine, _ := stores["file"].Open(registry.ContextScopeNode, "counter/fn").Get("mine")
	assert.Equal(t, 3.0, last)
	assert.Equal(t, 3.0, mine)
	for _, s := range stores {
		_ = s.Close()
	}
}
