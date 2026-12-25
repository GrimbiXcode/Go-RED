// Package bufferparser provides the "buffer parser" node: it reads named
// values from the bytes of a telegram.
package bufferparser

import (
	"context"
	"fmt"
	"maps"

	"github.com/GrimbiXcode/Go-RED/internal/frame"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/base"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/framefields"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
	"github.com/GrimbiXcode/Go-RED/internal/typedvalue"
)

const (
	sendObject = "object"
	sendEach   = "each"
)

var payload = typedvalue.PropertyRef{Type: typedvalue.TypeMsg, Path: "payload"}

// Node holds the configuration.
type Node struct {
	property typedvalue.PropertyRef
	layout   *frame.Layout
	records  string
	output   string
}

// SetConfig implements registry.Node.
func (n *Node) SetConfig(config map[string]any) error {
	c := base.Config(config)
	n.property = base.ParsePropertyRef(config["property"], payload)
	n.records, n.output = c.String("records", framefields.OneRecord), c.String("output", sendObject)
	var err error
	if n.layout, err = framefields.Layout(config); err != nil {
		return fmt.Errorf("buffer parser: %w", err)
	}
	n.layout.Exact = c.Bool("exact", false)
	switch {
	case n.records != framefields.OneRecord && n.records != framefields.ManyRecords:
		return fmt.Errorf("buffer parser: unknown choice %q", n.records)
	case n.output != sendObject && n.output != sendEach:
		return fmt.Errorf("buffer parser: unknown output %q", n.output)
	}
	return nil
}

// Receive implements registry.InputNode.
func (n *Node) Receive(ctx context.Context, msg registry.Msg, out registry.Output) error {
	_, resolver := base.Resolvers(ctx, msg)
	value, ok := n.property.Get(resolver)
	if !ok {
		return fmt.Errorf("buffer parser: there is no %s", n.property.Path)
	}
	var data []byte
	switch v := value.(type) {
	case []byte:
		data = v
	case string:
		// Nodes that receive bytes make text of them if they happen to be
		// valid UTF-8, which loses nothing.
		data = []byte(v)
	default:
		return fmt.Errorf("buffer parser: needs a buffer, not %T", value)
	}

	if n.records == framefields.ManyRecords {
		records, err := n.layout.ParseAll(data)
		if err != nil {
			return fmt.Errorf("buffer parser: %w", err)
		}
		list := make([]any, len(records))
		for i, r := range records {
			list[i] = r
		}
		return n.send(ctx, msg, list, out)
	}
	values, err := n.layout.Parse(data)
	if err != nil {
		return fmt.Errorf("buffer parser: %w", err)
	}
	if n.output == sendObject {
		return n.send(ctx, msg, values, out)
	}
	for _, f := range n.layout.Fields {
		if !f.HasValue() {
			continue
		}
		each := registry.Msg(maps.Clone(msg))
		each["topic"], each["payload"] = f.Name, values[f.Name]
		out.Send(0, registry.CloneMsg(each))
	}
	return nil
}

func (n *Node) send(ctx context.Context, msg registry.Msg, v any, out registry.Output) error {
	_, resolver := base.Resolvers(ctx, msg)
	if err := n.property.Set(resolver, v); err != nil {
		return fmt.Errorf("buffer parser: %w", err)
	}
	out.Send(0, msg)
	return nil
}

func init() {
	properties, next := framefields.Properties(2)
	properties["property"] = registry.Property{
		Type: "object", Default: map[string]any{"type": "msg", "path": "payload"}, Label: "Buffer in", Order: 1, Widget: registry.WidgetTypedInput,
		TypedInput: &registry.TypedInputOptions{Types: []string{"msg"}, Default: "msg"},
	}
	properties["records"] = registry.Property{Type: "string", Default: framefields.OneRecord, Label: "The fields are there", Group: "Output", Order: next, Widget: registry.WidgetSelect, Options: []registry.Option{
		{Value: framefields.OneRecord, Label: "Once"}, {Value: framefields.ManyRecords, Label: "Again and again up to the end"}}}
	properties["output"] = registry.Property{Type: "string", Default: sendObject, Label: "Send", Group: "Output", Order: next + 1, Widget: registry.WidgetSelect, Options: []registry.Option{
		{Value: sendObject, Label: "One message with all values"}, {Value: sendEach, Label: "A message for each value"}},
		VisibleWhen: &registry.Condition{Property: "records", Values: []string{"", framefields.OneRecord}}}
	properties["exact"] = registry.Property{Type: "boolean", Default: false, Label: "More bytes are an error", Group: "Output", Order: next + 2, Widget: registry.WidgetBoolean, Description: "Otherwise the rest is ignored",
		VisibleWhen: &registry.Condition{Property: "records", Values: []string{"", framefields.OneRecord}}}
	err := registry.GetGlobalRegistry().RegisterFactory("buffer parser", func() registry.Node { return &Node{} }, registry.NodeMetadata{
		ID:          "buffer parser",
		Type:        "buffer parser",
		Name:        "Buffer parser",
		Description: "Reads named values from the bytes of a telegram",
		Category:    "parser",
		Inputs:      []registry.Port{{ID: "input", Name: "Input", Description: "Message with a buffer", Required: true}},
		Outputs:     []registry.Port{{ID: "output", Name: "Output", Description: "Message with the values", Required: true}},
		ConfigSchema: registry.Schema{
			Properties: properties,
			Required:   []string{"fields"},
		},
		Help: "**Reads values from bytes**, for example a telegram from `tcp in`, `serial in` or `mqtt in`, without code. `buffer builder` does the reverse.\n\n" +
			"The result is an object with the values by name. *A message for each value* sends them one by one, with the name in `msg.topic` and the value in `msg.payload`, for example to a `point` node. If the fields are there *again and again*, the result is an array of objects.\n\n" +
			"Set the node that receives the bytes to *Buffer*. A telegram that is too short, has a wrong checksum or other fixed bytes is an error for a `catch` node and gives no values. This node does not find out where a telegram begins and ends.\n\n" +
			framefields.Help + "\n\nA floating-point number that is none (NaN) becomes `null`.",
		Icon: "binary",
		Tags: []string{"parser", "buffer", "binary", "bytes", "telegram", "frame", "protocol", "bits", "crc", "bcd", "int16", "float"},
	})
	if err != nil {
		panic(err)
	}
}
