// Package instance provides the node that writes into a message which server
// it comes from.
package instance

import (
	"context"
	"fmt"
	"os"

	"github.com/GrimbiXcode/Go-RED/internal/instance"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/base"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
	"github.com/GrimbiXcode/Go-RED/internal/typedvalue"
)

var defaultTarget = typedvalue.PropertyRef{Type: typedvalue.TypeMsg, Path: "instance"}

// Node writes the identity of the server.
type Node struct {
	Target typedvalue.PropertyRef
}

// Receive sets the property to {id, name, labels, host} and passes the
// message on.
func (n *Node) Receive(ctx context.Context, msg registry.Msg, out registry.Output) error {
	_, resolver := base.Resolvers(ctx, msg)
	if err := n.Target.Set(resolver, identity()); err != nil {
		return fmt.Errorf("instance: %w", err)
	}
	out.Send(0, msg)
	return nil
}

func identity() map[string]any {
	here := instance.Current()
	labels := make(map[string]any, len(here.Labels))
	for k, v := range here.Labels {
		labels[k] = v
	}
	host, _ := os.Hostname()
	return map[string]any{"id": here.ID, "name": here.Name, "labels": labels, "host": host}
}

// SetConfig implements registry.Node.
func (n *Node) SetConfig(config map[string]any) error {
	n.Target = base.ParsePropertyRef(config["property"], defaultTarget)
	if n.Target.Path == "" {
		return fmt.Errorf("instance: the property needs a name")
	}
	return nil
}

func init() {
	err := registry.GetGlobalRegistry().RegisterFactory("instance", func() registry.Node {
		return &Node{Target: defaultTarget}
	}, registry.NodeMetadata{
		ID:          "instance",
		Type:        "instance",
		Name:        "Instance",
		Description: "Writes into the message which Go-RED server it comes from",
		Category:    "function",
		Inputs: []registry.Port{
			{ID: "input", Name: "Input", Description: "Any message", Required: true},
		},
		Outputs: []registry.Port{
			{ID: "output", Name: "Output", Description: "The message with the name and labels of the server", Required: true},
		},
		ConfigSchema: registry.Schema{
			Properties: map[string]registry.Property{
				"property": {
					Type:        "object",
					Default:     map[string]any{"type": "msg", "path": "instance"},
					Label:       "Write to",
					Description: "Gets id, name, labels and host",
					Order:       1,
					Widget:      "typedInput",
					TypedInput:  &registry.TypedInputOptions{Types: registry.PropertyRefTypes, Default: "msg"},
				},
			},
		},
		Help: "**Says where a message comes from**, for systems that hear from several Go-RED servers.\n\n" +
			"Writes to `msg.instance`:\n\n" +
			"- `id`: stays the same as long as the server keeps its data directory\n" +
			"- `name` and `labels`: what the operator set, e.g. `{line: \"1\"}`\n" +
			"- `host`: the name of the computer\n\n" +
			"Name and labels are settings of the server (`instance` in its configuration).\n\n" +
			"The same values are environment variables: `GR_INSTANCE_ID`, `GR_INSTANCE_NAME` and `GR_LABEL_LINE` for the label `line`. Use them where a field offers *env*, or with `env.get(\"GR_LABEL_LINE\")` in a Function node.",
		Icon: "server",
		Tags: []string{"function", "instance", "server", "label"},
	})
	if err != nil {
		panic(err)
	}
}
