// Package serialout provides the "serial out" node: it writes msg.payload to a serial port.
package serialout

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
		return fmt.Errorf("serial out: a serial port is required")
	}
	return nil
}

// Start implements registry.Starter: it shows the state of the port.
func (n *Node) Start(ctx context.Context, _ registry.Output) error {
	port, rt, err := serialport.Find(ctx, n.port)
	if err != nil {
		return fmt.Errorf("serial out: %w", err)
	}
	port.Listen(ctx, rt, nil)
	return nil
}

// Receive implements registry.InputNode.
func (n *Node) Receive(ctx context.Context, msg registry.Msg, _ registry.Output) error {
	port, _, err := serialport.Find(ctx, n.port)
	if err == nil {
		err = port.Control(msg)
	}
	if payload, ok := msg["payload"]; ok && err == nil {
		err = port.Write(ctx, payload)
	}
	if err != nil {
		return fmt.Errorf("serial out: %w", err)
	}
	return nil
}

func init() {
	err := registry.GetGlobalRegistry().RegisterFactory("serial out", func() registry.Node { return &Node{} }, registry.NodeMetadata{
		ID:          "serial out",
		Type:        "serial out",
		Name:        "Serial out",
		Description: "Writes msg.payload to a serial port",
		Category:    "network",
		Icon:        "cable",
		Tags:        []string{"serial", "uart", "rs232"},
		Inputs:      []registry.Port{{ID: "input", Name: "Input", Description: "Message to write", Required: true}},
		ConfigSchema: registry.Schema{
			Properties: map[string]registry.Property{
				"serial": {Type: "string", Label: "Serial port", Order: 1, Widget: registry.WidgetNodeSelect, Default: "", NodeTypes: []string{"serial-port"}},
			},
			Required: []string{"serial"},
		},
		Help: "**Writes `msg.payload` to a serial port**: buffers and text as they are, objects as JSON, followed by the characters the port's settings add. `msg.baudrate` changes the speed of the open port.",
	})
	if err != nil {
		panic(err)
	}
}
