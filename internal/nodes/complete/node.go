// Package complete provides the Complete node implementation.
//
// Complete has no input port - like Node-RED, it never runs via a normal
// wire. Instead it subscribes to its flow's completion events (see
// registry.NodeRuntime.OnComplete, published by the engine after every
// Receive that returned without an error) and sends a copy of the message
// the finished node handled whenever a node in its scope finishes
// successfully.
//
// Feedback-loop warning: unlike Catch/Status (which react to error/status
// events that a normal successful message never produces), Complete reacts
// to the exact same "node finished successfully" event every node
// generates. If Complete's own output is wired - directly or transitively -
// into a node inside its own Scope, each message it emits will eventually
// trigger Complete again, forever. An empty Scope ("watch every node in
// this flow") is especially risky for this reason: scope Complete to the
// specific node(s) you want to observe, not to nodes downstream of Complete
// itself.
package complete

import (
	"context"

	"github.com/GrimbiXcode/Go-RED/internal/nodes/base"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

// Node holds the set of node IDs to watch. An empty Scope watches every
// node in the flow - see the feedback-loop warning in the package doc
// before using that.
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

// EagerlyReady marks Complete for the engine's ready-wait (see
// registry.EagerlyReadyNode) - Deploy won't return until Start below has
// actually subscribed, so a message injected right after deploying can't
// race ahead of it and have its completion silently missed.
func (n *Node) EagerlyReady() {}

// Start subscribes to the flow's complete events for the lifetime of ctx,
// sending a copy of the completed message for every completion that falls
// within this Complete node's scope.
func (n *Node) Start(ctx context.Context, out registry.Output) error {
	rt, ok := registry.RuntimeFromContext(ctx)
	if !ok {
		registry.SignalReady(ctx)
		<-ctx.Done()
		return nil
	}

	rt.OnComplete(func(evt registry.NodeCompleteEvent) {
		if evt.NodeID == rt.NodeID || !n.inScope(evt.NodeID) {
			return
		}
		msg := registry.CloneMsg(evt.Msg)
		if msg == nil {
			msg = registry.Msg{}
		}
		out.Send(0, msg)
	})

	registry.SignalReady(ctx)
	<-ctx.Done()
	return nil
}

func init() {
	reg := registry.GetGlobalRegistry()
	err := reg.RegisterFactory("complete", func() registry.Node {
		return &Node{}
	}, registry.NodeMetadata{
		ID:          "complete",
		Type:        "complete",
		Name:        "Complete",
		Description: "Fires with the resulting message when another node in this flow finishes successfully",
		Category:    "flow-control",
		Inputs:      []registry.Port{},
		Outputs: []registry.Port{
			{ID: "output", Name: "Output", Description: "The completed node's output message", Required: true},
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
		Help: "**Fires when a node finishes** handling a message, including nodes that send nothing on. Leave the scope empty to watch every node.",
		Icon: "circle-check",
		Tags: []string{"flow-control", "complete"},
	})
	if err != nil {
		panic(err)
	}
}
