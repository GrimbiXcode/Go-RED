package engine

import (
	"context"
	"log/slog"
	"strconv"
	"sync"

	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

// missingNode stands in for a node whose type is not registered (a
// Node-RED contrib node from an import), so the rest of the flow can run.
// It drops every message: nothing is sent, and no Complete node fires,
// because the work was not done. The canvas shows it with a status, and
// the first dropped message is reported in the debug sidebar.
type missingNode struct {
	typ  string
	once sync.Once
}

func (n *missingNode) SetConfig(map[string]any) error { return nil }

func (n *missingNode) Start(ctx context.Context, _ registry.Output) error {
	rt, _ := registry.RuntimeFromContext(ctx)
	rt.Status(registry.Status{Fill: "red", Shape: "ring", Text: "unknown type: " + n.typ})
	<-ctx.Done()
	return nil
}

func (n *missingNode) Receive(ctx context.Context, _ registry.Msg, _ registry.Output) error {
	registry.Defer(ctx) // never completed
	n.once.Do(func() {
		rt, _ := registry.RuntimeFromContext(ctx)
		rt.Warn("node type " + strconv.Quote(n.typ) + " is not available; its messages are dropped")
	})
	return nil
}

// newNode creates and configures the node of spec, or a missingNode when
// its type is not registered.
func (e *FlowEngine) newNode(flowID string, spec *nodeSpec) (registry.Node, error) {
	if !e.registry.IsRegistered(spec.typ) {
		slog.Warn("node type is not available, its messages are dropped", "flow", flowID, "node", spec.id, "type", spec.typ)
		return &missingNode{typ: spec.typ}, nil
	}
	return e.registry.InitializeNode(spec.typ, spec.config)
}
