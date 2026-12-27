package dto

import (
	"time"

	"github.com/GrimbiXcode/Go-RED/internal/engine"
)

// FlowStatusFromEngine translates the engine's internal FlowStatus enum to
// the canonical wire enum. This is the only place that translation happens;
// previously it was duplicated (and had to be kept in sync by hand) between
// main.go's convertFlowStatusAPI and websocket/integration.go's convertFlowStatus.
func FlowStatusFromEngine(s engine.FlowStatus) FlowStatus {
	switch s {
	case engine.FlowStatusInactive:
		return FlowStatusDraft
	case engine.FlowStatusActive:
		return FlowStatusRunning
	case engine.FlowStatusError:
		return FlowStatusError
	default:
		return FlowStatus(s)
	}
}

// NodeToWire converts an engine Node to its canonical wire representation.
func NodeToWire(n *engine.Node) Node {
	return Node{
		ID:          n.ID,
		Type:        n.Type,
		Name:        n.Name,
		Description: n.Description,
		Position:    Position{X: n.X, Y: n.Y},
		Config:      n.Config,
		Disabled:    n.Disabled,
		Processing:  string(n.Processing),
	}
}

// NodeFromWire converts a wire Node back to an engine Node, given its map key ID.
func NodeFromWire(id string, n Node) *engine.Node {
	return &engine.Node{
		ID:          id,
		Type:        n.Type,
		Name:        n.Name,
		Description: n.Description,
		Config:      n.Config,
		X:           n.Position.X,
		Y:           n.Position.Y,
		Disabled:    n.Disabled,
		Processing:  engine.Processing(n.Processing),
	}
}

// ConnectionToWire converts an engine NodeConnection to its canonical wire representation.
func ConnectionToWire(c engine.NodeConnection) Connection {
	return Connection{
		ID:         c.ID,
		SourceNode: c.SourceNode,
		SourcePort: c.SourcePort,
		TargetNode: c.TargetNode,
		TargetPort: c.TargetPort,
	}
}

// ConnectionFromWire converts a wire Connection back to an engine NodeConnection.
func ConnectionFromWire(c Connection) engine.NodeConnection {
	return engine.NodeConnection{
		ID:         c.ID,
		SourceNode: c.SourceNode,
		SourcePort: c.SourcePort,
		TargetNode: c.TargetNode,
		TargetPort: c.TargetPort,
	}
}

// ToWire converts an engine Flow to its canonical wire representation.
// This is the only flow-to-wire conversion in the codebase; it replaces
// main.go's convertFlowToFrontendAPI and websocket/integration.go's
// convertFlowToFrontend, which were hand-duplicated copies of each other.
func ToWire(f *engine.Flow) Flow {
	nodes := make(map[string]Node, len(f.Nodes))
	for id, n := range f.Nodes {
		nodes[id] = NodeToWire(n)
	}

	connections := make([]Connection, len(f.Connections))
	for i, c := range f.Connections {
		connections[i] = ConnectionToWire(c)
	}

	return Flow{
		ID:          f.ID,
		Name:        f.Name,
		Description: f.Description,
		Order:       f.Order,
		Nodes:       nodes,
		Connections: connections,
		Groups:      GroupsToWire(f.Groups),
		Status:      FlowStatusFromEngine(f.Status),
		Config: FlowConfig{
			MaxConcurrency: f.Config.MaxConcurrency,
			Environment:    f.Config.Environment,
			Overflow:       string(f.Config.Overflow),
			KeepFailed:     string(f.Config.KeepFailed),
			RunOnReserve:   f.Config.RunOnReserve,
		},
		CreatedAt:  formatOptionalTime(f.CreatedAt),
		UpdatedAt:  formatOptionalTime(f.UpdatedAt),
		DeployedAt: formatOptionalTime(f.DeployedAt),
		Revision:   f.Revision(),
	}
}

// formatOptionalTime formats t with its fractions of a second: clients compare
// updatedAt with deployedAt, and an edit often follows a deploy within the
// same second. The zero time is empty.
func formatOptionalTime(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.Format(time.RFC3339Nano)
}

// ToWireSummary converts an engine Flow to its canonical wire summary
// representation, used by flow-listing endpoints. Replaces the anonymous
// flowResponse struct (main.go), the anonymous flowSummary struct
// (websocket/integration.go), and the formerly-dead engine.FlowSummary type.
func ToWireSummary(f *engine.Flow) FlowSummary {
	return FlowSummary{
		ID:          f.ID,
		Name:        f.Name,
		Description: f.Description,
		Order:       f.Order,
		Status:      FlowStatusFromEngine(f.Status),
		NodeCount:   len(f.Nodes),
		CreatedAt:   formatOptionalTime(f.CreatedAt),
		UpdatedAt:   formatOptionalTime(f.UpdatedAt),
		DeployedAt:  formatOptionalTime(f.DeployedAt),
	}
}

// ApplyTo applies the request's fields onto an existing engine Flow.
// Only fields present in the request are applied. Nodes and connections are
// documents: when present they replace the flow's node map / connection
// list completely (a node missing from the request is deleted), which is
// what a PUT of the editor's working copy means. Config fields are merged
// into the existing FlowConfig.
func (req *FlowUpdateRequest) ApplyTo(f *engine.Flow) {
	if req.Order != nil {
		f.Order = *req.Order
	}
	if req.Name == nil && req.Description == nil && req.Nodes == nil && req.Connections == nil && req.Groups == nil && req.Config == nil {
		// Moving a tab is not an edit of the flow.
		return
	}
	if req.Name != nil && *req.Name != "" {
		f.Name = *req.Name
	}
	if req.Description != nil {
		f.Description = *req.Description
	}
	if req.Nodes != nil {
		nodes := make(map[string]*engine.Node, len(req.Nodes))
		for id, n := range req.Nodes {
			nodes[id] = NodeFromWire(id, n)
		}
		f.Nodes = nodes
	}
	if req.Connections != nil {
		conns := make([]engine.NodeConnection, len(req.Connections))
		for i, c := range req.Connections {
			conns[i] = ConnectionFromWire(c)
		}
		f.Connections = conns
	}
	if req.Groups != nil {
		f.Groups = GroupsFromWire(req.Groups)
	}
	if req.Config != nil {
		f.Config.MaxConcurrency = req.Config.MaxConcurrency
		f.Config.Overflow = engine.Overflow(req.Config.Overflow)
		f.Config.KeepFailed = engine.KeepFailed(req.Config.KeepFailed)
		f.Config.RunOnReserve = req.Config.RunOnReserve
		if f.Config.Environment == nil && len(req.Config.Environment) > 0 {
			f.Config.Environment = make(map[string]string, len(req.Config.Environment))
		}
		for k, v := range req.Config.Environment {
			f.Config.Environment[k] = v
		}
	}
	f.UpdatedAt = time.Now().UTC()
}

// PopulateFromWire replaces f's nodes, connections, config, and description
// with the given wire Flow. Unlike ApplyTo, this always fully replaces
// (rather than merges) — it's used for import, where f is a freshly created
// flow with nothing to merge against.
func PopulateFromWire(f *engine.Flow, wire Flow) {
	f.Description = wire.Description

	f.Nodes = make(map[string]*engine.Node, len(wire.Nodes))
	for id, n := range wire.Nodes {
		f.Nodes[id] = NodeFromWire(id, n)
	}

	f.Connections = make([]engine.NodeConnection, len(wire.Connections))
	for i, c := range wire.Connections {
		f.Connections[i] = ConnectionFromWire(c)
	}
	f.Groups = GroupsFromWire(wire.Groups)

	f.Config.MaxConcurrency = wire.Config.MaxConcurrency
	f.Config.Overflow = engine.Overflow(wire.Config.Overflow)
	f.Config.KeepFailed = engine.KeepFailed(wire.Config.KeepFailed)
	f.Config.RunOnReserve = wire.Config.RunOnReserve
	if wire.Config.Environment != nil {
		f.Config.Environment = wire.Config.Environment
	}
}
