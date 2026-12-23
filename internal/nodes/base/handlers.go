package base

import "sync"

// Handlers are the functions that want to know what a shared connection
// receives. Its config node may outlive the nodes that use it, so each of
// them takes its handler back when it ends. The zero value is ready.
type Handlers[F any] struct {
	mu   sync.Mutex
	list []*F
}

// Add registers f until the returned function is called.
func (h *Handlers[F]) Add(f F) (remove func()) {
	entry := &f
	h.mu.Lock()
	defer h.mu.Unlock()
	h.list = append(h.list, entry)
	return func() {
		h.mu.Lock()
		defer h.mu.Unlock()
		for i, other := range h.list {
			if other == entry {
				h.list = append(h.list[:i:i], h.list[i+1:]...)
				return
			}
		}
	}
}

// All returns the registered functions, oldest first.
func (h *Handlers[F]) All() []F {
	h.mu.Lock()
	defer h.mu.Unlock()
	out := make([]F, len(h.list))
	for i, f := range h.list {
		out[i] = *f
	}
	return out
}
