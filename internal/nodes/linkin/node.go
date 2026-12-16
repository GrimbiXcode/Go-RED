// Package linkin provides the Link In node implementation.
//
// Link In has no input port of its own in Node-RED - it's a virtual entry
// point that a Link Out node delivers to (registry.NodeRuntime.Deliver);
// Link In forwards every such message on its output.
package linkin

import (
	"context"

	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

// Node is the Link In node. It has no wired input: Link Out delivers to it
// through NodeRuntime.Deliver, and it forwards what it receives.
type Node struct{}

// Receive forwards msg on the output port.
func (n *Node) Receive(_ context.Context, msg registry.Msg, out registry.Output) error {
	out.Send(0, msg)
	return nil
}

// SetConfig implements registry.Node; Link In has no configuration.
func (n *Node) SetConfig(map[string]interface{}) error { return nil }

func init() {
	reg := registry.GetGlobalRegistry()
	err := reg.RegisterFactory("link in", func() registry.Node {
		return &Node{}
	}, registry.NodeMetadata{
		ID:          "link in",
		Type:        "link in",
		Name:        "Link In",
		Description: "Entry point for Link Out and Link Call nodes, also from other flows; has no input port of its own",
		Category:    "flow-control",
		Inputs:      []registry.Port{},
		Outputs: []registry.Port{
			{ID: "output", Name: "Output", Description: "Message forwarded from a Link Out node", Required: true},
		},
		ConfigSchema: registry.Schema{},
		Help:         "**Receives messages from `link out` and `link call` nodes** without a visible wire, also from other flows. Select this node in their list; a path called by `link call` ends in a `link out` node in *return* mode.",
		Icon:         "log-in",
		Tags:         []string{"flow-control", "link"},
	})
	if err != nil {
		panic(err)
	}
}
