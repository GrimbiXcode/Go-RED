package engine

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

// spyStorage is a memory storage that counts Flush and Close and records
// Delete calls.
type spyStorage struct {
	*registry.MemoryStorage
	flushes, closes atomic.Int32
	mu              sync.Mutex
	deleted         []string
}

func newSpyStorage() *spyStorage { return &spyStorage{MemoryStorage: registry.NewMemoryStorage()} }

func (s *spyStorage) Delete(scope registry.ContextScope, id string) {
	s.mu.Lock()
	s.deleted = append(s.deleted, string(scope)+":"+id)
	s.mu.Unlock()
	s.MemoryStorage.Delete(scope, id)
}
func (s *spyStorage) Clean(flowID string, keep func(registry.ContextScope, string) bool) {
	s.MemoryStorage.Clean(flowID, func(scope registry.ContextScope, id string) bool {
		if keep(scope, id) {
			return true
		}
		s.mu.Lock()
		s.deleted = append(s.deleted, string(scope)+":"+id)
		s.mu.Unlock()
		return false
	})
}
func (s *spyStorage) Flush() error { s.flushes.Add(1); return nil }
func (s *spyStorage) Close() error { s.closes.Add(1); return nil }

func (s *spyStorage) deletedKeys() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.deleted...)
}

// contextProbe captures the runtime of the node it is deployed as.
type contextProbe struct {
	mu sync.Mutex
	rt *registry.NodeRuntime
}

func (p *contextProbe) SetConfig(map[string]any) error { return nil }
func (p *contextProbe) Start(ctx context.Context, out registry.Output) error {
	p.mu.Lock()
	p.rt, _ = out.(*registry.NodeRuntime)
	p.mu.Unlock()
	<-ctx.Done()
	return nil
}

func (p *contextProbe) runtime(t *testing.T) *registry.NodeRuntime {
	t.Helper()
	require.Eventually(t, func() bool {
		p.mu.Lock()
		defer p.mu.Unlock()
		return p.rt != nil
	}, time.Second, time.Millisecond)
	p.mu.Lock()
	defer p.mu.Unlock()
	rt := p.rt
	p.rt = nil
	return rt
}

func contextEngine(t *testing.T, probe *contextProbe, stores map[string]registry.ContextStorage, def string) *FlowEngine {
	t.Helper()
	reg := registry.NewNodeRegistry()
	register(t, reg, "probe", registry.NodeMetadata{Outputs: []registry.Port{{ID: "output"}}}, func() registry.Node { return probe })
	e := NewFlowEngine(EngineConfig{ContextStores: stores, DefaultContextStore: def}, reg)
	require.NoError(t, e.Start())
	return e
}

func TestContextSurvivesRedeploy(t *testing.T) {
	probe := &contextProbe{}
	e := contextEngine(t, probe, nil, "")
	defer e.Stop()

	require.NoError(t, e.Deploy(newFlow("f", map[string]string{"p": "probe"})))
	rt := probe.runtime(t)
	rt.FlowContext.Set("count", 3)
	rt.NodeContext.Set("mine", true)
	rt.GlobalContext.Set("g", "x")

	require.NoError(t, e.DeployFlow("f"))
	rt = probe.runtime(t)
	v, ok := rt.FlowContext.Get("count")
	assert.True(t, ok, "flow context survives a redeploy")
	assert.Equal(t, 3, v)
	_, ok = rt.NodeContext.Get("mine")
	assert.True(t, ok, "node context survives a redeploy")
	v, _ = e.GlobalContext().Get("g")
	assert.Equal(t, "x", v)

	require.NoError(t, e.Undeploy("f"))
	require.NoError(t, e.DeployFlow("f"))
	_, ok = probe.runtime(t).FlowContext.Get("count")
	assert.True(t, ok, "and an undeploy")
}

func TestContextCleanedForRemovedNodesAndDeletedFlows(t *testing.T) {
	probe := &contextProbe{}
	spy := newSpyStorage()
	e := contextEngine(t, probe, map[string]registry.ContextStorage{"default": spy}, "")
	defer e.Stop()

	require.NoError(t, e.Deploy(newFlow("f", map[string]string{"p": "probe", "q": "probe"})))
	probe.runtime(t)
	require.NoError(t, e.Deploy(newFlow("f", map[string]string{"p": "probe"})))
	probe.runtime(t)
	assert.Equal(t, []string{"node:f/q"}, spy.deletedKeys())

	require.NoError(t, e.DeleteFlow("f"))
	assert.ElementsMatch(t, []string{"node:f/q", "flow:f", "node:f/p"}, spy.deletedKeys())
}

func TestNamedContextStores(t *testing.T) {
	probe := &contextProbe{}
	mem, file := newSpyStorage(), newSpyStorage()
	e := contextEngine(t, probe, map[string]registry.ContextStorage{"default": mem, "file": file}, "")

	require.NoError(t, e.Deploy(newFlow("f", map[string]string{"p": "probe"})))
	rt := probe.runtime(t)
	rt.Context(ContextScopeFlow, "file").Set("persisted", 1)
	rt.Context(ContextScopeFlow, "").Set("volatile", 2)
	rt.Context(ContextScopeGlobal, "nope").Set("fallback", 3)

	_, ok := file.Open(ContextScopeFlow, "f").Get("persisted")
	assert.True(t, ok)
	_, ok = file.Open(ContextScopeFlow, "f").Get("volatile")
	assert.False(t, ok)
	_, ok = mem.Open(ContextScopeGlobal, "").Get("fallback")
	assert.True(t, ok, "an unknown store falls back to the default")
	rt.Context(ContextScopeNode, "file").Set("n", 1)
	_, ok = file.Open(ContextScopeNode, "f/p").Get("n")
	assert.True(t, ok)
	assert.Equal(t, []string{"default", "file"}, e.ContextStoreNames())

	require.NoError(t, e.Undeploy("f"))
	assert.Equal(t, int32(1), file.flushes.Load(), "undeploy flushes")
	require.NoError(t, e.Stop())
	assert.Equal(t, int32(1), file.closes.Load(), "stop closes")
	assert.Equal(t, int32(1), mem.closes.Load())
}

func TestDefaultContextStoreAlias(t *testing.T) {
	probe := &contextProbe{}
	file := newSpyStorage()
	stores := map[string]registry.ContextStorage{"default": file, "file": file, "mem": registry.NewMemoryStorage()}
	e := contextEngine(t, probe, stores, "file")
	e.GlobalContext().Set("k", 1)
	_, ok := file.Open(ContextScopeGlobal, "").Get("k")
	assert.True(t, ok)
	require.NoError(t, e.Stop())
	assert.Equal(t, int32(1), file.closes.Load(), "an aliased storage is closed once")
}

func TestOpenContextReachesWhatNodesUse(t *testing.T) {
	probe := &contextProbe{}
	file := registry.NewMemoryStorage()
	stores := map[string]registry.ContextStorage{"memory": registry.NewMemoryStorage(), "file": file}
	stores["default"] = stores["memory"]
	e := contextEngine(t, probe, stores, "default")
	defer e.Stop()

	require.NoError(t, e.Deploy(newFlow("f", map[string]string{"p": "probe"})))
	rt := probe.runtime(t)
	rt.NodeContext.Set("n", 1)
	rt.FlowContext.Set("fl", 2)
	rt.GlobalContext.Set("g", 3)

	node, err := e.OpenContext("", ContextScopeNode, "p")
	require.NoError(t, err)
	v, ok := node.Get("n")
	assert.True(t, ok)
	assert.Equal(t, 1, v)

	flow, err := e.OpenContext("memory", ContextScopeFlow, "f")
	require.NoError(t, err)
	v, _ = flow.Get("fl")
	assert.Equal(t, 2, v)

	global, err := e.OpenContext("", ContextScopeGlobal, "")
	require.NoError(t, err)
	global.Delete("g")
	_, ok = rt.GlobalContext.Get("g")
	assert.False(t, ok, "a delete reaches the running node")

	other, err := e.OpenContext("file", ContextScopeGlobal, "")
	require.NoError(t, err)
	assert.Empty(t, other.Keys())

	_, err = e.OpenContext("nope", ContextScopeGlobal, "")
	assert.ErrorIs(t, err, ErrUnknownContextStore)
	_, err = e.OpenContext("", ContextScopeFlow, "missing")
	assert.ErrorIs(t, err, ErrFlowNotFound)
	_, err = e.OpenContext("", ContextScopeNode, "missing")
	assert.ErrorIs(t, err, ErrNodeNotFound)

	assert.Equal(t, []string{"default", "file", "memory"}, e.ContextStoreNames())
	assert.Equal(t, []string{"file", "memory"}, e.DistinctContextStores(), "the alias is listed once")
}
