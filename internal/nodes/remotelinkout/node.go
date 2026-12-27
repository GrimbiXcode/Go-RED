// Package remotelinkout provides the "remote link out" node: it sends
// messages over an MQTT broker to the "remote link in" nodes of other
// servers, or the answer to a call back (internal/nodes/remotelink).
package remotelinkout

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/GrimbiXcode/Go-RED/internal/nodes/base"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/mqttbroker"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/remotelink"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
	"github.com/GrimbiXcode/Go-RED/internal/tracing"
	"github.com/GrimbiXcode/Go-RED/internal/typedvalue"
)

const nodeType = "remote link out"

// Values of Node.Mode.
const (
	ModeServer = "server"
	ModeAll    = "all"
	ModeReturn = "return"
)

// Node is a "remote link out" node.
type Node struct {
	remotelink.Settings
	Mode   string
	Link   string
	Server typedvalue.Value // with ModeServer

	buffered bool
	left     remotelink.LeftOut
}

// Receive implements registry.InputNode: it is through when the broker has
// the message.
func (n *Node) Receive(ctx context.Context, msg registry.Msg, _ registry.Output) error {
	rt, ok := registry.RuntimeFromContext(ctx)
	if !ok {
		return errors.New("remote link out: not running in a flow")
	}
	broker, err := n.Find(rt)
	if err != nil {
		return fmt.Errorf("remote link out: %w", err)
	}
	var topic, call string
	switch n.Mode {
	case ModeReturn:
		if topic, call, ok = remotelink.Noted(n.Topics, msg); !ok {
			rt.Warn("remote link out: the message has no call to return to")
			return nil
		}
	case ModeAll:
		topic = n.All(n.Link)
	default:
		values, _ := base.Resolvers(ctx, msg)
		v, err := n.Server.Resolve(values)
		if err != nil {
			return fmt.Errorf("remote link out: server: %w", err)
		}
		server, err := remotelink.ServerName(v)
		if err != nil {
			return registry.Permanent(fmt.Errorf("remote link out: %w", err))
		}
		topic = n.To(server, n.Link)
	}

	e, left, err := remotelink.New(ctx, rt, msg)
	if err != nil {
		return registry.Permanent(fmt.Errorf("remote link out: %w", err))
	}
	n.left.Warn(rt, nodeType, left)
	e.Answer = call
	payload, err := json.Marshal(e)
	if err != nil {
		return registry.Permanent(fmt.Errorf("remote link out: %w", err))
	}
	p := mqttbroker.Publication{Topic: topic, Payload: payload, QoS: n.QoS, AtOnce: n.buffered}
	registry.SpanOf(ctx).SetKind(tracing.Producer)
	if err := broker.Publish(ctx, p, func() { registry.AllowNext(ctx) }); err != nil {
		return fmt.Errorf("remote link out: %w", err)
	}
	return nil
}

// SetConfig implements registry.Node.
func (n *Node) SetConfig(config map[string]any) error {
	c := base.Config(config)
	var err error
	if n.Settings, err = remotelink.ReadSettings(c); err != nil {
		return fmt.Errorf("remote link out: %w", err)
	}
	n.buffered = c.Buffered()
	if n.buffered && n.QoS == 0 {
		return errors.New("remote link out: the buffer needs QoS 1 or 2, because with 0 the broker does not confirm messages")
	}
	n.Mode = c.String("mode", ModeServer)
	n.Link = strings.TrimSpace(c.String("link", ""))
	switch n.Mode {
	case ModeReturn:
		return nil
	case ModeServer, ModeAll:
	default:
		return fmt.Errorf("remote link out: unknown mode %q", n.Mode)
	}
	if err := remotelink.CheckLink(n.Link); err != nil {
		return fmt.Errorf("remote link out: %w", err)
	}
	if n.Mode == ModeServer {
		if n.Server, err = remotelink.ReadServer(config["server"]); err != nil {
			return fmt.Errorf("remote link out: %w", err)
		}
	}
	return nil
}

func init() {
	link := remotelink.LinkProperty(5)
	link.VisibleWhen = &registry.Condition{Property: "mode", Values: []string{ModeServer, ModeAll}}
	server := remotelink.ServerProperty(4)
	server.VisibleWhen = &registry.Condition{Property: "mode", Values: []string{ModeServer}}
	err := registry.GetGlobalRegistry().RegisterFactory(nodeType, func() registry.Node { return &Node{} }, registry.NodeMetadata{
		ID:          nodeType,
		Type:        nodeType,
		Name:        "Remote Link Out",
		Description: "Sends messages to flows on other servers, or returns the answer to a call",
		Category:    "flow-control",
		Inputs:      []registry.Port{{ID: "input", Name: "Input", Description: "Message to send", Required: true}},
		Outputs:     []registry.Port{},
		// Many are under way at a time: the connection keeps them in order.
		Buffer: base.Buffer(func(base.Config) int { return 100 }),
		ConfigSchema: base.AddBuffer(registry.Schema{
			Properties: remotelink.AddProperties(map[string]registry.Property{
				"mode": {Type: "string", Default: ModeServer, Label: "Mode", Order: 3, Widget: registry.WidgetSelect, Options: []registry.Option{
					{Value: ModeServer, Label: "Send to one server"},
					{Value: ModeAll, Label: "Send to every other server with this link"},
					{Value: ModeReturn, Label: "Return to the remote link call"},
				}},
				"server": server,
				"link":   link,
			}, 6),
			Required: []string{"broker"},
		}, 8, false),
		Help: "**Sends messages to other servers** as if there was a wire to them. They leave the `remote link in` nodes there that have the same *Link*, over an MQTT broker that all of these servers reach.\n\n" +
			"**The server** is the one with this name or ID (`instance.name` in its configuration; the `instance` node has both); if several have the name, all of them get the message. `msg.remote` of a message that came over a link means the server it is from. The mode for every other server leaves out this one.\n\n" +
			"**Return** ends a path that a `remote link call` of another server called, and sends the message back to it. Choose the same broker and beginning of the topics as in the `remote link in` node at the start of the path.\n\n" +
			"The whole message is sent, except `msg.req`, `msg.res` and properties that begin with `_`. From QoS 1 the node is through when the broker has the message; nobody says whether a server took it. A `complete` node tells you when that is.\n\n" +
			"**Outages.** Without a connection the node waits up to ten seconds and then reports an error. With the buffer on, messages wait on this server until the broker is back. For servers that are away the broker keeps them only if their connection is set up for it, see the help of `remote link in`.\n\n" +
			base.BufferHelp + remotelink.SecurityHelp,
		Icon: "log-out",
		Tags: []string{"flow-control", "link", "mqtt", "server", "instance"},
	})
	if err != nil {
		panic(err)
	}
}
