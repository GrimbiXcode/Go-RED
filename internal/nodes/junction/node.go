// Package junction provides the Junction node implementation.
//
// A junction has no runtime behavior of its own - in Node-RED it exists
// purely so the editor can route several wires through a single visual
// point. Go-RED's editor has no equivalent concept yet, but the node type
// still needs to exist so a flow containing one can deploy: it passes its
// input through unchanged.
package junction

import (
	"context"

	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

// Node is a pure passthrough - see the package doc.
type Node struct{}

// Receive sends msg on unchanged.
func (n *Node) Receive(ctx context.Context, msg registry.Msg, out registry.Output) error {
	out.Send(0, msg)
	return nil
}

// SetConfig implements registry.Node; there is nothing to configure.
func (n *Node) SetConfig(config map[string]any) error { return nil }

func init() {
	reg := registry.GetGlobalRegistry()
	err := reg.RegisterFactory("junction", func() registry.Node {
		return &Node{}
	}, registry.NodeMetadata{
		ID:          "junction",
		Type:        "junction",
		Name:        "Junction",
		Description: "Passes messages through unchanged; a routing point for wires",
		Category:    "flow-control",
		Inputs: []registry.Port{
			{ID: "input", Name: "Input", Description: "Message in", Required: true},
		},
		Outputs: []registry.Port{
			{ID: "output", Name: "Output", Description: "Message out, unchanged", Required: true},
		},
		ConfigSchema: registry.Schema{},
		Help:         "**A wiring point.** Passes every message through unchanged; use it to tidy up wires.",
		Icon:         "circle-dot",
		Tags:         []string{"flow-control", "junction"},
	})
	if err != nil {
		panic(err)
	}
}
