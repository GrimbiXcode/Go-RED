// Package linkout provides the Link Out node implementation.
//
// Link Out has no output port of its own in Node-RED - it delivers its
// input directly to one or more Link In nodes (see
// registry.NodeRuntime.Deliver) instead of a drawn wire: a node of the
// same flow by ID, or a Link In of another flow as "flowID:nodeID". In
// return mode it instead sends the message back to the Link Call node
// that called the path it ends (linkcall.Return).
package linkout

import (
	"context"
	"fmt"

	"github.com/GrimbiXcode/Go-RED/internal/nodes/linkcall"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

// Modes.
const (
	ModeLink   = "link"
	ModeReturn = "return"
)

// Node holds the target Link In node IDs to deliver to.
type Node struct {
	Mode  string
	Links []string
}

// Receive delivers msg to every linked Link In node; Link Out has no
// output port of its own. Each target gets its own copy.
func (n *Node) Receive(ctx context.Context, msg registry.Msg, _ registry.Output) error {
	if n.Mode == ModeReturn {
		if !linkcall.Return(msg) {
			// Node-RED warns and drops the message, too.
			if rt, ok := registry.RuntimeFromContext(ctx); ok {
				rt.Warn("link out: the message has no pending link call to return to")
			}
		}
		return nil
	}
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
	n.Mode, _ = config["mode"].(string)
	switch n.Mode {
	case "":
		n.Mode = ModeLink
	case ModeLink, ModeReturn:
	default:
		return fmt.Errorf("link out: unknown mode %q", n.Mode)
	}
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
		Description: "Delivers its input to Link In nodes in this or other flows, or returns it to the calling Link Call node",
		Category:    "flow-control",
		Inputs: []registry.Port{
			{ID: "input", Name: "Input", Description: "Message to forward", Required: true},
		},
		Outputs: []registry.Port{},
		ConfigSchema: registry.Schema{
			Properties: map[string]registry.Property{
				"mode": {
					Type:        "string",
					Description: "link sends to the selected nodes, return back to the calling Link Call node",
					Default:     ModeLink,
					Enum:        []string{ModeLink, ModeReturn},
					Options:     []registry.Option{{Value: ModeLink, Label: "send to link in nodes"}, {Value: ModeReturn, Label: "return to the link call"}},
					Label:       "Mode",
					Order:       1,
					Widget:      registry.WidgetSelect,
				},
				"links": {
					Type:        "array",
					Description: "Target Link In nodes: IDs in this flow, \"flowID:nodeID\" in another flow",
					Default:     []interface{}{},
					Label:       "Link in nodes",
					Order:       2,
					Widget:      "nodeSelect",
					NodeTypes:   []string{"link in"},
					Multiple:    true,
					CrossFlow:   true,
					VisibleWhen: &registry.Condition{Property: "mode", Values: []string{ModeLink}},
				},
			},
		},
		Help: "**Sends messages to `link in` nodes** without a visible wire, also in other running flows. In *return* mode it ends a path called by a `link call` node and sends the message back to it.",
		Icon: "log-out",
		Tags: []string{"flow-control", "link"},
	})
	if err != nil {
		panic(err)
	}
}
