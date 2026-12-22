// Package command provides the node that hands what somebody operated on a
// dashboard to its flow. The counterpart is the point node, which reports
// what the device did.
package command

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/GrimbiXcode/Go-RED/internal/nodes/base"
	"github.com/GrimbiXcode/Go-RED/internal/points"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

// Node sends the commands of the point Path.
type Node struct {
	Path string
}

// Start implements registry.Starter: the point can be operated for as long
// as the node runs.
func (n *Node) Start(ctx context.Context, out registry.Output) error {
	rt, _ := base.Runtime(ctx)
	defer rt.ListenPoint(n.Path, func(c registry.PointCommand) bool {
		if ctx.Err() != nil {
			return false
		}
		command := map[string]any{"id": float64(c.ID), "point": c.Path, "name": c.Name, "time": c.At.Format(time.RFC3339Nano)}
		if c.User != "" {
			command["user"] = c.User
		}
		out.Send(0, registry.Msg{"payload": c.Value, "topic": c.Path, "command": command})
		return true
	})()
	<-ctx.Done()
	return nil
}

// SetConfig implements registry.Node.
func (n *Node) SetConfig(config map[string]any) error {
	n.Path = strings.TrimSpace(base.Config(config).String("path", ""))
	if n.Path == "" {
		return fmt.Errorf("command: a data point is required")
	}
	if err := points.ValidPath(n.Path); err != nil {
		return fmt.Errorf("command: %w", err)
	}
	return nil
}

func init() {
	err := registry.GetGlobalRegistry().RegisterFactory("command", func() registry.Node { return &Node{} }, registry.NodeMetadata{
		ID:          "command",
		Type:        "command",
		Name:        "Command",
		Description: "Sends what somebody operated on a dashboard",
		Category:    "dashboard",
		Outputs:     []registry.Port{{ID: "output", Name: "Output", Description: "Message with the wanted value"}},
		ConfigSchema: registry.Schema{
			Properties: map[string]registry.Property{
				"path": {
					Type:        "string",
					Description: "Path of the data point to operate, e.g. livingroom/light",
					Label:       "Data point",
					Order:       1,
					Widget:      registry.WidgetText,
					Default:     "",
				},
			},
			Required: []string{"path"},
		},
		Help: `Starts the flow when somebody operates a **data point** on a dashboard.

- ` + "`msg.payload`" + `: the wanted value: true or false of a switch, the number of a slider, the choice of a selection, true for a button.
- ` + "`msg.topic`" + `: the path of the point.
- ` + "`msg.command`" + `: ` + "`id`, `point`, `name`, `time`" + ` and, with a login, ` + "`user`" + `.

The dashboard does not claim that anything happened. It shows the command as under way until a **point** node with the same path reports the new value. So wire this node to the device, and what the device reports back to a point node. If no report comes in time, the control falls back and says "not confirmed".

For a device that never reports, choose **No feedback** in this dialog. The control itself (switch, button, slider, selection) belongs to the point and is set here too.

A point node never triggers a command, so there are no loops. Commands are never kept for later: while this flow is stopped, the dashboard refuses them.`,
		Icon: "toggle-right",
		Tags: []string{"dashboard", "command", "switch", "button", "slider", "operate"},
	})
	if err != nil {
		panic(err)
	}
}
