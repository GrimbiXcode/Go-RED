// Package status provides the Status node implementation.
//
// Status has no input port - like Node-RED, it never runs via a normal
// wire. Instead it subscribes to its flow's status events (see
// registry.NodeRuntime.OnStatus) and sends a message describing the change
// whenever a node in its scope reports one via registry.NodeRuntime.Status.
// The message has Node-RED's shape:
//
//	msg.status = {fill, shape, text, source: {id, type}}
package status

import (
	"context"

	"github.com/GrimbiXcode/Go-RED/internal/nodes/base"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

// Node holds the set of node IDs to watch. An empty Scope watches every
// node in the flow.
type Node struct {
	Scope []string
}

// SetConfig implements registry.Node.
func (n *Node) SetConfig(config map[string]any) error {
	n.Scope = base.Config(config).StringSlice("scope")
	return nil
}

func (n *Node) inScope(nodeID string) bool {
	if len(n.Scope) == 0 {
		return true
	}
	for _, id := range n.Scope {
		if id == nodeID {
			return true
		}
	}
	return false
}

// EagerlyReady marks Status for the engine's ready-wait (see
// registry.EagerlyReadyNode) - Deploy won't return until Start below has
// actually subscribed, so a message injected right after deploying can't
// race ahead of it and have its status report silently missed.
func (n *Node) EagerlyReady() {}

// Start subscribes to the flow's status events for the lifetime of ctx,
// sending a message for every status report that falls within this Status
// node's scope.
func (n *Node) Start(ctx context.Context, out registry.Output) error {
	rt, ok := registry.RuntimeFromContext(ctx)
	if !ok {
		registry.SignalReady(ctx)
		<-ctx.Done()
		return nil
	}

	rt.OnStatus(func(evt registry.NodeStatusEvent) {
		if evt.NodeID == rt.NodeID || !n.inScope(evt.NodeID) {
			return
		}

		out.Send(0, registry.Msg{
			"status": map[string]any{
				"fill":  evt.Status.Fill,
				"shape": evt.Status.Shape,
				"text":  evt.Status.Text,
				"source": map[string]any{
					"id":   evt.NodeID,
					"type": evt.NodeType,
				},
			},
		})
	})

	registry.SignalReady(ctx)
	<-ctx.Done()
	return nil
}

func init() {
	reg := registry.GetGlobalRegistry()
	err := reg.RegisterFactory("status", func() registry.Node {
		return &Node{}
	}, registry.NodeMetadata{
		ID:          "status",
		Type:        "status",
		Name:        "Status",
		Description: "Fires when another node in this flow reports a status change",
		Category:    "flow-control",
		Inputs:      []registry.Port{},
		Outputs: []registry.Port{
			{ID: "output", Name: "Output", Description: "Message describing the status change", Required: true},
		},
		ConfigSchema: registry.Schema{
			Properties: map[string]registry.Property{
				"scope": {
					Type:        "array",
					Description: "Node IDs to watch; empty watches every node in this flow",
					Default:     []interface{}{},
					Label:       "Scope",
					Order:       1,
					Widget:      "nodeSelect",
					Multiple:    true,
				},
			},
		},
		Help: "**Reports status changes** of other nodes as messages (`msg.status`). Leave the scope empty to watch every node.",
		Icon: "activity",
		Tags: []string{"flow-control", "status"},
	})
	if err != nil {
		panic(err)
	}
}
