// Package debug implements the "debug" node: it shows messages in the
// editor's debug sidebar and optionally logs them on the server.
package debug

import (
	"context"
	"fmt"
	"log/slog"

	"github.com/GrimbiXcode/Go-RED/internal/nodes/base"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

// Output modes.
const (
	// OutputPayload shows msg.payload.
	OutputPayload = "payload"
	// OutputFull shows the complete message.
	OutputFull = "full"
)

// Node is the debug node. It is a sink: it sends nothing.
type Node struct {
	Enabled         bool
	Output          string
	OutputToConsole bool
}

func newNode() registry.Node {
	return &Node{Enabled: true, Output: OutputPayload}
}

// SetConfig implements registry.Node.
func (n *Node) SetConfig(config map[string]any) error {
	c := base.Config(config)
	n.Enabled = c.Bool("enabled", true)
	n.Output = c.String("output", OutputPayload)
	if n.Output == "" {
		n.Output = OutputPayload
	}
	n.OutputToConsole = c.Bool("outputToConsole", false)
	if n.Output != OutputPayload && n.Output != OutputFull {
		return fmt.Errorf("debug: output must be %q or %q", OutputPayload, OutputFull)
	}
	return nil
}

// Receive implements registry.InputNode.
func (n *Node) Receive(ctx context.Context, msg registry.Msg, _ registry.Output) error {
	if !n.Enabled {
		return nil
	}
	shown := n.shown(msg)
	topic, _ := msg["topic"].(string)
	if rt, ok := base.Runtime(ctx); ok {
		rt.Debug(registry.DebugOutput{Payload: shown, Topic: topic})
		if n.OutputToConsole {
			slog.Info("debug", "flow", rt.FlowID, "node", rt.NodeID, "topic", topic, "value", shown)
		}
	} else if n.OutputToConsole {
		slog.Info("debug", "topic", topic, "value", shown)
	}
	return nil
}

// shown is the part of msg the sidebar displays.
func (n *Node) shown(msg registry.Msg) any {
	if n.Output != OutputFull {
		if payload, ok := msg["payload"]; ok {
			return payload
		}
	}
	return msg
}

func init() {
	err := registry.GetGlobalRegistry().RegisterFactory("debug", newNode, registry.NodeMetadata{
		ID:          "debug",
		Type:        "debug",
		Name:        "Debug",
		Description: "Shows messages in the debug sidebar",
		Category:    "output",
		Inputs: []registry.Port{
			{ID: "input", Name: "Input", Description: "Message to debug", Required: true},
		},
		ConfigSchema: registry.Schema{
			Properties: map[string]registry.Property{
				"output": {
					Type:        "string",
					Description: "What to show: msg.payload or the full message",
					Default:     OutputPayload,
					Label:       "Output",
					Order:       1,
					Widget:      registry.WidgetSelect,
					Options:     []registry.Option{{Value: OutputPayload, Label: "msg.payload"}, {Value: OutputFull, Label: "complete message"}},
				},
				"enabled": {
					Type:        "boolean",
					Description: "Whether debug output is enabled",
					Default:     true,
					Label:       "Enabled",
					Order:       2,
					Widget:      registry.WidgetBoolean,
				},
				"outputToConsole": {
					Type:        "boolean",
					Description: "Also write each message to the server log",
					Default:     false,
					Label:       "Also write to the server log",
					Order:       3,
					Widget:      registry.WidgetBoolean,
				},
			},
		},
		Help: "**Shows messages in the Debug sidebar.** By default only `msg.payload` is shown; switch to the complete message to see every property. Node errors and warnings also appear in the sidebar.",
		Icon: "bug",
		Tags: []string{"output", "debug", "log"},
	})
	if err != nil {
		panic(err)
	}
}
