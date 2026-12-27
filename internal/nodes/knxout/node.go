// Package knxout provides the "knx out" node: it writes msg.payload to group
// addresses of a KNX installation.
package knxout

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"

	"github.com/GrimbiXcode/Go-RED/internal/knx"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/base"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/knxgateway"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

// Node holds the configuration.
type Node struct {
	gateway  string
	names    []string
	reporter knxgateway.Reporter
}

// SetConfig implements registry.Node.
func (n *Node) SetConfig(config map[string]any) error {
	c := base.Config(config)
	n.gateway, n.names = c.String("gateway", ""), base.TrimmedList(c.StringSlice("names"))
	if n.gateway == "" {
		return errors.New("knx out: a KNX gateway is required")
	}
	return nil
}

// Start implements registry.Starter: what cannot work shows at once.
func (n *Node) Start(ctx context.Context, _ registry.Output) error {
	gateway, rt, err := knxgateway.Find(ctx, n.gateway)
	if err == nil {
		_, err = gateway.Tags(n.names)
	}
	if err != nil {
		return fmt.Errorf("knx out: %w", err)
	}
	if gateway.MayWrite() != nil {
		rt.Status(registry.Status{Fill: "red", Shape: "ring", Text: "writing is not allowed"})
	} else {
		base.WarnTarget(ctx, gateway.Target())
	}
	return nil
}

// write is a value and what goes to the bus for it.
type write struct {
	knx.Tag
	value any
	data  knx.Data
}

// Receive implements registry.InputNode.
func (n *Node) Receive(ctx context.Context, msg registry.Msg, out registry.Output) error {
	gateway, rt, err := knxgateway.Find(ctx, n.gateway)
	if err == nil {
		err = gateway.MayWrite()
	}
	var writes []write
	if err == nil {
		writes, err = n.values(gateway, msg)
	}
	if err != nil {
		return fmt.Errorf("knx out: %w", err)
	}
	written := map[string]any{} // for the log
	for i, w := range writes {
		if err = gateway.Client().Send(ctx, knx.Event{Group: w.Group, Kind: knx.Write, Data: w.data}); err != nil {
			err = fmt.Errorf("writing %s: %w", w.Name, err)
			if len(writes) > 1 {
				err = fmt.Errorf("%w (%d of %d are written)", err, i, len(writes))
			}
			break
		}
		written[w.Name] = w.value
		if b, ok := w.value.([]byte); ok {
			written[w.Name] = fmt.Sprintf("%d bytes", len(b))
		}
	}
	n.reporter.Report(rt, "written", err)
	if err != nil {
		slog.Warn("knx out failed", "flow", rt.FlowID, "node", rt.NodeID, "gateway", n.gateway, "written", written, "err", err)
		return fmt.Errorf("knx out: %w", err)
	}
	slog.Info("knx out", "flow", rt.FlowID, "node", rt.NodeID, "gateway", n.gateway, "values", written)
	out.Send(0, msg)
	return nil
}

// values are the writes for a message: an object in msg.payload has values
// by name; any other payload is the value of the only name of the node, or of
// msg.topic.
func (n *Node) values(gateway *knxgateway.Node, msg registry.Msg) ([]write, error) {
	allowed, err := gateway.Tags(n.names)
	if err != nil {
		return nil, err
	}
	name, _ := msg["topic"].(string)
	if len(n.names) == 1 {
		name = n.names[0]
	}
	values, ok := msg["payload"].(map[string]any)
	if ok {
		// The value of a blind, for example, is an object itself.
		if tag, err := gateway.Tags([]string{name}); err == nil && tag[0].Type.IsObject() {
			_, ok = values[name]
		}
	}
	if !ok {
		if name == "" {
			return nil, errors.New("msg.payload must be an object with values by name, or msg.topic the name of the value")
		}
		values = map[string]any{name: msg["payload"]}
	}
	if len(values) == 0 {
		return nil, errors.New("msg.payload has no values")
	}
	for _, name := range slices.Sorted(maps.Keys(values)) {
		if !slices.ContainsFunc(allowed, func(t knx.Tag) bool { return t.Name == name }) {
			return nil, fmt.Errorf("%q is not a value this node writes", name)
		}
	}
	var writes []write
	for _, t := range allowed { // in the order of the lists, not a random one
		if value, ok := values[t.Name]; ok {
			data, err := t.Type.Encode(value)
			if err != nil {
				return nil, fmt.Errorf("%s: %w", t.Name, err)
			}
			writes = append(writes, write{t, value, data})
		}
	}
	return writes, nil
}

func init() {
	err := registry.GetGlobalRegistry().RegisterFactory("knx out", func() registry.Node { return &Node{} }, registry.NodeMetadata{
		ID:          "knx out",
		Type:        "knx out",
		Name:        "KNX out",
		Description: "Writes values to the KNX bus",
		Category:    "protocol",
		Icon:        "log-out",
		Tags:        []string{"knx", "eib", "knxnet/ip", "building", "gebäude", "switch", "industrial"},
		Inputs:      []registry.Port{{ID: "input", Name: "Input", Description: "The values to write", Required: true}},
		Outputs:     []registry.Port{{ID: "output", Name: "Output", Description: "The message, once the telegrams are on the bus"}},
		ConfigSchema: registry.Schema{
			Properties: map[string]registry.Property{
				"gateway": knxgateway.Property(1),
				"names": {Type: "array", Default: []any{}, Label: "Names", Order: 2, Widget: registry.WidgetStringList, Placeholder: "light",
					Description: "What messages may write; empty: all values"},
			},
			Required: []string{"gateway"},
		},
		Help: "**Writes `msg.payload` to group addresses** and sends the message on when the telegrams are on the bus. The KNX gateway must allow it (*Flows may write*).\n\n" +
			"`msg.payload` is the value if the node has one name, or `msg.topic` is the name. An object writes several values by name, one after the other in the order of the list. For the datapoint types 2, 3 and 18, the value itself is an object. What values look like is in the help of the KNX gateway.\n\n" +
			"All values are checked before the first one is written. If one does not get through, those before it are written; the error says how many.\n\n" +
			"**On the bus does not mean done**: KNX does not say if a device has carried it out. Use `knx in` with its status address to know. The bus takes some 25 to 50 telegrams per second, for all devices together.\n\n" +
			"**A write is never repeated by itself.** If the error says that the gateway did not answer, the telegram may have got through all the same. A `queue` in front repeats failed writes.",
	})
	if err != nil {
		panic(err)
	}
}
