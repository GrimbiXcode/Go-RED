// Package s7write provides the "s7 write" node: it writes msg.payload to a
// Siemens S7 controller.
package s7write

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"

	"github.com/GrimbiXcode/Go-RED/internal/nodes/base"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/s7plc"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
	"github.com/GrimbiXcode/Go-RED/internal/s7"
)

const (
	writeTags  = "tags"
	writeRange = "range"
)

// Node holds the configuration.
type Node struct {
	plc      string
	what     string
	names    []string
	address  string
	start    s7.Range
	reporter s7plc.Reporter
}

// SetConfig implements registry.Node.
func (n *Node) SetConfig(config map[string]any) error {
	c := base.Config(config)
	n.plc, n.what, n.names = c.String("plc", ""), c.String("what", writeTags), base.TrimmedList(c.StringSlice("tags"))
	n.address = c.String("address", "")
	switch {
	case n.plc == "":
		return errors.New("s7 write: an S7 controller is required")
	case n.what != writeTags && n.what != writeRange:
		return fmt.Errorf("s7 write: unknown choice %q", n.what)
	}
	if n.what == writeRange {
		var err error
		if n.start, err = s7plc.ParseStart(n.address); err != nil {
			return fmt.Errorf("s7 write: %w", err)
		}
	}
	return nil
}

// Start implements registry.Starter: what cannot work shows at once.
func (n *Node) Start(ctx context.Context, _ registry.Output) error {
	plc, rt, err := s7plc.Find(ctx, n.plc)
	if err == nil && n.what == writeTags {
		_, err = plc.Tags(n.names)
	}
	if err != nil {
		return fmt.Errorf("s7 write: %w", err)
	}
	if plc.MayWrite(n.what == writeRange) != nil {
		rt.Status(registry.Status{Fill: "red", Shape: "ring", Text: "writing is not allowed"})
	} else {
		base.WarnTarget(ctx, plc.Target())
	}
	return nil
}

// Receive implements registry.InputNode. Everything is checked before the
// first value is written.
func (n *Node) Receive(ctx context.Context, msg registry.Msg, out registry.Output) error {
	plc, rt, err := s7plc.Find(ctx, n.plc)
	if err == nil {
		err = plc.MayWrite(n.what == writeRange)
	}
	if err != nil {
		return fmt.Errorf("s7 write: %w", err)
	}
	var written map[string]any // for the log
	if n.what == writeTags {
		var writes []s7.Write
		if writes, written, err = n.values(plc, msg); err != nil {
			return fmt.Errorf("s7 write: %w", err)
		}
		err = plc.Write(ctx, writes)
	} else {
		data, ok := msg["payload"].([]byte)
		if !ok || len(data) == 0 {
			return errors.New("s7 write: msg.payload must be a buffer")
		}
		written = map[string]any{n.address: fmt.Sprintf("%d bytes", len(data))}
		err = plc.WriteRange(ctx, n.start, data)
	}
	n.reporter.Report(rt, "written", err)
	if err != nil {
		slog.Warn("s7 write failed", "flow", rt.FlowID, "node", rt.NodeID, "plc", n.plc, "values", written, "err", err)
		return fmt.Errorf("s7 write: %w", err)
	}
	slog.Info("s7 write", "flow", rt.FlowID, "node", rt.NodeID, "plc", n.plc, "values", written)
	out.Send(0, msg)
	return nil
}

// values are the writes for a message: an object in msg.payload has values
// by name; any other payload is the value of the only name of the node, or of
// msg.topic.
func (n *Node) values(plc *s7plc.Node, msg registry.Msg) ([]s7.Write, map[string]any, error) {
	allowed, err := plc.Tags(n.names)
	if err != nil {
		return nil, nil, err
	}
	values, ok := msg["payload"].(map[string]any)
	if !ok {
		name, _ := msg["topic"].(string)
		if len(n.names) == 1 {
			name = n.names[0]
		}
		if name == "" {
			return nil, nil, errors.New("msg.payload must be an object with values by name, or msg.topic the name of the value")
		}
		values = map[string]any{name: msg["payload"]}
	}
	if len(values) == 0 {
		return nil, nil, errors.New("msg.payload has no values")
	}
	for _, name := range slices.Sorted(maps.Keys(values)) {
		if !slices.ContainsFunc(allowed, func(t s7.Tag) bool { return t.Name == name }) {
			return nil, nil, fmt.Errorf("%q is not a value this node writes", name)
		}
	}
	var writes []s7.Write
	for _, t := range allowed { // in the order of the lists, not a random one
		value, ok := values[t.Name]
		if !ok {
			continue
		}
		w, err := prepare(t, value)
		if err != nil {
			return nil, nil, err
		}
		writes = append(writes, w)
	}
	return writes, values, nil
}

func prepare(t s7.Tag, value any) (s7.Write, error) {
	switch {
	case t.IsText():
		return t.Prepare(value)
	case t.IsBool():
		if f, isNumber := base.ToFloat(value); isNumber && (f == 0 || f == 1) {
			return t.Prepare(f == 1)
		}
		if on, ok := base.ToBool(value); ok {
			return t.Prepare(on)
		}
		return s7.Write{}, fmt.Errorf("%s: needs true or false", t.Name)
	}
	switch value.(type) {
	case int64, uint64: // keep every digit
		return t.Prepare(value)
	}
	number, ok := base.ParseFloat(value)
	if !ok {
		return s7.Write{}, fmt.Errorf("%s: needs a number", t.Name)
	}
	return t.Prepare(number)
}

func init() {
	when := func(value string) *registry.Condition {
		return &registry.Condition{Property: "what", Values: []string{value}}
	}
	err := registry.GetGlobalRegistry().RegisterFactory("s7 write", func() registry.Node { return &Node{} }, registry.NodeMetadata{
		ID:          "s7 write",
		Type:        "s7 write",
		Name:        "S7 write",
		Description: "Writes values to a Siemens S7 controller",
		Category:    "protocol",
		Icon:        "sliders-horizontal",
		Tags:        []string{"s7", "siemens", "simatic", "plc", "sps", "data block", "setpoint", "industrial"},
		Inputs:      []registry.Port{{ID: "input", Name: "Input", Description: "The values to write", Required: true}},
		Outputs:     []registry.Port{{ID: "output", Name: "Output", Description: "The message, once the controller has confirmed"}},
		ConfigSchema: registry.Schema{
			Properties: map[string]registry.Property{
				"plc": s7plc.Property(1),
				"what": {Type: "string", Default: writeTags, Label: "Write", Order: 2, Widget: registry.WidgetSelect, Options: []registry.Option{
					{Value: writeTags, Label: "Values of the controller"}, {Value: writeRange, Label: "Bytes from an address"}}},
				"tags": {Type: "array", Default: []any{}, Label: "Names", Order: 3, Widget: registry.WidgetStringList, Placeholder: "setpoint", VisibleWhen: when(writeTags),
					Description: "What messages may write; empty: all values"},
				"address": {Type: "string", Default: "", Label: "First address", Order: 4, Widget: registry.WidgetText, Placeholder: "DB1.DBB0", VisibleWhen: when(writeRange)},
			},
			Required: []string{"plc"},
		},
		Help: "**Writes `msg.payload` to a Siemens S7 controller** and sends the message on when the controller has confirmed. The S7 controller must allow it (*Flows may write*).\n\n" +
			"- **Values of the controller**: `msg.payload` is the value if the node has one name, or `msg.topic` is the name. An object writes several values by name, in the order of the list.\n" +
			"- **Bytes from an address**: `msg.payload` is a buffer, for example of a `buffer builder`.\n\n" +
			"All values are checked before the first one is written. A number that does not fit the type is an error and not cut off, and a text is only written where the controller has a STRING of the length in the settings.\n\n" +
			"**A write is never repeated by itself.** When no answer comes, the controller may have carried it out all the same; the error says so. A `queue` in front repeats failed writes: use it for setpoints, not for commands that must happen once.\n\n" +
			"Writing outputs (Q) has little effect: the program of the controller sets them again in every cycle. Write into a data block that the program reads.",
	})
	if err != nil {
		panic(err)
	}
}
