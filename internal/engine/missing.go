package engine

import (
	"context"
	"log/slog"
	"strconv"
	"sync"

	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

// missingNode stands in for a node whose type is not registered (a
// Node-RED contrib node from an import, or one of a pack this build leaves out)
// or blocked by the administrator, so the rest of the flow can run.
// It drops every message: nothing is sent, and no Complete node fires,
// because the work was not done. The canvas shows it with a status, and
// the first dropped message is reported in the debug sidebar.
type missingNode struct {
	typ     string
	pack    string // the pack this build lacks, or ""
	blocked bool
	once    sync.Once
}

func (n *missingNode) SetConfig(map[string]any) error { return nil }

func (n *missingNode) Start(ctx context.Context, _ registry.Output) error {
	rt, _ := registry.RuntimeFromContext(ctx)
	text := "unknown type: " + n.typ
	switch {
	case n.blocked:
		text = "blocked on the server"
	case n.pack != "":
		text = "not in this build: " + n.typ
	}
	rt.Status(registry.Status{Fill: "red", Shape: "ring", Text: text})
	<-ctx.Done()
	return nil
}

func (n *missingNode) Receive(ctx context.Context, _ registry.Msg, _ registry.Output) error {
	registry.Defer(ctx) // never completed
	n.once.Do(func() {
		rt, _ := registry.RuntimeFromContext(ctx)
		reason := " is not available"
		switch {
		case n.blocked:
			reason = " is blocked on this server"
		case n.pack != "":
			reason = " is not in this build of Go-RED (pack " + n.pack + ")"
		}
		rt.Warn("node type " + strconv.Quote(n.typ) + reason + "; its messages are dropped")
	})
	return nil
}

// newNode creates and configures the node of spec, or a missingNode when
// its type is not registered or blocked.
func (e *FlowEngine) newNode(flowID string, spec *nodeSpec, env envFunc) (registry.Node, error) {
	if !e.registry.IsRegistered(spec.typ) {
		pack := e.registry.AbsentPack(spec.typ)
		slog.Warn("node type is not available, its messages are dropped", "flow", flowID, "node", spec.id, "type", spec.typ, "missingPack", pack)
		return &missingNode{typ: spec.typ, pack: pack}, nil
	}
	if meta, err := e.registry.GetMetadata(spec.typ); err == nil && meta.Blocked {
		slog.Warn("node type is blocked on this server, its messages are dropped", "flow", flowID, "node", spec.id, "type", spec.typ)
		return &missingNode{typ: spec.typ, blocked: true}, nil
	}
	config, err := e.nodeConfig(spec.typ, spec.config, env)
	if err != nil {
		return nil, err
	}
	return e.registry.InitializeNode(spec.typ, config)
}
