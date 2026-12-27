// Package bacnetwrite provides the "bacnet write" node: it writes msg.payload
// to a BACnet/IP device.
package bacnetwrite

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"

	"github.com/GrimbiXcode/Go-RED/internal/bacnet"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/bacnetdevice"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/base"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

// Node holds the configuration.
type Node struct {
	device   string
	priority uint8
	names    []string
	reporter bacnetdevice.Reporter
}

// SetConfig implements registry.Node.
func (n *Node) SetConfig(config map[string]any) error {
	c := base.Config(config)
	priority := c.Int("priority", 16)
	n.device, n.names, n.priority = c.String("device", ""), base.TrimmedList(c.StringSlice("names")), uint8(min(max(priority, 0), 255))
	if n.device == "" {
		return errors.New("bacnet write: a BACnet device is required")
	}
	if priority < 3 || priority > 16 || priority == 6 {
		return errors.New("bacnet write: the priority must be 3 to 16 and not 6: 1 and 2 are for the safety of people, and 6 is for minimum on and off times")
	}
	return nil
}

// Start implements registry.Starter: what cannot work shows at once.
func (n *Node) Start(ctx context.Context, _ registry.Output) error {
	device, rt, err := bacnetdevice.Find(ctx, n.device)
	if err == nil {
		_, err = device.Tags(n.names)
	}
	if err != nil {
		return fmt.Errorf("bacnet write: %w", err)
	}
	if device.MayWrite() != nil {
		rt.Status(registry.Status{Fill: "red", Shape: "ring", Text: "writing is not allowed"})
	} else {
		base.WarnTarget(ctx, device.Target())
	}
	return nil
}

// Receive implements registry.InputNode.
func (n *Node) Receive(ctx context.Context, msg registry.Msg, out registry.Output) error {
	device, rt, err := bacnetdevice.Find(ctx, n.device)
	if err == nil {
		err = device.MayWrite()
	}
	var writes []bacnet.Write
	if err == nil {
		writes, err = n.values(device, msg)
	}
	if err != nil {
		return fmt.Errorf("bacnet write: %w", err)
	}
	written := map[string]any{} // for the log
	for _, w := range writes {
		written[w.Name] = w.Value
		if b, ok := w.Value.([]byte); ok {
			written[w.Name] = fmt.Sprintf("%d bytes", len(b))
		}
	}
	err = device.Write(ctx, writes, n.priority)
	n.reporter.Report(rt, "written", err)
	if err != nil {
		slog.Warn("bacnet write failed", "flow", rt.FlowID, "node", rt.NodeID, "device", n.device, "priority", n.priority, "values", written, "err", err)
		return fmt.Errorf("bacnet write: %w", err)
	}
	slog.Info("bacnet write", "flow", rt.FlowID, "node", rt.NodeID, "device", n.device, "priority", n.priority, "values", written)
	out.Send(0, msg)
	return nil
}

// values are the writes for a message: an object in msg.payload has values
// by name; any other payload is the value of the only name of the node, or of
// msg.topic.
func (n *Node) values(device *bacnetdevice.Node, msg registry.Msg) ([]bacnet.Write, error) {
	allowed, err := device.Tags(n.names)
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
	for _, name := range slices.Sorted(maps.Keys(values)) {
		if !slices.ContainsFunc(allowed, func(t bacnet.Tag) bool { return t.Name == name }) {
			return nil, fmt.Errorf("%q is not a value this node writes", name)
		}
	}
	var writes []bacnet.Write
	for _, t := range allowed { // in the order of the lists, not a random one
		if value, ok := values[t.Name]; ok {
			writes = append(writes, bacnet.Write{Tag: t, Value: value})
		}
	}
	return writes, nil
}

func init() {
	err := registry.GetGlobalRegistry().RegisterFactory("bacnet write", func() registry.Node { return &Node{} }, registry.NodeMetadata{
		ID:          "bacnet write",
		Type:        "bacnet write",
		Name:        "BACnet write",
		Description: "Writes values to a BACnet/IP device",
		Category:    "protocol",
		Icon:        "sliders-horizontal",
		Tags:        []string{"bacnet", "bacnet/ip", "building", "hvac", "gebäude", "setpoint", "priority", "industrial"},
		Inputs:      []registry.Port{{ID: "input", Name: "Input", Description: "The values to write", Required: true}},
		Outputs:     []registry.Port{{ID: "output", Name: "Output", Description: "The message, once the device has confirmed"}},
		ConfigSchema: registry.Schema{
			Properties: map[string]registry.Property{
				"device": bacnetdevice.Property(1),
				"names": {Type: "array", Default: []any{}, Label: "Names", Order: 3, Widget: registry.WidgetStringList, Placeholder: "setpoint",
					Description: "What messages may write; empty: all values"},
				"priority": {Type: "number", Default: float64(16), Min: base.FloatPtr(3), Max: base.FloatPtr(16), Label: "Priority", Order: 4, Widget: registry.WidgetNumber,
					Description: "16 is the lowest, 8 that of people"},
			},
			Required: []string{"device"},
		},
		Help: "**Writes `msg.payload` to a BACnet/IP device** and sends the message on when the device has confirmed. The BACnet device must allow it (*Flows may write*).\n\n" +
			"`msg.payload` is the value if the node has one name, or `msg.topic` is the name. An object writes several values by name, one after the other in the order of the list.\n\n" +
			"**Priority**: outputs and many values keep what was written for each of 16 priorities, and the lowest number wins. A value stays there, even when this server is off, **until `null` is written with the same priority**. The program of the device then has a say again. 1, 2 and 6 are not for flows.\n\n" +
			"The device is asked for the types first, and all values are checked before the first one is written. If the device refuses one, those before it are written; the error says how many.\n\n" +
			"**A write is never repeated by itself.** When no answer comes, the device may have carried it out all the same; the error says so. A `queue` in front repeats failed writes.",
	})
	if err != nil {
		panic(err)
	}
}
