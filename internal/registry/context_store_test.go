package registry

import (
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestMemoryContext(t *testing.T) {
	t.Run("Get on an empty store returns false", func(t *testing.T) {
		s := NewMemoryContext()
		_, ok := s.Get("missing")
		assert.False(t, ok)
	})

	t.Run("Set then Get returns the stored value", func(t *testing.T) {
		s := NewMemoryContext()
		s.Set("counter", 42)

		v, ok := s.Get("counter")
		assert.True(t, ok)
		assert.Equal(t, 42, v)
	})

	t.Run("Set overwrites an existing value", func(t *testing.T) {
		s := NewMemoryContext()
		s.Set("key", "first")
		s.Set("key", "second")

		v, _ := s.Get("key")
		assert.Equal(t, "second", v)
	})

	t.Run("Delete removes a key", func(t *testing.T) {
		s := NewMemoryContext()
		s.Set("key", "value")
		s.Delete("key")

		_, ok := s.Get("key")
		assert.False(t, ok)
	})

	t.Run("Delete on a missing key is a no-op", func(t *testing.T) {
		s := NewMemoryContext()
		s.Delete("missing")
	})

	t.Run("Keys returns every stored key", func(t *testing.T) {
		s := NewMemoryContext()
		s.Set("a", 1)
		s.Set("b", 2)

		assert.ElementsMatch(t, []string{"a", "b"}, s.Keys())
	})

	t.Run("is safe for concurrent use", func(t *testing.T) {
		s := NewMemoryContext()
		var wg sync.WaitGroup
		for i := 0; i < 50; i++ {
			wg.Add(1)
			go func(i int) {
				defer wg.Done()
				s.Set("key", i)
				s.Get("key")
				s.Keys()
			}(i)
		}
		wg.Wait()
	})
}

func TestMemoryStorage(t *testing.T) {
	m := NewMemoryStorage()
	a := m.Open(ContextScopeFlow, "f1")
	a.Set("k", 1)
	assert.Same(t, a, m.Open(ContextScopeFlow, "f1"), "Open returns the same store until Delete")
	assert.NotSame(t, a, m.Open(ContextScopeNode, "f1"), "scopes are separate")

	m.Delete(ContextScopeFlow, "f1")
	_, ok := m.Open(ContextScopeFlow, "f1").Get("k")
	assert.False(t, ok, "Delete drops the values")
	assert.NoError(t, m.Flush())
	assert.NoError(t, m.Close())
}

func TestMemoryStorageClean(t *testing.T) {
	m := NewMemoryStorage()
	for _, k := range []struct {
		scope ContextScope
		id    string
	}{{ContextScopeGlobal, ""}, {ContextScopeFlow, "f"}, {ContextScopeFlow, "f/sf"}, {ContextScopeNode, "f/a"}, {ContextScopeNode, "f/b"}, {ContextScopeNode, "fx/a"}} {
		m.Open(k.scope, k.id).Set("v", 1)
	}
	m.Clean("f", func(scope ContextScope, id string) bool { return id == "f/a" })
	has := func(scope ContextScope, id string) bool { _, ok := m.Open(scope, id).Get("v"); return ok }
	assert.True(t, has(ContextScopeGlobal, ""))
	assert.True(t, has(ContextScopeFlow, "f"), "the flow's own context stays")
	assert.False(t, has(ContextScopeFlow, "f/sf"))
	assert.True(t, has(ContextScopeNode, "f/a"))
	assert.False(t, has(ContextScopeNode, "f/b"))
	assert.True(t, has(ContextScopeNode, "fx/a"), "a flow whose ID starts alike is not touched")
}
