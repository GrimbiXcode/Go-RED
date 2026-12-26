// Package catch provides the Catch node implementation.
//
// Catch has no input port - like Node-RED, it never runs via a normal wire.
// Instead it subscribes to its flow's error events (see
// registry.NodeRuntime.OnError) and emits a copy of the failing message,
// augmented with an "error" field, on its single output whenever a node in
// its scope fails.
package catch

import (
	"context"

	"github.com/GrimbiXcode/Go-RED/internal/nodes/base"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

// Node holds the set of node IDs to catch errors from. An empty Scope
// catches every node in the flow.
type Node struct {
	Scope []string
	// Uncaught leaves out the errors that another Catch node takes.
	Uncaught bool
}

// SetConfig implements registry.Node.
func (n *Node) SetConfig(config map[string]interface{}) error {
	n.Scope = base.Config(config).StringSlice("scope")
	n.Uncaught = base.Config(config).Bool("uncaught", false)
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

// EagerlyReady marks Catch for the engine's ready-wait (see
// registry.EagerlyReadyNode) - Deploy won't return until Start below has
// actually subscribed, so a message injected right after deploying can't
// race ahead of it and have its error silently missed.
func (n *Node) EagerlyReady() {}

// Start subscribes to the flow's error events for the lifetime of ctx,
// sending an error-augmented copy of the failing message for every error
// that falls within this Catch node's scope.
func (n *Node) Start(ctx context.Context, out registry.Output) error {
	rt, ok := registry.RuntimeFromContext(ctx)
	if !ok {
		registry.SignalReady(ctx)
		<-ctx.Done()
		return nil
	}

	subscribe := rt.OnError
	if n.Uncaught {
		subscribe = rt.OnUncaught
	}
	subscribe(func(evt registry.NodeErrorEvent) {
		if evt.NodeID == rt.NodeID || !n.inScope(evt.NodeID) {
			return
		}

		evt.Handle(registry.Caught)
		payload := registry.CloneMsg(evt.Msg)
		if payload == nil {
			payload = registry.Msg{}
		}
		payload["error"] = map[string]interface{}{
			"message": evt.Err.Error(),
			"source": map[string]interface{}{
				"id":   evt.NodeID,
				"type": evt.NodeType,
			},
		}
		out.Send(0, payload)
	})

	registry.SignalReady(ctx)
	<-ctx.Done()
	return nil
}

func init() {
	reg := registry.GetGlobalRegistry()
	err := reg.RegisterFactory("catch", func() registry.Node {
		return &Node{}
	}, registry.NodeMetadata{
		ID:          "catch",
		Type:        "catch",
		Name:        "Catch",
		Description: "Catches errors of other nodes in this flow",
		Category:    "flow-control",
		Inputs:      []registry.Port{},
		Outputs: []registry.Port{
			{ID: "output", Name: "Output", Description: "Message with an added error field", Required: true},
		},
		ConfigSchema: registry.Schema{
			Properties: map[string]registry.Property{
				"scope": {
					Type:     "array",
					Default:  []interface{}{},
					Label:    "Only these nodes (none = all)",
					Order:    1,
					Widget:   "nodeSelect",
					Multiple: true,
				},
				"uncaught": {
					Type:        "boolean",
					Default:     false,
					Label:       "Only errors no other catch node takes",
					Order:       2,
					Widget:      registry.WidgetBoolean,
					Description: "For one place that gets everything left over",
				},
			},
		},
		Help: "**Catches errors** thrown by other nodes of this flow and emits a message with `msg.error`. Leave the scope empty to catch errors from every node.\n\n*Only errors no other catch node takes* makes it the place for everything left over: an error that another `catch` node of the same flow or subflow passed on does not come here. An error that no `catch` node of a subflow takes goes to the flow the subflow is used in, as an error of the subflow node.",
		Icon: "life-buoy",
		Tags: []string{"flow-control", "catch", "error"},
	})
	if err != nil {
		panic(err)
	}
}
