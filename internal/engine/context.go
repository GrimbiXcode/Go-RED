package engine

import (
	"fmt"
	"log/slog"
	"sort"

	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

// ContextScope names a context scope (registry.ContextScope).
type ContextScope = registry.ContextScope

// Context scopes, re-exported from registry.
const (
	ContextScopeNode   = registry.ContextScopeNode
	ContextScopeFlow   = registry.ContextScopeFlow
	ContextScopeGlobal = registry.ContextScopeGlobal
)

// defaultContextStoreName is the store name Node-RED uses for the default.
const defaultContextStoreName = "default"

// nodeContextID is the scope id of a node's context: "<flowID>/<nodeID>".
func nodeContextID(flowID, nodeID string) string {
	return flowID + "/" + nodeID
}

// initContexts sets up the named context stores from the config: a single
// memory store when none are configured, and picks the default one.
func (e *FlowEngine) initContexts() {
	e.contexts = e.config.ContextStores
	if len(e.contexts) == 0 {
		e.contexts = map[string]registry.ContextStorage{defaultContextStoreName: registry.NewMemoryStorage()}
	}
	name := e.config.DefaultContextStore
	if name == "" {
		name = defaultContextStoreName
	}
	storage, ok := e.contexts[name]
	if !ok {
		// No store with that name: the alphabetically first one, so the
		// choice is at least stable.
		names := make([]string, 0, len(e.contexts))
		for n := range e.contexts {
			names = append(names, n)
		}
		sort.Strings(names)
		if e.config.DefaultContextStore != "" || len(names) > 1 {
			slog.Warn("default context store not configured, using another one", "wanted", name, "using", names[0])
		}
		storage = e.contexts[names[0]]
		name = names[0]
	}
	e.defaultContext = storage
	e.defaultContextName = name
	e.globalContext = storage.Open(ContextScopeGlobal, "")
}

// contextStorage returns the named store; "" and unknown names give the
// default one (an unknown name is logged once, as Node-RED does).
func (e *FlowEngine) contextStorage(name string) registry.ContextStorage {
	if name == "" {
		return e.defaultContext
	}
	if s, ok := e.contexts[name]; ok {
		return s
	}
	if _, seen := e.warnedStores.LoadOrStore(name, true); !seen {
		slog.Warn("unknown context store, using the default store", "store", name)
	}
	return e.defaultContext
}

// OpenContext returns a context outside of any deploy, for reading and
// changing it through the admin API: the global context, a flow's (id is
// the flow ID) or a node's (id is the ID of a node at the top level of a
// flow; the flow is found by it). store "" is the default store; a name
// that is not configured is ErrUnknownContextStore, an unknown flow
// ErrFlowNotFound, an unknown node ErrNodeNotFound. The context is the one
// the running nodes use.
func (e *FlowEngine) OpenContext(store string, scope ContextScope, id string) (registry.ContextStore, error) {
	storage := e.defaultContext
	if store != "" {
		s, ok := e.contexts[store]
		if !ok {
			return nil, fmt.Errorf("%w: %s", ErrUnknownContextStore, store)
		}
		storage = s
	}
	switch scope {
	case ContextScopeGlobal:
		return storage.Open(ContextScopeGlobal, ""), nil
	case ContextScopeFlow:
		e.mu.RLock()
		_, ok := e.flows[id]
		e.mu.RUnlock()
		if !ok {
			return nil, fmt.Errorf("%w: %s", ErrFlowNotFound, id)
		}
		return storage.Open(ContextScopeFlow, id), nil
	case ContextScopeNode:
		e.mu.RLock()
		flowID := ""
		ids := make([]string, 0, len(e.flows))
		for fid := range e.flows {
			ids = append(ids, fid)
		}
		sort.Strings(ids)
		for _, fid := range ids {
			if _, ok := e.flows[fid].Nodes[id]; ok {
				flowID = fid
				break
			}
		}
		e.mu.RUnlock()
		if flowID == "" {
			return nil, fmt.Errorf("%w: %s", ErrNodeNotFound, id)
		}
		return storage.Open(ContextScopeNode, nodeContextID(flowID, id)), nil
	}
	return nil, fmt.Errorf("unknown context scope %q", scope)
}

// DefaultContextStore is the name of the default context store.
func (e *FlowEngine) DefaultContextStore() string { return e.defaultContextName }

// ContextStoreNames lists the configured context store names, sorted.
func (e *FlowEngine) ContextStoreNames() []string {
	names := make([]string, 0, len(e.contexts))
	for n := range e.contexts {
		names = append(names, n)
	}
	sort.Strings(names)
	return names
}

// DistinctContextStores lists the configured store names like
// ContextStoreNames, without "default" when it only names another store
// ("default: file"), so that every store appears once.
func (e *FlowEngine) DistinctContextStores() []string {
	names := make([]string, 0, len(e.contexts))
	for n, storage := range e.contexts {
		if !e.isAlias(n, storage) {
			names = append(names, n)
		}
	}
	sort.Strings(names)
	return names
}

// isAlias reports whether name only names a storage that another name
// also holds (the "default: file" form); the other name is the real one.
func (e *FlowEngine) isAlias(name string, storage registry.ContextStorage) bool {
	if name != "default" {
		return false
	}
	for other, s := range e.contexts {
		if other != name && s == storage {
			return true
		}
	}
	return false
}

// storages returns every configured storage once (an alias such as
// default: file maps two names to one storage).
func (e *FlowEngine) storages() []registry.ContextStorage {
	seen := make(map[registry.ContextStorage]bool, len(e.contexts))
	out := make([]registry.ContextStorage, 0, len(e.contexts))
	for _, n := range e.ContextStoreNames() {
		s := e.contexts[n]
		if !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	return out
}

// deleteContexts removes one scope instance from every store.
func (e *FlowEngine) deleteContexts(scope ContextScope, id string) {
	for _, s := range e.storages() {
		s.Delete(scope, id)
	}
}

// cleanContexts removes from every store the node contexts of flowID and
// the flow contexts of its subflow instances that are not in nodes or
// flows, the ids contextIDs gives for what the flow deploys now (nil for
// none, when the flow goes). The queues of nodes that are gone go with them,
// the failed messages (failed.go) only with the flow.
func (e *FlowEngine) cleanContexts(flowID string, nodes, flows map[string]bool) {
	keep := func(scope ContextScope, id string) bool {
		if scope == ContextScopeNode {
			return nodes[id]
		}
		return flows[id]
	}
	for _, s := range e.storages() {
		s.Clean(flowID, keep)
	}
	if e.config.Queues != nil {
		e.config.Queues.CleanQueues(flowID, func(id string) bool {
			return nodes[id] || nodes != nil && id == failedQueueID(flowID)
		})
	}
}

// flushContexts writes pending context changes of every store; failures
// are logged.
func (e *FlowEngine) flushContexts() {
	for _, s := range e.storages() {
		if err := s.Flush(); err != nil {
			slog.Error("failed to flush context store", "err", err)
		}
	}
}

// closeContexts flushes and closes every store (engine shutdown).
func (e *FlowEngine) closeContexts() {
	for _, s := range e.storages() {
		if err := s.Close(); err != nil {
			slog.Error("failed to close context store", "err", err)
		}
	}
}
