package queuenode

import (
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

// Backlog is what a running queue node has on disk; the instances of a node in
// a subflow are one.
type Backlog struct {
	FlowID, NodeID string
	Messages       int
	Bytes          int64
	// Oldest is when the oldest message came, zero if there is none.
	Oldest time.Time
}

var (
	runningMu sync.Mutex
	running   = map[*Node]bool{}
)

func register(n *Node) {
	runningMu.Lock()
	defer runningMu.Unlock()
	running[n] = true
}

func unregister(n *Node) {
	runningMu.Lock()
	defer runningMu.Unlock()
	delete(running, n)
}

// Backlogs lists the running queue nodes.
func Backlogs() []Backlog {
	runningMu.Lock()
	nodes := make([]*Node, 0, len(running))
	for n := range running {
		nodes = append(nodes, n)
	}
	runningMu.Unlock()

	byNode := map[[2]string]*Backlog{}
	for _, n := range nodes {
		key := [2]string{n.rt.FlowID, n.rt.NodeID}
		b := byNode[key]
		if b == nil {
			b = &Backlog{FlowID: key[0], NodeID: key[1]}
			byNode[key] = b
		}
		messages, bytes, oldest := n.backlog()
		b.Messages += messages
		b.Bytes += bytes
		if !oldest.IsZero() && (b.Oldest.IsZero() || oldest.Before(b.Oldest)) {
			b.Oldest = oldest
		}
	}
	all := make([]Backlog, 0, len(byNode))
	for _, b := range byNode {
		all = append(all, *b)
	}
	slices.SortFunc(all, func(a, b Backlog) int {
		return strings.Compare(a.FlowID+"\x00"+a.NodeID, b.FlowID+"\x00"+b.NodeID)
	})
	return all
}

func (n *Node) backlog() (messages int, bytes int64, oldest time.Time) {
	n.mu.Lock()
	defer n.mu.Unlock()
	see := func(e *entry) {
		if oldest.IsZero() || e.At.Before(oldest) {
			oldest = e.At
		}
	}
	for _, e := range n.underWay {
		see(e)
	}
	if e := n.takeLocked(); e != nil {
		see(e)
		n.putBackLocked(e)
	}
	return n.entries, n.entryBytes, oldest
}

var (
	_ registry.InputNode = (*Node)(nil)
	_ registry.Starter   = (*Node)(nil)
	_ registry.Opener    = (*Node)(nil)
	_ registry.Closeable = (*Node)(nil)
)
