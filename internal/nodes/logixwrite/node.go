// Package logixwrite provides the "logix write" node: it writes msg.payload
// to an Allen-Bradley Logix controller.
package logixwrite

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"

	"github.com/GrimbiXcode/Go-RED/internal/logix"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/base"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/logixplc"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

// Node holds the configuration.
type Node struct {
	plc      string
	names    []string
	reporter logixplc.Reporter
}

// SetConfig implements registry.Node.
func (n *Node) SetConfig(config map[string]any) error {
	c := base.Config(config)
	n.plc, n.names = c.String("plc", ""), base.TrimmedList(c.StringSlice("tags"))
	if n.plc == "" {
		return errors.New("logix write: a Logix controller is required")
	}
	return nil
}

// Start implements registry.Starter: what cannot work shows at once.
func (n *Node) Start(ctx context.Context, _ registry.Output) error {
	plc, rt, err := logixplc.Find(ctx, n.plc)
	if err == nil {
		_, err = plc.Tags(n.names)
	}
	if err != nil {
		return fmt.Errorf("logix write: %w", err)
	}
	if plc.MayWrite() != nil {
		rt.Status(registry.Status{Fill: "red", Shape: "ring", Text: "writing is not allowed"})
	} else {
		base.WarnTarget(ctx, plc.Target())
	}
	return nil
}

// Receive implements registry.InputNode.
func (n *Node) Receive(ctx context.Context, msg registry.Msg, out registry.Output) error {
	plc, rt, err := logixplc.Find(ctx, n.plc)
	if err == nil {
		err = plc.MayWrite()
	}
	var writes []logix.Write
	if err == nil {
		writes, err = n.values(plc, msg)
	}
	if err != nil {
		return fmt.Errorf("logix write: %w", err)
	}
	written := map[string]any{} // for the log
	for _, w := range writes {
		written[w.Name] = w.Value
		if b, ok := w.Value.([]byte); ok {
			written[w.Name] = fmt.Sprintf("%d bytes", len(b))
		}
	}
	err = plc.Write(ctx, writes)
	n.reporter.Report(rt, "written", err)
	if err != nil {
		slog.Warn("logix write failed", "flow", rt.FlowID, "node", rt.NodeID, "plc", n.plc, "values", written, "err", err)
		return fmt.Errorf("logix write: %w", err)
	}
	slog.Info("logix write", "flow", rt.FlowID, "node", rt.NodeID, "plc", n.plc, "values", written)
	out.Send(0, msg)
	return nil
}

// values are the writes for a message: an object in msg.payload has values
// by name; any other payload is the value of the only name of the node, or of
// msg.topic.
func (n *Node) values(plc *logixplc.Node, msg registry.Msg) ([]logix.Write, error) {
	allowed, err := plc.Tags(n.names)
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
		if !slices.ContainsFunc(allowed, func(t logix.Tag) bool { return t.Name == name }) {
			return nil, fmt.Errorf("%q is not a value this node writes", name)
		}
	}
	var writes []logix.Write
	for _, t := range allowed { // in the order of the lists, not a random one
		if value, ok := values[t.Name]; ok {
			writes = append(writes, logix.Write{Tag: t, Value: value})
		}
	}
	return writes, nil
}

func init() {
	err := registry.GetGlobalRegistry().RegisterFactory("logix write", func() registry.Node { return &Node{} }, registry.NodeMetadata{
		ID:          "logix write",
		Type:        "logix write",
		Name:        "Logix write",
		Description: "Writes values to an Allen-Bradley Logix controller",
		Category:    "protocol",
		Icon:        "sliders-horizontal",
		Tags:        []string{"logix", "ethernet/ip", "cip", "allen-bradley", "rockwell", "controllogix", "compactlogix", "plc", "sps", "tag", "setpoint", "industrial"},
		Inputs:      []registry.Port{{ID: "input", Name: "Input", Description: "The values to write", Required: true}},
		Outputs:     []registry.Port{{ID: "output", Name: "Output", Description: "The message, once the controller has confirmed"}},
		ConfigSchema: registry.Schema{
			Properties: map[string]registry.Property{
				"plc": logixplc.Property(1),
				"tags": {Type: "array", Default: []any{}, Label: "Names", Order: 3, Widget: registry.WidgetStringList, Placeholder: "setpoint",
					Description: "What messages may write; empty: all values"},
			},
			Required: []string{"plc"},
		},
		Help: "**Writes `msg.payload` to an Allen-Bradley Logix controller** over EtherNet/IP and sends the message on when the controller has confirmed. The Logix controller must allow it (*Flows may write*).\n\n" +
			"`msg.payload` is the value if the node has one name, or `msg.topic` is the name. An object writes several values by name, in the order of the list. Several elements of an array need a list of that length.\n\n" +
			"The controller is asked for the types first, and all values are checked before the first one is written. A number that does not fit is an error and not cut off, and so is a text that is too long. A bit is changed without touching the others.\n\n" +
			"**A write is never repeated by itself.** When no answer comes, the controller may have carried it out all the same; the error says so. A `queue` in front repeats failed writes: use it for setpoints, not for commands that must happen once.\n\n" +
			"Outputs and values that the program calculates are overwritten in every scan. Write into a tag that the program reads.",
	})
	if err != nil {
		panic(err)
	}
}
