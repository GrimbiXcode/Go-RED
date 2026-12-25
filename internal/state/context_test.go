package state

import (
	"context"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/GrimbiXcode/Go-RED/internal/engine"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

func openContextStorage(t *testing.T, dir string) *FileContextStorage {
	t.Helper()
	d, err := OpenDataDir(dir)
	require.NoError(t, err)
	s, err := NewFileContextStorage(d, "file", time.Hour)
	require.NoError(t, err)
	return s
}

func TestFileContextPersistsAcrossRestart(t *testing.T) {
	dir := t.TempDir()
	s := openContextStorage(t, dir)
	s.Open(registry.ContextScopeGlobal, "").Set("g", "global")
	s.Open(registry.ContextScopeFlow, "f1").Set("count", 3.0)
	s.Open(registry.ContextScopeNode, "f1/a1b2.c3").Set("list", []any{"x", map[string]any{"y": true}})
	require.NoError(t, s.Close())

	for _, p := range []string{"context/file/global.json", "context/file/flow/f1.json", "context/file/node/f1/~613162322e6333.json"} {
		info, err := os.Stat(filepath.Join(dir, p))
		require.NoError(t, err, p)
		assert.Equal(t, os.FileMode(0o600), info.Mode().Perm(), p)
	}

	s = openContextStorage(t, dir)
	defer s.Close()
	v, ok := s.Open(registry.ContextScopeFlow, "f1").Get("count")
	assert.True(t, ok)
	assert.Equal(t, 3.0, v)
	v, _ = s.Open(registry.ContextScopeNode, "f1/a1b2.c3").Get("list")
	assert.Equal(t, []any{"x", map[string]any{"y": true}}, v)
	v, _ = s.Open(registry.ContextScopeGlobal, "").Get("g")
	assert.Equal(t, "global", v)
	assert.Equal(t, []string{"count"}, s.Open(registry.ContextScopeFlow, "f1").Keys())
}

func TestFileContextKeepsBuffersAndTimes(t *testing.T) {
	dir := t.TempDir()
	at := time.Date(2026, 1, 2, 3, 4, 5, 6, time.UTC)
	values := map[string]any{"raw": []byte{0xff, 0}, "deep": []any{map[string]any{"b": []byte("x")}}, "at": at, "$": map[string]any{"$bytes": "no"}}
	s := openContextStorage(t, dir)
	for k, v := range values {
		s.Open(registry.ContextScopeGlobal, "").Set(k, v)
	}
	require.NoError(t, s.Close())
	s = openContextStorage(t, dir)
	for k, want := range values {
		v, _ := s.Open(registry.ContextScopeGlobal, "").Get(k)
		assert.Equal(t, want, v, k)
	}
	require.NoError(t, s.Close())

	// A file of an older version, with an object that only looks like a time.
	require.NoError(t, os.WriteFile(filepath.Join(dir, "context/file/global.json"), []byte(`{"n":1,"odd":{"$time":"noon"}}`), 0o600))
	s = openContextStorage(t, dir)
	defer s.Close()
	v, _ := s.Open(registry.ContextScopeGlobal, "").Get("odd")
	assert.Equal(t, map[string]any{"$time": "noon"}, v)
	v, _ = s.Open(registry.ContextScopeGlobal, "").Get("n")
	assert.Equal(t, 1.0, v)
}

func TestFileContextWritesLazily(t *testing.T) {
	dir := t.TempDir()
	s := openContextStorage(t, dir)
	defer s.Close()
	ctx := s.Open(registry.ContextScopeFlow, "f1")
	assert.Same(t, ctx, s.Open(registry.ContextScopeFlow, "f1"))
	ctx.Set("k", 1.0)
	file := filepath.Join(dir, "context/file/flow/f1.json")
	_, err := os.Stat(file)
	assert.True(t, os.IsNotExist(err), "nothing is written before a flush")

	require.NoError(t, s.Flush())
	_, err = os.Stat(file)
	require.NoError(t, err)

	ctx.Delete("k")
	require.NoError(t, s.Flush())
	_, err = os.Stat(file)
	assert.True(t, os.IsNotExist(err), "an empty context has no file")
}

func TestFileContextFlushInterval(t *testing.T) {
	dir := t.TempDir()
	d, err := OpenDataDir(dir)
	require.NoError(t, err)
	s, err := NewFileContextStorage(d, "file", 10*time.Millisecond)
	require.NoError(t, err)
	defer s.Close()
	s.Open(registry.ContextScopeGlobal, "").Set("k", "v")
	assert.Eventually(t, func() bool {
		_, err := os.Stat(filepath.Join(dir, "context/file/global.json"))
		return err == nil
	}, 2*time.Second, 5*time.Millisecond)
}

func TestFileContextCopiesValues(t *testing.T) {
	s := openContextStorage(t, t.TempDir())
	defer s.Close()
	ctx := s.Open(registry.ContextScopeFlow, "f")
	value := map[string]any{"n": 1.0}
	ctx.Set("obj", value)
	value["n"] = 2.0
	got, _ := ctx.Get("obj")
	assert.Equal(t, 1.0, got.(map[string]any)["n"], "Set copies")
	got.(map[string]any)["n"] = 3.0
	again, _ := ctx.Get("obj")
	assert.Equal(t, 1.0, again.(map[string]any)["n"], "Get copies")
}

func TestFileContextDelete(t *testing.T) {
	dir := t.TempDir()
	s := openContextStorage(t, dir)
	defer s.Close()
	s.Open(registry.ContextScopeNode, "f/n").Set("k", 1.0)
	require.NoError(t, s.Flush())
	s.Delete(registry.ContextScopeNode, "f/n")
	_, err := os.Stat(filepath.Join(dir, "context/file/node/f"))
	assert.True(t, os.IsNotExist(err), "the file and the empty flow directory are gone")
	_, ok := s.Open(registry.ContextScopeNode, "f/n").Get("k")
	assert.False(t, ok)
}

func TestFileContextUnencodableValue(t *testing.T) {
	dir := t.TempDir()
	s := openContextStorage(t, dir)
	ctx := s.Open(registry.ContextScopeGlobal, "")
	ctx.Set("ch", make(chan int))
	ctx.Set("ok", "yes")
	require.NoError(t, s.Close())
	s = openContextStorage(t, dir)
	defer s.Close()
	assert.Equal(t, []string{"ok"}, s.Open(registry.ContextScopeGlobal, "").Keys())
}

func TestFileContextBrokenFile(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "context/file"), 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "context/file/global.json"), []byte("{nope"), 0o600))
	s := openContextStorage(t, dir)
	defer s.Close()
	assert.Empty(t, s.Open(registry.ContextScopeGlobal, "").Keys())
}

func TestFileContextConcurrent(t *testing.T) {
	s := openContextStorage(t, t.TempDir())
	ctx := s.Open(registry.ContextScopeFlow, "f")
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			for j := 0; j < 100; j++ {
				ctx.Set("k", map[string]any{"i": float64(i), "j": float64(j)})
				_, _ = ctx.Get("k")
				if j%10 == 0 {
					_ = s.Flush()
				}
			}
		}(i)
	}
	wg.Wait()
	require.NoError(t, s.Close())
	require.NoError(t, s.Close(), "Close is idempotent")
}

func TestFileContextRejectsBadName(t *testing.T) {
	d, err := OpenDataDir(t.TempDir())
	require.NoError(t, err)
	_, err = NewFileContextStorage(d, "../x", 0)
	assert.Error(t, err)
}

func TestFileContextClean(t *testing.T) {
	dir := t.TempDir()
	s := openContextStorage(t, dir)
	s.Open(registry.ContextScopeGlobal, "").Set("g", 1.0)
	s.Open(registry.ContextScopeFlow, "f").Set("own", 1.0)
	s.Open(registry.ContextScopeFlow, "f/sf1").Set("instance", 1.0)
	s.Open(registry.ContextScopeFlow, "f/sf2").Set("instance", 1.0)
	s.Open(registry.ContextScopeFlow, "other").Set("x", 1.0)
	s.Open(registry.ContextScopeNode, "f/keep").Set("k", 1.0)
	s.Open(registry.ContextScopeNode, "f/gone.1").Set("k", 1.0)
	s.Open(registry.ContextScopeNode, "other/gone").Set("k", 1.0)
	require.NoError(t, s.Close())

	// A new storage has opened nothing: Clean finds the files on disk.
	s = openContextStorage(t, dir)
	defer s.Close()
	s.Clean("f", func(scope registry.ContextScope, id string) bool {
		return id == "f/keep" || id == "f/sf1"
	})
	for p, want := range map[string]bool{
		"global.json":                            true,
		"flow/f.json":                            true,
		"flow/" + fileName("f/sf1") + ".json":    true,
		"flow/" + fileName("f/sf2") + ".json":    false,
		"flow/other.json":                        true,
		"node/f/keep.json":                       true,
		"node/f/" + fileName("gone.1") + ".json": false,
		"node/other/gone.json":                   true,
	} {
		_, err := os.Stat(filepath.Join(dir, "context/file", p))
		assert.Equal(t, want, err == nil, p)
	}
}

// ctxNode is a node that does nothing; its context is set from outside.
type ctxNode struct{}

func (ctxNode) SetConfig(map[string]any) error { return nil }
func (ctxNode) Start(ctx context.Context, _ registry.Output) error {
	<-ctx.Done()
	return nil
}

// TestContextOfNodesRemovedWhileDownGoesOnDeploy is the case Node-RED's
// context.clean covers: a node is deleted, the server restarts, the flow
// is deployed; the context file of the node is gone, the others stay.
func TestContextOfNodesRemovedWhileDownGoesOnDeploy(t *testing.T) {
	dir := t.TempDir()
	reg := registry.NewNodeRegistry()
	require.NoError(t, reg.RegisterFactory("ctx", func() registry.Node { return ctxNode{} }, registry.NodeMetadata{Type: "ctx"}))
	flow := engine.NewFlow("f", "f")
	flow.Nodes["a"] = &engine.Node{ID: "a", Type: "ctx"}
	flow.Nodes["b"] = &engine.Node{ID: "b", Type: "ctx"}

	run := func(deploy *engine.Flow) {
		s := openContextStorage(t, dir)
		e := engine.NewFlowEngine(engine.EngineConfig{ContextStores: map[string]registry.ContextStorage{"default": s}}, reg)
		require.NoError(t, e.Start())
		if deploy != nil {
			require.NoError(t, e.Deploy(deploy))
		}
		s.Open(registry.ContextScopeNode, "f/a").Set("n", 1.0)
		if deploy == flow {
			s.Open(registry.ContextScopeNode, "f/b").Set("n", 1.0)
		}
		require.NoError(t, e.Stop())
	}
	run(flow)
	b := filepath.Join(dir, "context/file/node/f/b.json")
	_, err := os.Stat(b)
	require.NoError(t, err)

	smaller := flow.Clone()
	delete(smaller.Nodes, "b")
	run(smaller)
	_, err = os.Stat(b)
	assert.True(t, os.IsNotExist(err), "the context of the removed node is gone")
	_, err = os.Stat(filepath.Join(dir, "context/file/node/f/a.json"))
	assert.NoError(t, err, "the context of the other node stays")
}
