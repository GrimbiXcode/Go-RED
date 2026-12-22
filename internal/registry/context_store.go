package registry

import (
	"strings"
	"sync"
)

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
//
// A store may share its values with every reader: do not change what Get
// returned or what was passed to Set, nor put it into a message. Copy it
// with CloneValue first, as typed values and the Function node do.
type ContextStore interface {
	Get(key string) (any, bool)
	Set(key string, value any)
	Delete(key string)
	Keys() []string
}

// ContextScope names a context scope: a node's own context, a flow's or the
// global one.
type ContextScope string

// Context scopes.
const (
	ContextScopeNode   ContextScope = "node"
	ContextScopeFlow   ContextScope = "flow"
	ContextScopeGlobal ContextScope = "global"
)

// ContextStorage is one named context store, an entry of Node-RED's
// contextStorage setting ("memory", "localfilesystem", ...). It hands out
// the ContextStore of every scope instance: the global context (id ""), a
// flow's (the flow ID) and a node's ("<flowID>/<nodeID>").
//
// Open returns the same store for the same scope and id until Delete
// removes it, so context outlives a redeploy as in Node-RED. Flush writes
// pending changes of a persistent storage now; Close flushes and releases
// it. Implementations must be safe for concurrent use.
//
// Clean removes, like Node-RED's context.clean, every node context of the
// flow flowID ("<flowID>/<nodeID>") and every flow context below it
// ("<flowID>/<instanceID>", subflow instances) for which keep returns
// false, including those the storage holds from earlier runs and has not
// opened since. The flow's own context (id flowID) is never touched.
type ContextStorage interface {
	Open(scope ContextScope, id string) ContextStore
	Delete(scope ContextScope, id string)
	Clean(flowID string, keep func(scope ContextScope, id string) bool)
	Flush() error
	Close() error
}

// MemoryStorage is the "memory" ContextStorage: every scope instance is a
// MemoryContext, kept until Delete. Nothing survives a restart.
type MemoryStorage struct {
	mu     sync.Mutex
	stores map[string]*MemoryContext
}

// NewMemoryStorage returns an empty memory storage.
func NewMemoryStorage() *MemoryStorage {
	return &MemoryStorage{stores: make(map[string]*MemoryContext)}
}

// Open implements ContextStorage.
func (m *MemoryStorage) Open(scope ContextScope, id string) ContextStore {
	key := string(scope) + "/" + id
	m.mu.Lock()
	defer m.mu.Unlock()
	s, ok := m.stores[key]
	if !ok {
		s = NewMemoryContext()
		m.stores[key] = s
	}
	return s
}

// Delete implements ContextStorage.
func (m *MemoryStorage) Delete(scope ContextScope, id string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.stores, string(scope)+"/"+id)
}

// Clean implements ContextStorage.
func (m *MemoryStorage) Clean(flowID string, keep func(scope ContextScope, id string) bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for key := range m.stores {
		scope, id, _ := strings.Cut(key, "/")
		if CleanCandidate(ContextScope(scope), id, flowID) && !keep(ContextScope(scope), id) {
			delete(m.stores, key)
		}
	}
}

// CleanCandidate reports whether a scope instance belongs to the flow
// flowID in the sense of ContextStorage.Clean: a node context of the flow
// or a flow context below it.
func CleanCandidate(scope ContextScope, id, flowID string) bool {
	if scope != ContextScopeNode && scope != ContextScopeFlow {
		return false
	}
	return strings.HasPrefix(id, flowID+"/") && len(id) > len(flowID)+1
}

// Flush implements ContextStorage; there is nothing to write.
func (m *MemoryStorage) Flush() error { return nil }

// Close implements ContextStorage.
func (m *MemoryStorage) Close() error { return nil }

// MemoryContext is the in-memory ContextStore. Values are stored as given,
// not copied.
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
