// Package point provides the node that writes a message property to a data
// point (internal/points), which dashboards show.
package point

import (
	"context"
	"fmt"
	"strings"

	"github.com/GrimbiXcode/Go-RED/internal/nodes/base"
	"github.com/GrimbiXcode/Go-RED/internal/points"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
	"github.com/GrimbiXcode/Go-RED/internal/typedvalue"
)

// Node writes Property to the point Path.
type Node struct {
	Path     string
	Property typedvalue.PropertyRef
}

var defaultProperty = typedvalue.PropertyRef{Type: typedvalue.TypeMsg, Path: "payload"}

// Receive implements registry.InputNode. A message without the property is
// an error: a dashboard would otherwise silently keep the old value.
func (n *Node) Receive(ctx context.Context, msg registry.Msg, _ registry.Output) error {
	_, props := base.Resolvers(ctx, msg)
	value, ok := n.Property.Get(props)
	if !ok {
		return fmt.Errorf("point %s: the message has no %s", n.Path, n.Property.Path)
	}
	rt, _ := base.Runtime(ctx)
	if err := rt.WritePoint(n.Path, value); err != nil {
		return fmt.Errorf("point %s: %w", n.Path, err)
	}
	return nil
}

// Start implements registry.Starter: the point has a source for as long as
// the node runs.
func (n *Node) Start(ctx context.Context, _ registry.Output) error {
	rt, _ := base.Runtime(ctx)
	defer rt.AttachPoint(n.Path)()
	<-ctx.Done()
	return nil
}

// SetConfig implements registry.Node.
func (n *Node) SetConfig(config map[string]any) error {
	n.Path = strings.TrimSpace(base.Config(config).String("path", ""))
	n.Property = base.ParsePropertyRef(config["property"], defaultProperty)
	if n.Path == "" {
		return fmt.Errorf("point: a data point is required")
	}
	if err := points.ValidPath(n.Path); err != nil {
		return fmt.Errorf("point: %w", err)
	}
	return nil
}

func init() {
	err := registry.GetGlobalRegistry().RegisterFactory("point", func() registry.Node { return &Node{Property: defaultProperty} }, registry.NodeMetadata{
		ID:          "point",
		Type:        "point",
		Name:        "Point",
		Description: "Writes a value to a data point, which dashboards show",
		Category:    "dashboard",
		Inputs:      []registry.Port{{ID: "input", Name: "Input", Description: "Message with the value", Required: true}},
		ConfigSchema: registry.Schema{
			Properties: map[string]registry.Property{
				"path": {
					Type:        "string",
					Description: "Path of the data point, e.g. livingroom/temperature. Points are shared by all flows",
					Label:       "Data point",
					Order:       1,
					Widget:      registry.WidgetText,
					Default:     "",
				},
				"property": {
					Type:        "object",
					Description: "Property that holds the value",
					Label:       "Value",
					Order:       2,
					Widget:      registry.WidgetTypedInput,
					Default:     map[string]any{"type": "msg", "path": "payload"},
					TypedInput:  &registry.TypedInputOptions{Types: registry.PropertyRefTypes, Default: "msg"},
				},
			},
			Required: []string{"path"},
		},
		Help: `Writes a value of the message to a **data point**. Dashboards show data points; the flow does not need to know which.

- **Data point**: its path, such as ` + "`livingroom/temperature`" + `. A path that is not in use yet creates the point. Points are shared by all flows, so two nodes with the same path write the same point.
- **Value**: what to write, normally ` + "`msg.payload`" + `. Numbers may come as text (` + "`\"21.5\"`" + `). An array of objects is shown as a **table**, the bytes of a picture (PNG, JPEG, GIF, WebP or BMP) or a data URL as an **image**; for a data URL choose the kind image.

Name, unit, limits and how often a value is expected belong to the point and are set in this dialog; they apply at once, without a deploy.

A value that does not fit the kind of the point is an error, which a Catch node receives. Anyone who can open the dashboard sees the value: do not write secrets.

The quickest way to a tile: right-click a node or wire and choose **Show on dashboard**.`,
		Icon: "gauge",
		Tags: []string{"dashboard", "point", "value", "show"},
	})
	if err != nil {
		panic(err)
	}
}
