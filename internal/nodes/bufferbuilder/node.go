// Package bufferbuilder provides the "buffer builder" node: it makes the
// bytes of a telegram from named values.
package bufferbuilder

import (
	"context"
	"fmt"

	"github.com/GrimbiXcode/Go-RED/internal/frame"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/base"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/framefields"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
	"github.com/GrimbiXcode/Go-RED/internal/typedvalue"
)

var payload = typedvalue.PropertyRef{Type: typedvalue.TypeMsg, Path: "payload"}

// Node holds the configuration.
type Node struct {
	property typedvalue.PropertyRef
	layout   *frame.Layout
}

// SetConfig implements registry.Node.
func (n *Node) SetConfig(config map[string]any) error {
	n.property = base.ParsePropertyRef(config["property"], payload)
	var err error
	if n.layout, err = framefields.Layout(config); err != nil {
		return fmt.Errorf("buffer builder: %w", err)
	}
	return nil
}

// Receive implements registry.InputNode.
func (n *Node) Receive(ctx context.Context, msg registry.Msg, out registry.Output) error {
	_, resolver := base.Resolvers(ctx, msg)
	value, _ := n.property.Get(resolver)
	var data []byte
	var err error
	switch v := value.(type) {
	case map[string]any:
		data, err = n.layout.Build(n.values(v))
	case []any:
		records := make([]map[string]any, len(v))
		for i, item := range v {
			record, ok := item.(map[string]any)
			if !ok {
				return fmt.Errorf("buffer builder: record %d is not an object with values by name", i+1)
			}
			records[i] = n.values(record)
		}
		data, err = n.layout.BuildAll(records)
	default:
		err = fmt.Errorf("needs an object with values by name, or an array of them")
	}
	if err == nil {
		err = n.property.Set(resolver, data)
	}
	if err != nil {
		return fmt.Errorf("buffer builder: %w", err)
	}
	out.Send(0, msg)
	return nil
}

func (n *Node) values(in map[string]any) map[string]any {
	out := make(map[string]any, len(n.layout.Fields))
	for _, f := range n.layout.Fields {
		if v, ok := in[f.Name]; ok && f.HasValue() {
			out[f.Name] = framefields.Value(f, v)
		}
	}
	return out
}

func init() {
	properties, _ := framefields.Properties(2)
	properties["property"] = registry.Property{
		Type: "object", Default: map[string]any{"type": "msg", "path": "payload"}, Label: "Values in", Order: 1, Widget: registry.WidgetTypedInput,
		TypedInput: &registry.TypedInputOptions{Types: []string{"msg"}, Default: "msg"},
	}
	err := registry.GetGlobalRegistry().RegisterFactory("buffer builder", func() registry.Node { return &Node{} }, registry.NodeMetadata{
		ID:          "buffer builder",
		Type:        "buffer builder",
		Name:        "Buffer builder",
		Description: "Makes the bytes of a telegram from named values",
		Category:    "parser",
		Inputs:      []registry.Port{{ID: "input", Name: "Input", Description: "Message with an object with values by name, or an array of them", Required: true}},
		Outputs:     []registry.Port{{ID: "output", Name: "Output", Description: "Message with the buffer", Required: true}},
		ConfigSchema: registry.Schema{
			Properties: properties,
			Required:   []string{"fields"},
		},
		Help: "**Makes bytes from values**, for example a telegram for `tcp out`, `serial out` or `mqtt out`, without code. `buffer parser` does the reverse, with the same fields.\n\n" +
			"The input is an object with the values by name, `{\"temperature\": 21.5}`; an array of them gives the fields once for each. The result is a buffer.\n\n" +
			"A value that is missing or does not fit its type is an error, and nothing is sent. Names without a field are ignored. A field with the length of another one is worked out and needs no value. Texts with a length are filled up with zero bytes, and so are bytes no field takes.\n\n" +
			framefields.Help,
		Icon: "binary",
		Tags: []string{"parser", "buffer", "binary", "bytes", "telegram", "frame", "protocol", "bits", "crc", "bcd", "int16", "float"},
	})
	if err != nil {
		panic(err)
	}
}
