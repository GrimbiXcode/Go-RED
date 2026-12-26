package engine

import (
	"errors"
	"strings"
	"sync"
	"time"

	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

// Buffers.
//
// An output node whose type allows it (registry.NodeMetadata.Buffer) can have
// a buffer: a queue on disk in front of it, which keeps each message until the
// node is through with it. For the runtime it is an instance of its own, a
// queue node with the ID "<node>#buffer", wired between the node and what is
// connected to it. For everybody else it is a part of the node: its status,
// losses and errors carry the node's ID (nodeInstance.shown).

const (
	bufferSuffix = "#buffer"
	bufferType   = "queue"
	bufferPort   = "output"
)

// ownerOf returns the ID of the node that the instance with the full ID id
// belongs to: itself, or the node whose buffer it is.
func ownerOf(id string) string { return strings.TrimSuffix(id, bufferSuffix) }

// plan is the function plan with the buffers added.
func (e *FlowEngine) plan(def *Flow, subflows map[string]*Subflow) (planned, error) {
	g, err := plan(def, subflows)
	if err != nil {
		return g, err
	}
	buffered := map[string]bool{}
	for _, spec := range g.nodes {
		meta, err := e.registry.GetMetadata(spec.typ)
		if err != nil || meta.Buffer == nil {
			continue
		}
		config := meta.Buffer(spec.config)
		if config == nil {
			continue
		}
		buffered[spec.id] = true
		buffer := spec
		buffer.id += bufferSuffix
		buffer.buffer, buffer.processing = config, ProcessingAuto
		g.nodes = append(g.nodes, buffer)
	}
	for i, w := range g.wires {
		if buffered[w.target] {
			g.wires[i].target += bufferSuffix
		}
	}
	for id := range buffered {
		g.wires = append(g.wires, wireSpec{source: id + bufferSuffix, sourcePort: bufferPort, target: id})
	}
	return g, nil
}

// newBuffer creates the queue of a buffer. A server that blocks queue nodes
// still has buffers: they are a property of another node.
func (e *FlowEngine) newBuffer(spec *nodeSpec, env envFunc) (registry.Node, error) {
	t, ok := e.registry.Lookup(bufferType)
	if !ok {
		return nil, errors.New("this server has no buffers")
	}
	meta, err := e.registry.GetMetadata(spec.typ)
	if err != nil {
		return nil, err
	}
	config, err := meta.ResolveEnv(spec.config, env.resolve)
	if err != nil {
		return nil, err
	}
	node := t.Factory()
	return node, node.SetConfig(meta.Buffer(config))
}

// entry returns the instance that takes the messages for a node: its buffer if
// it has one.
func (fr *flowRuntime) entry(id string) *nodeInstance {
	nodes := fr.nodes()
	if buffer := nodes[id+bufferSuffix]; buffer != nil {
		return buffer
	}
	return nodes[id]
}

// sharedStatus is the one status of a node with a buffer: what the buffer
// says as long as it says something, otherwise what the node says.
type sharedStatus struct {
	mu                   sync.Mutex
	node, buffer, showed registry.Status
}

func (s *sharedStatus) report(events *registry.EventBus, inst *nodeInstance, status registry.Status) {
	s.mu.Lock()
	defer s.mu.Unlock()
	of := &s.node
	if inst.isBuffer() {
		of = &s.buffer
	}
	*of = status
	show := s.buffer
	if show == (registry.Status{}) {
		show = s.node
	}
	// What the node says goes on even if it says it again, as without a buffer.
	if show == s.showed && (inst.isBuffer() || s.buffer != (registry.Status{})) {
		return
	}
	s.showed = show
	events.PublishStatus(registry.NodeStatusEvent{
		FlowID: inst.fr.id, NodeID: inst.local, NodeType: inst.typ, Status: show, Timestamp: time.Now().UTC(),
	})
}

func (inst *nodeInstance) isBuffer() bool { return inst.id != inst.shown }

// buffered reports whether inst is a node with a buffer, or the buffer.
func (fr *flowRuntime) buffered(inst *nodeInstance) bool {
	meta, err := fr.engine.registry.GetMetadata(inst.typ)
	return err == nil && meta.Buffer != nil && meta.Buffer(inst.config) != nil
}

// plus adds the counters of inst, a node or its buffer. A message that went
// through both is one.
func (m NodeMetrics) plus(inst *nodeInstance) NodeMetrics {
	if !inst.isBuffer() {
		m.Messages += inst.messages.Load()
	}
	m.Errors += inst.errors.Load()
	m.Dropped += inst.dropped.Load()
	return m
}

// statusOf returns how inst reports its status, nil for the usual way.
func (fr *flowRuntime) statusOf(inst *nodeInstance) func(registry.Status) {
	if !fr.buffered(inst) {
		return nil
	}
	s, _ := fr.statuses.LoadOrStore(inst.shown, &sharedStatus{})
	return func(status registry.Status) { s.(*sharedStatus).report(inst.sc.events, inst, status) }
}
