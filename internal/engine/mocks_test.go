package engine

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/GrimbiXcode/Go-RED/internal/registry"
	"github.com/stretchr/testify/require"
)

// Mock nodes for engine mechanics tests. They register into isolated
// registries (newTestRegistry), never the global one.

var (
	oneInOneOut = registry.NodeMetadata{Inputs: []registry.Port{{ID: "input"}}, Outputs: []registry.Port{{ID: "output"}}}
	sinkMeta    = registry.NodeMetadata{Inputs: []registry.Port{{ID: "input"}}}
)

// funcNode adapts a function to an InputNode.
type funcNode struct {
	receive func(ctx context.Context, msg registry.Msg, out registry.Output) error
}

func (funcNode) SetConfig(map[string]any) error { return nil }
func (n funcNode) Receive(ctx context.Context, msg registry.Msg, out registry.Output) error {
	return n.receive(ctx, msg, out)
}

// passthrough sends every message on port 0.
func passthrough() registry.Node {
	return funcNode{receive: func(_ context.Context, msg registry.Msg, out registry.Output) error {
		out.Send(0, msg)
		return nil
	}}
}

// captureSinkNode records every message it receives. Tests register the
// same pointer as the factory result so they can inspect it after Deploy.
type captureSinkNode struct {
	mu       sync.Mutex
	received []registry.Msg
}

func (n *captureSinkNode) SetConfig(map[string]any) error { return nil }
func (n *captureSinkNode) Receive(_ context.Context, msg registry.Msg, _ registry.Output) error {
	n.mu.Lock()
	n.received = append(n.received, msg)
	n.mu.Unlock()
	return nil
}

func (n *captureSinkNode) receivedCount() int {
	n.mu.Lock()
	defer n.mu.Unlock()
	return len(n.received)
}

func (n *captureSinkNode) all() []registry.Msg {
	n.mu.Lock()
	defer n.mu.Unlock()
	return append([]registry.Msg(nil), n.received...)
}

func (n *captureSinkNode) last() registry.Msg {
	n.mu.Lock()
	defer n.mu.Unlock()
	if len(n.received) == 0 {
		return nil
	}
	return n.received[len(n.received)-1]
}

// waitFor waits until the sink holds n messages.
func (n *captureSinkNode) waitFor(t *testing.T, count int) []registry.Msg {
	t.Helper()
	require.Eventually(t, func() bool { return n.receivedCount() >= count }, 2*time.Second, time.Millisecond,
		"sink got %d of %d messages", n.receivedCount(), count)
	return n.all()
}

// register adds a node type to reg with factory and metadata.
func register(t *testing.T, reg *registry.NodeRegistry, typ string, meta registry.NodeMetadata, factory func() registry.Node) {
	t.Helper()
	meta.Type = typ
	require.NoError(t, reg.RegisterFactory(typ, factory, meta))
}

// registerSink registers sink under typ (the same instance for every
// deploy).
func registerSink(t *testing.T, reg *registry.NodeRegistry, typ string, sink *captureSinkNode) {
	register(t, reg, typ, sinkMeta, func() registry.Node { return sink })
}

func newTestEngine(reg *registry.NodeRegistry) *FlowEngine {
	e := NewFlowEngine(EngineConfig{
		MessageBufferSize: 100,
		DefaultTimeout:    5 * time.Second,
	}, reg)
	e.Start()
	return e
}

// newFlow builds a flow from node id -> type and connections.
func newFlow(id string, nodes map[string]string, conns ...NodeConnection) *Flow {
	flow := NewFlow(id, id)
	for nodeID, typ := range nodes {
		flow.Nodes[nodeID] = &Node{ID: nodeID, Type: typ}
	}
	for i, c := range conns {
		if c.ID == "" {
			c.ID = "c" + string(rune('a'+i))
		}
		flow.Connections = append(flow.Connections, c)
	}
	return flow
}

// wire is a connection from source port to target.
func wire(source, port, target string) NodeConnection {
	return NodeConnection{SourceNode: source, SourcePort: port, TargetNode: target}
}

// runtimeOf returns the running runtime of flowID, or nil.
func runtimeOf(e *FlowEngine, flowID string) *flowRuntime {
	e.mu.RLock()
	defer e.mu.RUnlock()
	return e.active[flowID]
}

// flowStatus returns the definition status of a known flow.
func flowStatus(t *testing.T, e *FlowEngine, flowID string) FlowStatus {
	t.Helper()
	def, err := e.GetFlow(flowID)
	require.NoError(t, err)
	return def.Status
}

// registerReal copies a built-in node type (metadata and factory) from the
// global registry into reg.
func registerReal(t *testing.T, reg *registry.NodeRegistry, typ string) {
	t.Helper()
	real, ok := registry.GetGlobalRegistry().Lookup(typ)
	require.True(t, ok, typ)
	require.NoError(t, reg.RegisterFactory(typ, real.Factory, real.Metadata))
}
