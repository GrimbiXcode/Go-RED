// Package websocketin provides the "websocket in" node implementation -
// emits one message per message received on a shared websocket-listener or
// websocket-client config node (internal/nodes/websocketlistener,
// internal/nodes/websocketclient - either works, since both expose the
// same OnMessage method this node type-asserts for).
package websocketin

import (
	"context"
	"errors"
	"fmt"

	"github.com/GrimbiXcode/Go-RED/internal/hostguard"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/base"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

// Provider is implemented by websocket-listener and websocket-client.
type Provider interface {
	OnMessage(handler func(data []byte, isText bool)) (remove func())
}

// Node holds a WebSocket-in node's configuration.
type Node struct {
	// Server is a websocket-listener or websocket-client config node's ID.
	Server string
}

// Start resolves Server via registry.NodeRuntime.GetNode and registers a
// handler that sends one message per received WebSocket message, until ctx
// is cancelled. WebSocket in has no input port, so it implements only
// registry.Starter.
func (n *Node) Start(ctx context.Context, out registry.Output) error {
	rt, ok := registry.RuntimeFromContext(ctx)
	if !ok {
		return fmt.Errorf("websocket in: no runtime available")
	}
	exec, ok := rt.GetNode(n.Server)
	if !ok {
		return fmt.Errorf("websocket in: server config node %q not found", n.Server)
	}
	provider, ok := exec.(Provider)
	if !ok {
		return fmt.Errorf("websocket in: node %q is not a websocket-listener/websocket-client", n.Server)
	}

	if p, ok := provider.(interface{ Refused() error }); ok && errors.Is(p.Refused(), hostguard.ErrTargetNotReleased) {
		rt.Status(base.NotReleased)
	}

	// The config node may live on, for other nodes and flows, so the handler
	// is taken back; one that runs just then sends nothing.
	defer provider.OnMessage(func(data []byte, isText bool) {
		if ctx.Err() != nil {
			return
		}
		// While the flow is full the connection is not read, which makes
		// the peer wait.
		_ = registry.SendWait(ctx, out, 0, registry.Msg{
			"payload": string(data),
			"isText":  isText,
		})
	})()

	<-ctx.Done()
	return nil
}

// Validate checks the configuration; SetConfig calls it.
func (n *Node) Validate() error {
	if n.Server == "" {
		return fmt.Errorf("websocket in: server is required")
	}
	return nil
}

// SetConfig implements registry.Node.
func (n *Node) SetConfig(config map[string]interface{}) error {
	if v, ok := config["server"].(string); ok {
		n.Server = v
	}
	return n.Validate()
}

func init() {
	reg := registry.GetGlobalRegistry()
	err := reg.RegisterFactory("websocket in", func() registry.Node {
		return &Node{}
	}, registry.NodeMetadata{
		ID:          "websocket in",
		Type:        "websocket in",
		Name:        "WebSocket in",
		Description: "Receives WebSocket messages",
		Category:    "network",
		Inputs:      []registry.Port{},
		Outputs: []registry.Port{
			{ID: "output", Name: "Output", Description: "One message per received WebSocket message", Required: true},
		},
		ConfigSchema: registry.Schema{
			Properties: map[string]registry.Property{
				"server": {
					Type:      "string",
					Default:   "",
					Label:     "Connection",
					Order:     1,
					Widget:    "nodeSelect",
					NodeTypes: []string{"websocket-listener", "websocket-client"},
				},
			},
			Required: []string{"server"},
		},
		Help: "**Receives WebSocket messages** from the selected listener or client connection. `msg.payload` is the message text.",
		Icon: "plug",
		Tags: []string{"network", "websocket", "subscribe"},
	})
	if err != nil {
		panic(err)
	}
}
