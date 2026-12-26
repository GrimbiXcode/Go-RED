// Package opcuamethod provides the "opcua method" node: it calls a method of
// an OPC UA server.
package opcuamethod

import (
	"context"
	"errors"
	"fmt"
	"log/slog"

	"github.com/GrimbiXcode/Go-RED/internal/nodes/base"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/opcuaendpoint"
	"github.com/GrimbiXcode/Go-RED/internal/opcua"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

// Node holds the configuration.
type Node struct {
	endpoint       string
	method, object opcua.Address
	reporter       opcuaendpoint.Reporter
}

// SetConfig implements registry.Node.
func (n *Node) SetConfig(config map[string]any) error {
	c := base.Config(config)
	n.endpoint = c.String("endpoint", "")
	if n.endpoint == "" {
		return fmt.Errorf("opcua method: an OPC UA endpoint is required")
	}
	var err error
	if n.method, err = opcua.ParseAddress(c.String("nodeId", "")); err != nil {
		return fmt.Errorf("opcua method: %w", err)
	}
	if id := c.String("objectId", ""); id != "" {
		if n.object, err = opcua.ParseAddress(id); err != nil {
			return fmt.Errorf("opcua method: object: %w", err)
		}
	}
	return nil
}

// Start implements registry.Starter: what cannot work shows at once.
func (n *Node) Start(ctx context.Context, _ registry.Output) error {
	endpoint, rt, err := opcuaendpoint.Find(ctx, n.endpoint)
	if err != nil {
		return fmt.Errorf("opcua method: %w", err)
	}
	if endpoint.MayCall() != nil {
		rt.Status(registry.Status{Fill: "red", Shape: "ring", Text: "calling is not allowed"})
	} else {
		base.WarnTarget(ctx, endpoint.Target())
	}
	return nil
}

// Receive implements registry.InputNode.
func (n *Node) Receive(ctx context.Context, msg registry.Msg, out registry.Output) error {
	endpoint, rt, err := opcuaendpoint.Find(ctx, n.endpoint)
	if err == nil {
		err = endpoint.MayCall()
	}
	if err != nil {
		return fmt.Errorf("opcua method: %w", err)
	}
	results, err := endpoint.Client().Call(ctx, n.object, n.method, msg["payload"])
	n.reporter.Report(rt, "called", err)
	if err != nil {
		slog.Warn("opcua method failed", "flow", rt.FlowID, "node", rt.NodeID, "endpoint", n.endpoint, "method", n.method.String(), "arguments", msg["payload"], "err", err)
		if errors.Is(err, opcua.ErrUncertain) {
			err = registry.Permanent(err) // a second call could do it twice
		}
		return fmt.Errorf("opcua method: %w", err)
	}
	slog.Info("opcua method", "flow", rt.FlowID, "node", rt.NodeID, "endpoint", n.endpoint, "method", n.method.String(), "arguments", msg["payload"])
	switch len(results) {
	case 0:
		msg["payload"] = nil
	case 1:
		msg["payload"] = results[0]
	default:
		msg["payload"] = results
	}
	out.Send(0, msg)
	return nil
}

func init() {
	method := opcuaendpoint.NodeIDProperty("Method", opcua.ClassMethod, 2)
	method.Placeholder = "ns=2;s=Line1.Start"
	object := opcuaendpoint.NodeIDProperty("Object", opcua.ClassObject, 3)
	object.Placeholder, object.Description = "ns=2;s=Line1", "Empty: the one the method belongs to"
	err := registry.GetGlobalRegistry().RegisterFactory("opcua method", func() registry.Node { return &Node{} }, registry.NodeMetadata{
		ID:          "opcua method",
		Type:        "opcua method",
		Name:        "OPC UA method",
		Description: "Calls a method of an OPC UA server",
		Category:    "protocol",
		Icon:        "play",
		Tags:        []string{"opc", "opcua", "opc-ua", "plc", "sps", "call", "command", "industrial"},
		Inputs:      []registry.Port{{ID: "input", Name: "Input", Description: "The arguments", Required: true}},
		Outputs:     []registry.Port{{ID: "output", Name: "Output", Description: "The results"}},
		ConfigSchema: registry.Schema{
			Properties: map[string]registry.Property{"endpoint": opcuaendpoint.Property(1), "nodeId": method, "objectId": object},
			Required:   []string{"endpoint", "nodeId"},
		},
		Help: "**Calls a method of an OPC UA server**, for example to start a job. The endpoint must allow it (*Flows may call methods*).\n\n" +
			"- **Arguments**: `msg.payload` is an array with the arguments in their order, or an object with them by name. If the method has one argument, it can be the value itself; if it has none, `msg.payload` does not matter. The node asks the server which types they have and converts to them.\n" +
			"- **Results**: `msg.payload` is the result, an array if there are several, or `null` if there is none.\n" +
			"- **Object**: only needed if several objects share the method.\n\n" +
			"**A call is never repeated by itself.** When no answer comes, the server may have carried it out all the same. The error says so, and a `queue` or `retry` does not send this message again.",
	})
	if err != nil {
		panic(err)
	}
}
