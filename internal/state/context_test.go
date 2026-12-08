package state

import (
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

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
