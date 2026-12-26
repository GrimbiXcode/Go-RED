// Package opcuawrite provides the "opcua write" node: it writes msg.payload
// to an OPC UA server.
package opcuawrite

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"

	"github.com/GrimbiXcode/Go-RED/internal/nodes/base"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/opcuaendpoint"
	"github.com/GrimbiXcode/Go-RED/internal/opcua"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

const (
	writeValues = "values"
	writeNode   = "node"
)

// Node holds the configuration.
type Node struct {
	endpoint string
	what     string
	names    []string
	address  opcua.Address
	reporter opcuaendpoint.Reporter
}

// SetConfig implements registry.Node.
func (n *Node) SetConfig(config map[string]any) error {
	c := base.Config(config)
	n.endpoint, n.what, n.names = c.String("endpoint", ""), c.String("what", writeValues), base.TrimmedList(c.StringSlice("names"))
	switch {
	case n.endpoint == "":
		return fmt.Errorf("opcua write: an OPC UA endpoint is required")
	case n.what != writeValues && n.what != writeNode:
		return fmt.Errorf("opcua write: unknown choice %q", n.what)
	}
	if id := c.String("nodeId", ""); n.what == writeNode && id != "" {
		var err error
		if n.address, err = opcua.ParseAddress(id); err != nil {
			return fmt.Errorf("opcua write: %w", err)
		}
	}
	return nil
}

// Start implements registry.Starter: what cannot work shows at once.
func (n *Node) Start(ctx context.Context, _ registry.Output) error {
	endpoint, rt, err := opcuaendpoint.Find(ctx, n.endpoint)
	if err == nil && n.what == writeValues {
		_, err = endpoint.Values(n.names)
	}
	if err != nil {
		return fmt.Errorf("opcua write: %w", err)
	}
	if endpoint.MayWrite(n.what == writeNode) != nil {
		rt.Status(registry.Status{Fill: "red", Shape: "ring", Text: "writing is not allowed"})
	} else {
		base.WarnTarget(ctx, endpoint.Target())
	}
	return nil
}

// Receive implements registry.InputNode.
func (n *Node) Receive(ctx context.Context, msg registry.Msg, out registry.Output) error {
	endpoint, rt, err := opcuaendpoint.Find(ctx, n.endpoint)
	if err == nil {
		err = endpoint.MayWrite(n.what == writeNode)
	}
	if err != nil {
		return fmt.Errorf("opcua write: %w", err)
	}
	writes, err := n.writes(endpoint, msg)
	if err != nil {
		return fmt.Errorf("opcua write: %w", err)
	}
	written := make(map[string]any, len(writes)) // for the log
	for _, w := range writes {
		written[w.Name] = w.Value
	}
	err = endpoint.Client().Write(ctx, writes)
	n.reporter.Report(rt, "written", err)
	if err != nil {
		slog.Warn("opcua write failed", "flow", rt.FlowID, "node", rt.NodeID, "endpoint", n.endpoint, "values", written, "err", err)
		return fmt.Errorf("opcua write: %w", err)
	}
	slog.Info("opcua write", "flow", rt.FlowID, "node", rt.NodeID, "endpoint", n.endpoint, "values", written)
	out.Send(0, msg)
	return nil
}

func (n *Node) writes(endpoint *opcuaendpoint.Node, msg registry.Msg) ([]opcua.Write, error) {
	if n.what == writeNode {
		address := n.address
		if id, ok := msg["nodeId"]; ok {
			text, ok := id.(string)
			if !ok {
				return nil, errors.New("msg.nodeId must be a text")
			}
			var err error
			if address, err = opcua.ParseAddress(text); err != nil {
				return nil, err
			}
		}
		if address.IsZero() {
			return nil, errors.New("a node ID is missing, in the node or in msg.nodeId")
		}
		return []opcua.Write{{Name: address.String(), Address: address, Value: msg["payload"]}}, nil
	}
	// An object has values by name; any other payload is the value of the
	// only name of the node, or of msg.topic.
	allowed, err := endpoint.Values(n.names)
	if err != nil {
		return nil, err
	}
	values, ok := msg["payload"].(map[string]any)
	if !ok {
		name, _ := msg["topic"].(string)
		if len(n.names) == 1 {
			name = n.names[0]
		}
		if name == "" {
			return nil, errors.New("msg.payload must be an object with values by name, or msg.topic the name of the value")
		}
		values = map[string]any{name: msg["payload"]}
	}
	if len(values) == 0 {
		return nil, errors.New("msg.payload has no values")
	}
	var writes []opcua.Write
	for _, v := range allowed {
		if value, ok := values[v.Name]; ok {
			writes = append(writes, opcua.Write{Name: v.Name, Address: v.Address, Value: value})
		}
	}
	for _, name := range slices.Sorted(maps.Keys(values)) {
		if !slices.ContainsFunc(allowed, func(v opcuaendpoint.Value) bool { return v.Name == name }) {
			return nil, fmt.Errorf("%q is not a value this node writes", name)
		}
	}
	return writes, nil
}

func init() {
	when := func(value string) *registry.Condition {
		return &registry.Condition{Property: "what", Values: []string{value}}
	}
	nodeID := opcuaendpoint.NodeIDProperty("Node ID", opcua.ClassVariable, 4)
	nodeID.VisibleWhen, nodeID.Description = when(writeNode), "Empty: from msg.nodeId"
	err := registry.GetGlobalRegistry().RegisterFactory("opcua write", func() registry.Node { return &Node{} }, registry.NodeMetadata{
		ID:          "opcua write",
		Type:        "opcua write",
		Name:        "OPC UA write",
		Description: "Writes values to an OPC UA server",
		Category:    "protocol",
		Icon:        "sliders-horizontal",
		Tags:        []string{"opc", "opcua", "opc-ua", "plc", "sps", "setpoint", "industrial"},
		Inputs:      []registry.Port{{ID: "input", Name: "Input", Description: "The values to write", Required: true}},
		Outputs:     []registry.Port{{ID: "output", Name: "Output", Description: "The message, once the server has confirmed"}},
		ConfigSchema: registry.Schema{
			Properties: map[string]registry.Property{
				"endpoint": opcuaendpoint.Property(1),
				"what": {Type: "string", Default: writeValues, Label: "Write", Order: 2, Widget: registry.WidgetSelect, Options: []registry.Option{
					{Value: writeValues, Label: "Values of the endpoint"}, {Value: writeNode, Label: "A node ID"}}},
				"names": {Type: "array", Default: []any{}, Label: "Names", Order: 3, Widget: registry.WidgetStringList, Placeholder: "setpoint", VisibleWhen: when(writeValues),
					Description: "What messages may write; empty: all values"},
				"nodeId": nodeID,
			},
			Required: []string{"endpoint"},
		},
		Help: "**Writes `msg.payload` to an OPC UA server** and sends the message on when the server has confirmed. The endpoint must allow it (*Flows may write*).\n\n" +
			"- **Values of the endpoint**: `msg.payload` is the value if the node has one name, or `msg.topic` is the name. An object writes several values by name, all in one request.\n" +
			"- **A node ID**: `msg.payload` is the value; `msg.nodeId` replaces the setting. The endpoint must allow *Any node*.\n\n" +
			"The node asks the server for the type of each value and converts to it. If one value does not fit, for example 300 for a byte or 1.5 for a whole number, nothing is written. The server itself may still refuse one of several values; the error names it, and the others are written.\n\n" +
			"**A write is never repeated by itself.** When no answer comes, the server may have carried it out all the same; the error says so. A `queue` in front repeats failed writes: use it for setpoints, not for commands that must happen once.",
	})
	if err != nil {
		panic(err)
	}
}
