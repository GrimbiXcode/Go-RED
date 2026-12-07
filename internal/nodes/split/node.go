// Package split provides the Split node implementation.
//
// Split breaks a single message's property (an array, an object, or a
// string) into one message per element, attaching Node-RED-style
// msg.parts grouping metadata - {id, index, count, type, ...} - as a
// regular "parts" key on each output message, the same way msg.topic or
// msg.payload are just keys of the same map[string]interface{}. There is
// no dedicated engine-level representation for this (see
// docs/NODE_PALETTE_PLAN.md, Phase 4): a Join node downstream reads the
// same "parts" key back out.
//
// Each part is sent as its own message on the single output port.
package split

import (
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
	// Mode is "array", "string", or "object". Empty auto-detects from
	// Property's resolved Go type.
	Mode string
	// Separator is used in "string" mode; default "\n".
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

	var parts []map[string]interface{}
	switch mode {
	case "array":
		arr, ok := val.([]interface{})
		if !ok {
			return fmt.Errorf("split: property is not an array, got %T", val)
		}
		parts = n.splitArray(arr, input)
	case "string":
		str, ok := val.(string)
		if !ok {
			return fmt.Errorf("split: property is not a string, got %T", val)
		}
		parts = n.splitString(str, input)
	case "object":
		obj, ok := val.(map[string]interface{})
		if !ok {
			return fmt.Errorf("split: property is not an object, got %T", val)
		}
		parts = n.splitObject(obj, input)
	default:
		return fmt.Errorf("split: unsupported mode %q", mode)
	}

	for _, p := range parts {
		out.Send(0, p)
	}
	return nil
}

func detectMode(val interface{}) string {
	switch val.(type) {
	case []interface{}:
		return "array"
	case map[string]interface{}:
		return "object"
	case string:
		return "string"
	default:
		return ""
	}
}

func (n *Node) splitArray(arr []interface{}, input map[string]interface{}) []map[string]interface{} {
	groupID := uuid.New().String()
	result := make([]map[string]interface{}, len(arr))
	for i, item := range arr {
		msg := registry.CloneMsg(input)
		msg["payload"] = item
		msg["parts"] = map[string]interface{}{
			"id": groupID, "index": float64(i), "count": float64(len(arr)), "type": "array",
		}
		result[i] = msg
	}
	return result
}

func (n *Node) splitString(s string, input map[string]interface{}) []map[string]interface{} {
	sep := n.Separator
	if sep == "" {
		sep = "\n"
	}
	pieces := strings.Split(s, sep)
	groupID := uuid.New().String()
	result := make([]map[string]interface{}, len(pieces))
	for i, p := range pieces {
		msg := registry.CloneMsg(input)
		msg["payload"] = p
		msg["parts"] = map[string]interface{}{
			"id": groupID, "index": float64(i), "count": float64(len(pieces)), "type": "string", "ch": sep,
		}
		result[i] = msg
	}
	return result
}

func (n *Node) splitObject(obj map[string]interface{}, input map[string]interface{}) []map[string]interface{} {
	keys := make([]string, 0, len(obj))
	for k := range obj {
		keys = append(keys, k)
	}
	sort.Strings(keys) // deterministic order (map iteration order is not)

	groupID := uuid.New().String()
	result := make([]map[string]interface{}, len(keys))
	for i, k := range keys {
		msg := registry.CloneMsg(input)
		msg["payload"] = obj[k]
		msg["topic"] = k
		msg["parts"] = map[string]interface{}{
			"id": groupID, "index": float64(i), "count": float64(len(keys)), "type": "object", "key": k,
		}
		result[i] = msg
	}
	return result
}

func (n *Node) Validate() error {
	switch n.Mode {
	case "", "array", "string", "object":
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
		Description: "Splits an array, object, or string property into one message per element, with msg.parts grouping metadata for Join/Sort",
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
					Type:        "object",
					Description: `Property to split, e.g. {"type":"msg","path":"payload"}`,
					Default:     map[string]interface{}{"type": "msg", "path": "payload"},
					Label:       "Property",
					Order:       1,
					Widget:      "typedInput",
					TypedInput:  &registry.TypedInputOptions{Types: registry.PropertyRefTypes, Default: "msg"},
				},
				"mode": {
					Type:        "string",
					Description: "array, string, or object; empty auto-detects from the property's type",
					Default:     "",
					Label:       "Mode",
					Order:       2,
					Widget:      "select",
					Options:     []registry.Option{{Value: "", Label: "By payload type"}, {Value: "array", Label: "Array"}, {Value: "string", Label: "String"}, {Value: "object", Label: "Object"}},
				},
				"separator": {
					Type:        "string",
					Description: "Separator for string mode",
					Default:     "\n",
					Label:       "Separator",
					Placeholder: "\\n",
					Order:       3,
					Widget:      "text",
					VisibleWhen: &registry.Condition{Property: "mode", Values: []string{"", "string"}},
				},
			},
		},
		Help: "**Splits `msg.payload` into a sequence** of messages: one per array element, per line or separator of a string, or per key of an object. Each message carries `msg.parts` so a `join` node can reassemble them.",
		Icon: "scissors",
		Tags: []string{"flow-control", "split", "sequence"},
	})
	if err != nil {
		panic(err)
	}
}
