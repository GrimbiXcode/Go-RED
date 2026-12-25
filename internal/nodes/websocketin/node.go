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
	"sync"

	"github.com/GrimbiXcode/Go-RED/internal/hostguard"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/base"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/websocketlistener"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

// Provider is implemented by websocket-client.
type Provider interface {
	OnMessage(handler func(data []byte, isText bool)) (remove func())
}

// Node holds a WebSocket-in node's configuration.
type Node struct {
	// Server is a websocket-listener or websocket-client config node's ID.
	Server string
	// Connections makes the node tell who connects and disconnects instead
	// of passing messages on.
	Connections bool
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
	if listener, ok := exec.(*websocketlistener.Node); ok {
		defer n.listen(ctx, rt, listener, out)()
		<-ctx.Done()
		return nil
	}
	if n.Connections {
		return fmt.Errorf("websocket in: only a websocket-listener has clients that connect")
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
			"payload": payload(data, isText),
			"isText":  isText,
		})
	})()

	<-ctx.Done()
	return nil
}

// listen passes on what comes from the clients of a listener until stop is
// called.
func (n *Node) listen(ctx context.Context, rt *registry.NodeRuntime, l *websocketlistener.Node, out registry.Output) (stop func()) {
	// The first event waits until the clients that are there already have
	// been told, or one of them could seem to leave before it came.
	var mu sync.Mutex
	mu.Lock()
	connected, removeClients := l.OnClient(func(e websocketlistener.Event) {
		mu.Lock()
		defer mu.Unlock()
		if ctx.Err() != nil {
			return
		}
		rt.Status(websocketlistener.CountStatus(l.Count()))
		n.tell(ctx, out, e)
	})
	rt.Status(websocketlistener.CountStatus(l.Count()))
	for i, c := range connected {
		n.tell(ctx, out, websocketlistener.Event{Client: c, Connected: true, Count: i + 1})
	}
	mu.Unlock()
	if n.Connections {
		return removeClients
	}
	removeMessages := l.OnMessage(func(from *websocketlistener.Client, data []byte, isText bool) {
		if ctx.Err() != nil {
			return
		}
		msg := from.Msg()
		msg["payload"], msg["isText"] = payload(data, isText), isText
		// While the flow is full the connection is not read, which makes
		// the client wait.
		_ = registry.SendWait(ctx, out, 0, msg)
	})
	return func() { removeMessages(); removeClients() }
}

// payload is the content of a message: a buffer if it was sent as binary.
func payload(data []byte, isText bool) any {
	if isText {
		return base.TextOrBuffer(data)
	}
	return data
}

func (n *Node) tell(ctx context.Context, out registry.Output, e websocketlistener.Event) {
	if !n.Connections {
		return
	}
	msg := e.Client.Msg()
	msg["payload"], msg["clients"] = "connected", e.Count
	if !e.Connected {
		msg["payload"], msg["reason"] = "disconnected", e.Reason
	}
	_ = registry.SendWait(ctx, out, 0, msg)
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
	switch output := base.Config(config).String("output", "messages"); output {
	case "messages", "connections":
		n.Connections = output == "connections"
	default:
		return fmt.Errorf("websocket in: unknown output %q", output)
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
				"output": {
					Type:        "string",
					Default:     "messages",
					Label:       "Output",
					Order:       2,
					Widget:      "select",
					Options:     []registry.Option{{Value: "messages", Label: "What is received"}, {Value: "connections", Label: "Who connects and disconnects"}},
					Description: "Connections: for a listener only",
				},
			},
			Required: []string{"server"},
		},
		Help: "**Receives WebSocket messages** from the selected listener or client connection. `msg.payload` is the message text, or a buffer for a binary message.\n\n" +
			"From a listener the message also tells who sent it: `msg.auth` (`method`, `subject`, `scopes`, `claims`) if its access profile asks for credentials, `msg.req` (`url`, `query`, `params`, `ip`), and `msg._session`, with which `websocket out` answers this client. Keep it if you build a new message.\n\n" +
			"**Who connects and disconnects**: `msg.payload` is `connected` or `disconnected` and `msg.clients` how many are connected; `msg.reason` says why a connection ended. When the flow starts, those already connected are told too.",
		Icon: "plug",
		Tags: []string{"network", "websocket", "subscribe"},
	})
	if err != nil {
		panic(err)
	}
}
