// Package websocketout provides the "websocket out" node implementation -
// sends msg.payload through a shared websocket-listener or
// websocket-client config node (internal/nodes/websocketlistener,
// internal/nodes/websocketclient).
package websocketout

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/GrimbiXcode/Go-RED/internal/nodes/base"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/websocketlistener"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
	"github.com/GrimbiXcode/Go-RED/internal/typedvalue"
)

// Provider is implemented by websocket-listener and websocket-client.
type Provider interface {
	Send(data []byte, isText bool) error
}

// ContextProvider is the context-aware variant both config nodes also
// implement: the send is bounded by ctx (its deadline becomes the write
// deadline; an already-ended ctx fails at once). Receive prefers it over
// Provider.Send whenever the provider offers it.
type ContextProvider interface {
	SendContext(ctx context.Context, data []byte, isText bool) error
}

// Node holds a WebSocket-out node's configuration.
type Node struct {
	// Server is a websocket-listener or websocket-client config node's ID.
	Server string
	// To says which clients of a listener get the message.
	To string
	// Subject is the caller for ToSubject.
	Subject typedvalue.Value
}

// The values of Node.To.
const (
	ToAuto    = "auto"    // the sender, or all if msg does not come from a client
	ToSender  = "sender"  // the sender only
	ToSubject = "subject" // every connection of one caller
	ToAll     = "all"
)

// Receive sends msg's payload (passed through as-is for a string/[]byte
// - sent as a text/binary frame respectively - JSON-encoded as a text
// frame otherwise) via the shared server/client connection, then sends msg
// on.
func (n *Node) Receive(ctx context.Context, msg registry.Msg, out registry.Output) error {
	rt, ok := registry.RuntimeFromContext(ctx)
	if !ok {
		return fmt.Errorf("websocket out: no runtime available")
	}
	exec, ok := rt.GetNode(n.Server)
	if !ok {
		return fmt.Errorf("websocket out: server config node %q not found", n.Server)
	}
	provider, ok := exec.(Provider)
	if !ok {
		return fmt.Errorf("websocket out: node %q is not a websocket-listener/websocket-client", n.Server)
	}

	data, isText, err := toFrame(msg["payload"])
	if err != nil {
		return fmt.Errorf("websocket out: %w", err)
	}
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("websocket out: %w", err)
	}
	if listener, ok := exec.(*websocketlistener.Node); ok {
		var to websocketlistener.Target
		if to, err = n.target(ctx, listener, msg); err == nil {
			err = listener.SendTo(ctx, to, data, isText)
		}
	} else if cp, ok := provider.(ContextProvider); ok {
		err = cp.SendContext(ctx, data, isText)
	} else {
		err = provider.Send(data, isText)
	}
	if err != nil {
		return fmt.Errorf("websocket out: %w", err)
	}
	out.Send(0, msg)
	return nil
}

// target finds out who gets msg. It never falls back to everyone when the
// one client meant cannot be told.
func (n *Node) target(ctx context.Context, l *websocketlistener.Node, msg registry.Msg) (websocketlistener.Target, error) {
	switch n.To {
	case ToAll:
		return websocketlistener.Target{}, nil
	case ToSubject:
		subject, err := base.ResolveText(n.Subject, base.Resolver(ctx, msg))
		if err != nil {
			return websocketlistener.Target{}, err
		}
		if subject == "" {
			return websocketlistener.Target{}, errors.New("the name of the caller to send to is empty")
		}
		return websocketlistener.Target{Subject: subject}, nil
	}
	id, ours := l.Session(msg)
	switch {
	case !ours && n.To == ToSender:
		return websocketlistener.Target{}, errors.New("the message does not come from a client of this listener (msg._session)")
	case ours && id == "":
		return websocketlistener.Target{}, websocketlistener.ErrGone
	}
	return websocketlistener.Target{ID: id}, nil
}

func toFrame(payload interface{}) (data []byte, isText bool, err error) {
	switch v := payload.(type) {
	case []byte:
		return v, false, nil
	case string:
		return []byte(v), true, nil
	case nil:
		return []byte{}, true, nil
	default:
		encoded, err := json.Marshal(v)
		if err != nil {
			return nil, false, fmt.Errorf("payload cannot be encoded: %w", err)
		}
		return encoded, true, nil
	}
}

// Validate checks the configuration; SetConfig calls it.
func (n *Node) Validate() error {
	if n.Server == "" {
		return fmt.Errorf("websocket out: server is required")
	}
	switch n.To {
	case "", ToAuto, ToSender, ToAll:
		return nil
	case ToSubject:
		if err := n.Subject.Validate(); err != nil {
			return fmt.Errorf("websocket out: caller: %w", err)
		}
		return nil
	}
	return fmt.Errorf("websocket out: unknown recipient %q", n.To)
}

// SetConfig implements registry.Node.
func (n *Node) SetConfig(config map[string]interface{}) error {
	if v, ok := config["server"].(string); ok {
		n.Server = v
	}
	n.To = base.Config(config).String("to", ToAuto)
	n.Subject = typedvalue.Value{Type: typedvalue.TypeMsg, Value: "auth.subject"}
	if raw, ok := config["subject"]; ok {
		n.Subject = base.ParseValue(raw)
	}
	return n.Validate()
}

func init() {
	reg := registry.GetGlobalRegistry()
	err := reg.RegisterFactory("websocket out", func() registry.Node {
		return &Node{}
	}, registry.NodeMetadata{
		ID:          "websocket out",
		Type:        "websocket out",
		Name:        "WebSocket out",
		Description: "Sends msg.payload over a WebSocket connection",
		Category:    "network",
		Inputs: []registry.Port{
			{ID: "input", Name: "Input", Description: "Message to send", Required: true},
		},
		Outputs: []registry.Port{
			{ID: "output", Name: "Output", Description: "Message after a successful send", Required: true},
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
				"to": {
					Type:    "string",
					Default: ToAuto,
					Label:   "Send to",
					Order:   2,
					Widget:  "select",
					Options: []registry.Option{
						{Value: ToAuto, Label: "The sender, or everyone if there is none"},
						{Value: ToSender, Label: "The sender only"},
						{Value: ToSubject, Label: "One user or device"},
						{Value: ToAll, Label: "Everyone"},
					},
					Description: "For the clients of a listener",
				},
				"subject": {
					Type:        "object",
					Default:     map[string]interface{}{"type": "msg", "path": "auth.subject"},
					Label:       "User or device",
					Order:       3,
					Widget:      registry.WidgetTypedInput,
					TypedInput:  &registry.TypedInputOptions{Types: registry.ValueTypes, Default: "msg"},
					Description: "The name in the access profile, as in msg.auth.subject",
					VisibleWhen: &registry.Condition{Property: "to", Values: []string{ToSubject}},
				},
			},
			Required: []string{"server"},
		},
		Help: "**Sends `msg.payload` over WebSocket**, to the server of a client connection or to clients of a listener. *Send to* chooses among those:\n\n" +
			"- **The sender, or everyone if there is none**: a message that began at `websocket in` is answered to the client it came from (`msg._session`), any other goes to all, as in Node-RED.\n" +
			"- **The sender only**: a message without `msg._session` is an error. Choose this when answers must not reach others.\n" +
			"- **One user or device**: all connections of this name. The listener needs an access profile.\n" +
			"- **Everyone**.\n\n" +
			"If the one meant is not connected (any more), that is an error a `catch` node can handle.",
		Icon: "plug-zap",
		Tags: []string{"network", "websocket", "publish"},
	})
	if err != nil {
		panic(err)
	}
}
