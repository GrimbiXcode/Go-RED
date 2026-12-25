// Package split provides the Split node implementation.
//
// Split breaks a single message's property (an array, an object, a
// string or a buffer) into one message per element and, like Node-RED, writes each
// element back into that property. The elements of a flow or global property
// go to msg.payload. Each part carries Node-RED-style msg.parts grouping
// metadata - {id, index, count, type, property, ...}, property being the
// path the element was written to - as a
// regular "parts" key on each output message, the same way msg.topic or
// msg.payload are just keys of the same map[string]interface{}. There is
// no dedicated engine-level representation for this (see
// docs/NODE_PALETTE_PLAN.md, Phase 4): a Join node downstream reads the
// same "parts" key back out.
//
// Each part is sent as its own message on the single output port.
package split

import (
	"bytes"
	"context"
	"fmt"
	"sort"
	"strings"

	"github.com/GrimbiXcode/Go-RED/internal/nodes/base"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
	"github.com/GrimbiXcode/Go-RED/internal/typedvalue"
	"github.com/google/uuid"
)

// Node holds a Split node's configuration.
type Node struct {
	// Property is the value to split, default msg.payload.
	Property typedvalue.PropertyRef
	// Mode is "array", "string", "buffer" or "object". Empty auto-detects from
	// Property's resolved Go type.
	Mode string
	// Separator is used in "string" and "buffer" mode; default "\n".
	Separator string
}

// Receive splits Property and sends one message per part.
func (n *Node) Receive(ctx context.Context, input registry.Msg, out registry.Output) error {
	_, propResolver := base.Resolvers(ctx, input)
	val, exists := n.Property.Get(propResolver)
	if !exists {
		return fmt.Errorf("split: property not found")
	}

	mode := n.Mode
	if mode == "" {
		mode = detectMode(val)
		if mode == "" {
			return fmt.Errorf("split: cannot auto-detect a split mode for %T; configure Mode explicitly", val)
		}
	}

	var parts []part
	switch mode {
	case "array":
		arr, ok := val.([]interface{})
		if !ok {
			return fmt.Errorf("split: property is not an array, got %T", val)
		}
		parts = splitArray(arr)
	case "string":
		str, ok := base.AsText(val)
		if !ok {
			return fmt.Errorf("split: property is not a string, got %T", val)
		}
		parts = n.splitString(str)
	case "buffer":
		data, ok := val.([]byte)
		if !ok {
			return fmt.Errorf("split: property is not a buffer, got %T", val)
		}
		for _, piece := range bytes.Split(data, []byte(n.separator())) {
			parts = append(parts, part{value: piece})
		}
	case "object":
		obj, ok := val.(map[string]interface{})
		if !ok {
			return fmt.Errorf("split: property is not an object, got %T", val)
		}
		parts = splitObject(obj)
	default:
		return fmt.Errorf("split: unsupported mode %q", mode)
	}

	// The property is overwritten in every part, so it is not copied into
	// each of them.
	target := n.target()
	if err := target.Set(typedvalue.PropertyResolver{Message: input}, nil); err != nil {
		return fmt.Errorf("split: %w", err)
	}
	groupID := uuid.New().String()
	for i, p := range parts {
		msg := registry.CloneMsg(input)
		if err := target.Set(typedvalue.PropertyResolver{Message: msg}, p.value); err != nil {
			return fmt.Errorf("split: %w", err)
		}
		info := map[string]interface{}{
			"id": groupID, "index": float64(i), "count": float64(len(parts)), "type": mode, "property": target.Path,
		}
		switch mode {
		case "string", "buffer":
			info["ch"] = n.separator()
		case "object":
			info["key"] = p.key
			msg["topic"] = p.key
		}
		msg["parts"] = info
		out.Send(0, msg)
	}
	return nil
}

// part is one element of the split value; key is set in "object" mode.
type part struct {
	key   string
	value interface{}
}

// target is the msg property each element is written to: Property itself, or
// msg.payload when Property is in a context store.
func (n *Node) target() typedvalue.PropertyRef {
	if n.Property.Type == typedvalue.TypeMsg && n.Property.Path != "" {
		return n.Property
	}
	return typedvalue.PropertyRef{Type: typedvalue.TypeMsg, Path: "payload"}
}

func detectMode(val interface{}) string {
	switch val.(type) {
	case []interface{}:
		return "array"
	case map[string]interface{}:
		return "object"
	case string:
		return "string"
	case []byte:
		return "buffer"
	default:
		return ""
	}
}

func splitArray(arr []interface{}) []part {
	parts := make([]part, len(arr))
	for i, item := range arr {
		parts[i].value = item
	}
	return parts
}

// separator is the configured separator, a line break by default.
func (n *Node) separator() string {
	if sep := base.Unescape(n.Separator); sep != "" {
		return sep
	}
	return "\n"
}

func (n *Node) splitString(s string) []part {
	pieces := strings.Split(s, n.separator())
	parts := make([]part, len(pieces))
	for i, p := range pieces {
		parts[i].value = p
	}
	return parts
}

func splitObject(obj map[string]interface{}) []part {
	parts := make([]part, 0, len(obj))
	for k, v := range obj {
		parts = append(parts, part{key: k, value: v})
	}
	// Deterministic order (map iteration order is not).
	sort.Slice(parts, func(i, j int) bool { return parts[i].key < parts[j].key })
	return parts
}

func (n *Node) Validate() error {
	switch n.Mode {
	case "", "array", "string", "buffer", "object":
		return nil
	default:
		return fmt.Errorf("split: unsupported mode %q", n.Mode)
	}
}

// SetConfig implements registry.Node.
func (n *Node) SetConfig(config map[string]interface{}) error {
	n.Property = base.ParsePropertyRef(config["property"], typedvalue.PropertyRef{Type: typedvalue.TypeMsg, Path: "payload"})
	if m, ok := config["mode"].(string); ok {
		n.Mode = m
	}
	if s, ok := config["separator"].(string); ok {
		n.Separator = s
	}
	return n.Validate()
}

func init() {
	reg := registry.GetGlobalRegistry()
	err := reg.RegisterFactory("split", func() registry.Node {
		return &Node{Property: typedvalue.PropertyRef{Type: typedvalue.TypeMsg, Path: "payload"}}
	}, registry.NodeMetadata{
		ID:          "split",
		Type:        "split",
		Name:        "Split",
		Description: "Splits an array, object, text or buffer into one message per element",
		Category:    "flow-control",
		Inputs: []registry.Port{
			{ID: "input", Name: "Input", Description: "Message to split", Required: true},
		},
		Outputs: []registry.Port{
			{ID: "output", Name: "Output", Description: "One message per element", Required: true},
		},
		ConfigSchema: registry.Schema{
			Properties: map[string]registry.Property{
				"property": {
					Type:       "object",
					Default:    map[string]interface{}{"type": "msg", "path": "payload"},
					Label:      "Property",
					Order:      1,
					Widget:     "typedInput",
					TypedInput: &registry.TypedInputOptions{Types: registry.PropertyRefTypes, Default: "msg"},
				},
				"mode": {
					Type:    "string",
					Default: "",
					Label:   "Mode",
					Order:   2,
					Widget:  "select",
					Options: []registry.Option{{Value: "", Label: "By payload type"}, {Value: "array", Label: "Array"}, {Value: "string", Label: "String"}, {Value: "buffer", Label: "Buffer"}, {Value: "object", Label: "Object"}},
				},
				"separator": {
					Type:        "string",
					Default:     "\n",
					Label:       "Separator",
					Placeholder: "\\n",
					Order:       3,
					Widget:      "text",
					VisibleWhen: &registry.Condition{Property: "mode", Values: []string{"", "string", "buffer"}},
				},
			},
		},
		Help: "**Splits a property into a sequence** of messages: one per array element, per line or separator of a string or buffer, or per key of an object. Each message carries its element in the same property (`msg.payload` for flow and global values) and `msg.parts`, so a `join` node can reassemble them.\n\n*Separator* understands `\\n`, `\\r` and `\\t`.",
		Icon: "scissors",
		Tags: []string{"flow-control", "split", "sequence"},
	})
	if err != nil {
		panic(err)
	}
}
