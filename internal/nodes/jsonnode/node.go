// Package jsonnode provides the JSON node implementation (Node-RED type ID
// "json" - named jsonnode here to avoid shadowing the imported
// encoding/json package within this file).
//
// JSON converts msg.payload bidirectionally based on its current type: a
// string is parsed as JSON, anything else is marshaled to a JSON string.
package jsonnode

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/GrimbiXcode/Go-RED/internal/nodes/base"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

// Node holds a JSON node's configuration.
type Node struct {
	// Pretty indents the output when stringifying.
	Pretty bool
}

// Receive parses msg.payload if it's a string or a buffer, or marshals it to a JSON
// string otherwise, and sends the message on.
func (n *Node) Receive(ctx context.Context, msg registry.Msg, out registry.Output) error {
	switch payload := msg["payload"].(type) {
	case string, []byte:
		text, _ := base.AsText(payload)
		var parsed interface{}
		if err := json.Unmarshal([]byte(text), &parsed); err != nil {
			return fmt.Errorf("json: %w", err)
		}
		msg["payload"] = parsed
	default:
		var (
			data []byte
			err  error
		)
		if n.Pretty {
			data, err = json.MarshalIndent(payload, "", "  ")
		} else {
			data, err = json.Marshal(payload)
		}
		if err != nil {
			return fmt.Errorf("json: %w", err)
		}
		msg["payload"] = string(data)
	}
	out.Send(0, msg)
	return nil
}

// SetConfig implements registry.Node.
func (n *Node) SetConfig(config map[string]any) error {
	if p, ok := config["pretty"].(bool); ok {
		n.Pretty = p
	}
	return nil
}

func init() {
	reg := registry.GetGlobalRegistry()
	err := reg.RegisterFactory("json", func() registry.Node {
		return &Node{}
	}, registry.NodeMetadata{
		ID:          "json",
		Type:        "json",
		Name:        "JSON",
		Description: "Converts msg.payload between a JSON string and an object, based on its current type",
		Category:    "parser",
		Inputs: []registry.Port{
			{ID: "input", Name: "Input", Description: "Message with a JSON string or object payload", Required: true},
		},
		Outputs: []registry.Port{
			{ID: "output", Name: "Output", Description: "Message with the converted payload", Required: true},
		},
		ConfigSchema: registry.Schema{
			Properties: map[string]registry.Property{
				"pretty": {
					Type:    "boolean",
					Default: false,
					Label:   "Pretty-print output",
					Order:   1,
					Widget:  "boolean",
				},
			},
		},
		Help: "**Converts between JSON text and objects** in `msg.payload`: a string or a buffer is parsed, anything else is serialised.",
		Icon: "braces",
		Tags: []string{"parser", "json"},
	})
	if err != nil {
		panic(err)
	}
}
