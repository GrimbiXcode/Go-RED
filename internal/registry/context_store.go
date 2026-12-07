package registry

import "sync"

// ContextStore is one scope of Node-RED style context: a node's own context,
// a flow's context or the global context. The engine decides which
// implementation backs a scope; nodes only see this interface (through
// NodeRuntime and nodes/base.Resolvers), so persistent or named stores can
// replace the in-memory one without touching nodes.
//
// Implementations must be safe for concurrent use. The methods do not return
// errors: a persistent store keeps its working set in memory and writes it
// out in the background (as Node-RED's localfilesystem store does), so a
// read or write never waits for the disk.
type ContextStore interface {
	Get(key string) (any, bool)
	Set(key string, value any)
	Delete(key string)
	Keys() []string
}

// MemoryContext is the in-memory ContextStore, the only implementation so
// far. Values are stored as given, not copied.
type MemoryContext struct {
	mu   sync.RWMutex
	data map[string]any
}

// NewMemoryContext returns an empty in-memory context store.
func NewMemoryContext() *MemoryContext {
	return &MemoryContext{data: make(map[string]any)}
}

// Get returns the value stored under key.
func (s *MemoryContext) Get(key string) (any, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	val, ok := s.data[key]
	return val, ok
}

// Set stores value under key.
func (s *MemoryContext) Set(key string, value any) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.data[key] = value
}

// Delete removes key.
func (s *MemoryContext) Delete(key string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.data, key)
}

// Keys returns the stored keys in no particular order.
func (s *MemoryContext) Keys() []string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	keys := make([]string, 0, len(s.data))
	for k := range s.data {
		keys = append(keys, k)
	}
	return keys
}
