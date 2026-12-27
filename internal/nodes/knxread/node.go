// Package knxread provides the "knx read" node: it asks the devices of a KNX
// installation for values.
package knxread

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/GrimbiXcode/Go-RED/internal/knx"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/base"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/knxgateway"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

const (
	sendObject = "object"
	sendEach   = "each"
)

// Node holds the configuration.
type Node struct {
	gateway  string
	names    []string
	output   string
	timeout  time.Duration
	reporter knxgateway.Reporter
}

// SetConfig implements registry.Node.
func (n *Node) SetConfig(config map[string]any) error {
	c := base.Config(config)
	n.gateway, n.names, n.output, n.timeout = c.String("gateway", ""), base.TrimmedList(c.StringSlice("names")), c.String("output", sendObject), c.Duration("timeoutMs", 3*time.Second)
	switch {
	case n.gateway == "":
		return errors.New("knx read: a KNX gateway is required")
	case n.output != sendObject && n.output != sendEach:
		return fmt.Errorf("knx read: unknown output %q", n.output)
	case n.timeout <= 0:
		return errors.New("knx read: the time to wait for an answer must be positive")
	}
	return nil
}

// Start implements registry.Starter: what cannot work shows at once.
func (n *Node) Start(ctx context.Context, _ registry.Output) error {
	gateway, _, err := knxgateway.Find(ctx, n.gateway)
	if err == nil {
		_, err = gateway.Tags(n.names)
	}
	if err != nil {
		return fmt.Errorf("knx read: %w", err)
	}
	base.WarnTarget(ctx, gateway.Target())
	return nil
}

// Receive implements registry.InputNode.
func (n *Node) Receive(ctx context.Context, msg registry.Msg, out registry.Output) error {
	gateway, rt, err := knxgateway.Find(ctx, n.gateway)
	var tags []knx.Tag
	if err == nil {
		tags, err = gateway.Tags(n.names)
	}
	values, units := map[string]any{}, map[string]any{}
	for _, t := range tags {
		var data knx.Data
		if data, err = gateway.Client().Read(ctx, t.Group, n.timeout); err == nil {
			values[t.Name], err = t.Type.Decode(data)
		}
		if err != nil {
			err = fmt.Errorf("%s: %w", t.Name, err)
			break
		}
		if t.Unit != "" {
			units[t.Name] = t.Unit
		}
	}
	if rt != nil {
		n.reporter.Report(rt, "read", err)
	}
	if err != nil {
		return fmt.Errorf("knx read: %w", err)
	}
	msg["timestamp"] = float64(time.Now().UnixMilli())
	if n.output == sendObject {
		msg["payload"] = values
		if len(units) > 0 {
			msg["units"] = units
		}
		out.Send(0, msg)
		return nil
	}
	for _, t := range tags {
		m := registry.CloneMsg(msg)
		m["topic"], m["payload"] = t.Name, values[t.Name]
		if t.Unit != "" {
			m["unit"] = t.Unit
		}
		out.Send(0, m)
	}
	return nil
}

func init() {
	err := registry.GetGlobalRegistry().RegisterFactory("knx read", func() registry.Node { return &Node{} }, registry.NodeMetadata{
		ID:          "knx read",
		Type:        "knx read",
		Name:        "KNX read",
		Description: "Asks KNX devices for values",
		Category:    "protocol",
		Icon:        "gauge",
		Tags:        []string{"knx", "eib", "knxnet/ip", "building", "gebäude", "industrial"},
		Inputs:      []registry.Port{{ID: "input", Name: "Input", Description: "Asks for every message", Required: true}},
		Outputs:     []registry.Port{{ID: "output", Name: "Output", Description: "The values"}},
		ConfigSchema: registry.Schema{
			Properties: map[string]registry.Property{
				"gateway": knxgateway.Property(1),
				"names": {Type: "array", Default: []any{}, Label: "Names", Order: 2, Widget: registry.WidgetStringList, Placeholder: "temperature",
					Description: "Empty: all values of the gateway"},
				"output": {Type: "string", Default: sendObject, Label: "Send", Order: 3, Widget: registry.WidgetSelect, Options: []registry.Option{
					{Value: sendObject, Label: "One message with all values"}, {Value: sendEach, Label: "A message for each value"}}},
				"timeoutMs": {Type: "number", Default: float64(3000), Min: base.FloatPtr(1), Label: "Wait for an answer", Order: 4, Widget: registry.WidgetDuration, Unit: "ms"},
			},
			Required: []string{"gateway"},
		},
		Help: "**Asks for values on the KNX bus**, one after the other, and sends them when all are there.\n\n" +
			"`msg.payload` is an object with the values by name, `msg.units` has their units. With *A message for each value*, `msg.topic` is the name, `msg.payload` the value and `msg.unit` the unit. `msg.timestamp` is when they were read, in ms since 1970.\n\n" +
			"A device answers only for a group object with the *Read* flag in the ETS. If nobody answers for one value, there is no message but an error for `catch`.\n\n" +
			"To follow a value, use `knx in`: devices send changes by themselves, and asking again and again fills the bus.",
	})
	if err != nil {
		panic(err)
	}
}
