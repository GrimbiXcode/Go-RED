package remotelink

import (
	"sync"

	"github.com/GrimbiXcode/Go-RED/internal/nodes/base"
)

// remembered is how many messages Seen knows.
const remembered = 5000

// Seen recognizes messages that come a second time: a sender with a buffer
// repeats one if it did not get the confirmation, and a broker does the same.
type Seen struct {
	mu    sync.Mutex
	known map[string]*seenMessage
	done  []string // those that are through, the oldest first
}

type seenMessage struct {
	done bool
	// copies came while the first one was under way.
	copies []base.Receipt
}

// First returns the receipt for a message that is new, and nil for a copy. A
// copy ends together with the first one: if the flow stops before it is
// through with that, the broker must not believe that it was.
func (s *Seen) First(id string, r base.Receipt) base.Receipt {
	s.mu.Lock()
	if m := s.known[id]; m != nil {
		if !m.done {
			m.copies = append(m.copies, r)
			s.mu.Unlock()
			return nil
		}
		s.mu.Unlock()
		r.Ack()
		return nil
	}
	if s.known == nil {
		s.known = map[string]*seenMessage{}
	}
	s.known[id] = &seenMessage{}
	s.mu.Unlock()
	return &seenReceipt{s, id, r}
}

type seenReceipt struct {
	seen *Seen
	id   string
	base.Receipt
}

func (r *seenReceipt) Ack() {
	for _, c := range r.seen.end(r.id, true) {
		c.Ack()
	}
	r.Receipt.Ack()
}

func (r *seenReceipt) Return() bool {
	copies := r.seen.end(r.id, false)
	kept := r.Receipt.Return()
	for _, c := range copies {
		kept = c.Return() || kept
	}
	return kept
}

// end returns the copies of a message.
func (s *Seen) end(id string, done bool) []base.Receipt {
	s.mu.Lock()
	defer s.mu.Unlock()
	m := s.known[id]
	if m == nil || m.done {
		return nil
	}
	copies := m.copies
	m.copies = nil
	if !done {
		delete(s.known, id)
		return copies
	}
	m.done = true
	if s.done = append(s.done, id); len(s.done) > remembered {
		delete(s.known, s.done[0])
		s.done = s.done[1:]
	}
	return copies
}
