// Package serialrequest provides the "serial request" node: it writes msg.payload to a
// serial port and sends the message that comes back.
package serialrequest

import (
	"context"
	"fmt"
	"time"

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
		return fmt.Errorf("serial request: a serial port is required")
	}
	return nil
}

// Start implements registry.Starter: it shows the state of the port.
func (n *Node) Start(ctx context.Context, _ registry.Output) error {
	port, rt, err := serialport.Find(ctx, n.port)
	if err != nil {
		return fmt.Errorf("serial request: %w", err)
	}
	port.Listen(ctx, rt, nil)
	return nil
}

// Receive implements registry.InputNode. Requests on one port run one after
// another.
func (n *Node) Receive(ctx context.Context, msg registry.Msg, out registry.Output) error {
	port, rt, err := serialport.Find(ctx, n.port)
	if err == nil {
		err = port.Control(msg)
	}
	if err != nil {
		return fmt.Errorf("serial request: %w", err)
	}
	payload, ok := msg["payload"]
	if !ok {
		return nil
	}
	rt.Status(registry.Status{Fill: "yellow", Shape: "dot", Text: "waiting"})
	timeout, _ := base.ToFloat(msg["timeout"])
	answer, ok, err := port.Request(ctx, payload, time.Duration(timeout*float64(time.Millisecond)))
	if err != nil {
		rt.Status(registry.Status{Fill: "red", Shape: "ring", Text: "failed"})
		return fmt.Errorf("serial request: %w", err)
	}
	msg["request_payload"], msg["request_msgid"] = payload, msg["_msgid"]
	msg["port"] = port.Path()
	delete(msg, "payload")
	if answer != nil {
		msg["payload"] = answer
	}
	if ok {
		msg["status"] = "OK"
		rt.Status(registry.Status{Fill: "green", Shape: "dot", Text: "ok"})
	} else {
		msg["status"] = "ERR_TIMEOUT"
		rt.Status(registry.Status{Fill: "red", Shape: "ring", Text: "timeout"})
	}
	out.Send(0, msg)
	return nil
}

func init() {
	err := registry.GetGlobalRegistry().RegisterFactory("serial request", func() registry.Node { return &Node{} }, registry.NodeMetadata{
		ID:          "serial request",
		Type:        "serial request",
		Name:        "Serial request",
		Description: "Writes to a serial port and waits for the answer",
		Category:    "network",
		Icon:        "arrow-left-right",
		Tags:        []string{"serial", "uart", "rs232"},
		Inputs:      []registry.Port{{ID: "input", Name: "Input", Description: "Message to write", Required: true}},
		Outputs:     []registry.Port{{ID: "output", Name: "Output", Description: "The message with the answer", Required: true}},
		ConfigSchema: registry.Schema{
			Properties: map[string]registry.Property{
				"serial": {Type: "string", Label: "Serial port", Order: 1, Widget: registry.WidgetNodeSelect, Default: "", NodeTypes: []string{"serial-port"}},
			},
			Required: []string{"serial"},
		},
		Help: "**Writes `msg.payload` to a serial port and waits for the answer**, which becomes `msg.payload`. `msg.status` is `OK`, or `ERR_TIMEOUT` when no complete answer came in time; `msg.payload` then holds what came, if anything. `msg.timeout` (ms) replaces the port's timeout. `msg.request_payload` is what was sent. Requests on one port wait for each other.",
	})
	if err != nil {
		panic(err)
	}
}
