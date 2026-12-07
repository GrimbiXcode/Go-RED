// Package comment provides the Comment node implementation.
//
// A comment is an editor annotation with no runtime effect: it has no
// input or output ports, so it implements only registry.Node (it holds its
// configuration and nothing else). It still needs to be a registered node
// type so a flow containing one can deploy.
package comment

import (
	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

// Node holds the annotation text. It has no meaningful runtime behavior.
type Node struct {
	Text string
}

// SetConfig implements registry.Node.
func (n *Node) SetConfig(config map[string]any) error {
	if text, ok := config["text"].(string); ok {
		n.Text = text
	}
	return nil
}

func init() {
	reg := registry.GetGlobalRegistry()
	err := reg.RegisterFactory("comment", func() registry.Node {
		return &Node{}
	}, registry.NodeMetadata{
		ID:          "comment",
		Type:        "comment",
		Name:        "Comment",
		Description: "An annotation with no runtime effect; has no input or output ports",
		Category:    "flow-control",
		Inputs:      []registry.Port{},
		Outputs:     []registry.Port{},
		ConfigSchema: registry.Schema{
			Properties: map[string]registry.Property{
				"text": {
					Type:        "string",
					Description: "Comment text",
					Default:     "",
					Label:       "Comment",
					Order:       1,
					Widget:      "textarea",
				},
			},
		},
		Help:  "**A note on the canvas.** Comments have no ports and do nothing at runtime.",
		Icon:  "message-square",
		Color: "#FEF3C7",
		Tags:  []string{"flow-control", "comment", "annotation"},
	})
	if err != nil {
		panic(err)
	}
}
