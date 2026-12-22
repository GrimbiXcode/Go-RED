// Package serialin provides the "serial in" node: it sends one message for everything a serial
// port receives, cut as the serial-port config node says.
package serialin

import (
	"context"
	"fmt"

	"github.com/GrimbiXcode/Go-RED/internal/nodes/base"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/serialport"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

// Node holds the ID of the serial-port config node.
type Node struct {
	port string
}

// SetConfig implements registry.Node.
func (n *Node) SetConfig(config map[string]any) error {
	n.port = base.Config(config).String("serial", "")
	if n.port == "" {
		return fmt.Errorf("serial in: a serial port is required")
	}
	return nil
}

// Start implements registry.Starter.
func (n *Node) Start(ctx context.Context, out registry.Output) error {
	port, rt, err := serialport.Find(ctx, n.port)
	if err != nil {
		return fmt.Errorf("serial in: %w", err)
	}
	// The reader of the port also serves the requests on it.
	inbox := base.NewInbox(rt)
	go inbox.Run(ctx, out)
	port.Listen(ctx, rt, func(payload any) {
		inbox.Put(registry.Msg{"payload": payload, "port": port.Path()}, nil)
	})
	return nil
}

func init() {
	err := registry.GetGlobalRegistry().RegisterFactory("serial in", func() registry.Node { return &Node{} }, registry.NodeMetadata{
		ID:          "serial in",
		Type:        "serial in",
		Name:        "Serial in",
		Description: "Reads messages from a serial port",
		Category:    "network",
		Icon:        "cable",
		Tags:        []string{"serial", "uart", "rs232"},
		Outputs:     []registry.Port{{ID: "output", Name: "Output", Description: "What the port received", Required: true}},
		ConfigSchema: registry.Schema{
			Properties: map[string]registry.Property{
				"serial": {Type: "string", Label: "Serial port", Order: 1, Widget: registry.WidgetNodeSelect, Default: "", NodeTypes: []string{"serial-port"}},
			},
			Required: []string{"serial"},
		},
		Help: "**Reads from a serial port.** The port's settings say where one message ends and whether `msg.payload` is text or a buffer. `msg.port` is the name of the port.",
	})
	if err != nil {
		panic(err)
	}
}
