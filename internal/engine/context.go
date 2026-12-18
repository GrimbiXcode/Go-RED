package engine

import (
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
// none, when the flow goes).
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
