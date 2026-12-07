// Package linkout provides the Link Out node implementation.
//
// Link Out has no output port of its own in Node-RED - it delivers its
// input directly to one or more Link In nodes (see
// registry.NodeRuntime.Deliver) instead of a drawn wire. Cross-flow
// linking (Node-RED's usual cross-tab use case) is not supported yet: a
// target must be a Link In node ID in the same flow. See
// docs/NODE_PALETTE_PLAN.md, Phase 1.
package linkout

import (
	"context"

	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

// Node holds the target Link In node IDs to deliver to.
type Node struct {
	Links []string
}

// Receive delivers msg to every linked Link In node; Link Out has no
// output port of its own. Each target gets its own copy.
func (n *Node) Receive(ctx context.Context, msg registry.Msg, _ registry.Output) error {
	rt, ok := registry.RuntimeFromContext(ctx)
	if !ok {
		return nil
	}
	for i, target := range n.Links {
		m := msg
		if i < len(n.Links)-1 {
			m = registry.CloneMsg(msg)
		}
		rt.Deliver(target, m)
	}
	return nil
}

// SetConfig implements registry.Node.
func (n *Node) SetConfig(config map[string]interface{}) error {
	n.Links = nil
	if raw, ok := config["links"].([]interface{}); ok {
		for _, v := range raw {
			if s, ok := v.(string); ok {
				n.Links = append(n.Links, s)
			}
		}
	}
	return nil
}

func init() {
	reg := registry.GetGlobalRegistry()
	err := reg.RegisterFactory("link out", func() registry.Node {
		return &Node{}
	}, registry.NodeMetadata{
		ID:          "link out",
		Type:        "link out",
		Name:        "Link Out",
		Description: "Delivers its input to one or more Link In nodes in the same flow; has no output port of its own",
		Category:    "flow-control",
		Inputs: []registry.Port{
			{ID: "input", Name: "Input", Description: "Message to forward", Required: true},
		},
		Outputs: []registry.Port{},
		ConfigSchema: registry.Schema{
			Properties: map[string]registry.Property{
				"links": {
					Type:        "array",
					Description: "Target Link In node IDs in the same flow",
					Default:     []interface{}{},
					Label:       "Link in nodes",
					Order:       1,
					Widget:      "nodeSelect",
					NodeTypes:   []string{"link in"},
					Multiple:    true,
				},
			},
		},
		Help: "**Sends messages to `link in` nodes** without a visible wire, also across flows.",
		Icon: "log-out",
		Tags: []string{"flow-control", "link"},
	})
	if err != nil {
		panic(err)
	}
}
