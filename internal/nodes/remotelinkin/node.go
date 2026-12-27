// Package remotelinkin provides the "remote link in" node: it receives
// messages that "remote link out" and "remote link call" nodes of other
// servers send over an MQTT broker (internal/nodes/remotelink).
package remotelinkin

import (
	"context"
	"fmt"
	"strings"
	"sync/atomic"

	"github.com/GrimbiXcode/Go-RED/internal/nodes/base"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/mqttbroker"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/mqttin"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/remotelink"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

const nodeType = "remote link in"

// Node is a "remote link in" node.
type Node struct {
	remotelink.Settings
	Link string
	base.Confirmation

	self   remotelink.Server
	source *mqttin.Source
	rt     *registry.NodeRuntime
	seen   remotelink.Seen
	warned atomic.Bool // of a server with the same ID
}

// Open implements registry.Opener.
func (n *Node) Open(rt *registry.NodeRuntime) error {
	n.rt, n.self = rt, remotelink.Self()
	n.source = &mqttin.Source{
		Name: nodeType, Broker: n.Broker, Filters: n.Mine(n.self, n.Link), QoS: n.QoS, Label: n.Link,
		Confirmation: n.Confirmation, Decode: n.decode,
	}
	n.source.Open(rt)
	return nil
}

// Start implements registry.Starter.
func (n *Node) Start(ctx context.Context, out registry.Output) error { return n.source.Run(ctx, out) }

func (n *Node) decode(m *mqttbroker.Message) (registry.Msg, base.Receipt, error) {
	e, msg, err := remotelink.Open(m.Payload, n.Link)
	if err != nil {
		return registry.Msg{"topic": m.Topic, "payload": base.TextOrBuffer(m.Payload)}, nil, err
	}
	if m.Topic == n.All(n.Link) {
		own, twin := e.Own(n.self)
		if own {
			m.Ack()
			return nil, nil, nil
		}
		if twin && !n.warned.Swap(true) {
			n.rt.Warn(fmt.Sprintf("remote link in: another server has the ID of this one (%s). Was its data directory copied? Then delete instance.json there", e.From.ID))
		}
	}
	receipt := n.seen.First(e.ID, m)
	if receipt == nil {
		return nil, nil, nil
	}
	if err := e.Late(); err != nil {
		receipt.Ack()
		return msg, nil, err
	}
	e.Note(msg)
	trace := registry.Traceparent(msg)
	delete(msg, registry.KeyTrace)
	registry.NoteRemoteTrace(msg, trace)
	return msg, receipt, nil
}

// SetConfig implements registry.Node.
func (n *Node) SetConfig(config map[string]any) error {
	c := base.Config(config)
	var err error
	if n.Settings, err = remotelink.ReadSettings(c); err != nil {
		return fmt.Errorf("remote link in: %w", err)
	}
	n.Link = strings.TrimSpace(c.String("link", ""))
	if err := remotelink.CheckLink(n.Link); err != nil {
		return fmt.Errorf("remote link in: %w", err)
	}
	n.Confirmation = base.ReadConfirmation(c, base.ConfirmTaken)
	if err := n.Confirmation.Validate(); err != nil {
		return fmt.Errorf("remote link in: %w", err)
	}
	return nil
}

func init() {
	err := registry.GetGlobalRegistry().RegisterFactory(nodeType, func() registry.Node { return &Node{} }, registry.NodeMetadata{
		ID:          nodeType,
		Type:        nodeType,
		Name:        "Remote Link In",
		Description: "Receives messages from flows on other servers",
		Category:    "flow-control",
		Inputs:      []registry.Port{},
		Outputs:     []registry.Port{{ID: "output", Name: "Output", Description: "One message per message sent", Required: true}},
		ConfigSchema: registry.Schema{
			Properties: base.AddConfirmation(remotelink.AddProperties(map[string]registry.Property{"link": remotelink.LinkProperty(2)}, 3), 5, base.ConfirmTaken, mqttin.ConfirmHelp),
			Required:   []string{"broker", "link"},
		},
		Help: "**Receives messages from other servers** as if there was a wire to them. They come from `remote link out` and `remote link call` nodes with the same *Link*, over an MQTT broker that all of these servers reach.\n\n" +
			"A message arrives as it was sent, also with buffers and times. `msg.remote` says where it is from: `name` and `id` of the server, `link`, and `at`, the time (in ms) at which it came to the sending node. `msg.req`, `msg.res` and properties that begin with `_` stay on the server they are from.\n\n" +
			"**Answer a call.** The path behind this node ends in a `remote link out` node in *return* mode; the message must still have `msg._remoteCall`. A call that is too old because the caller has given up is an error here and does not run.\n\n" +
			"**No message lost while this server is away.** At the broker node, turn *Clean session* off and enter a *Client ID* of its own for every server. Then the broker keeps the messages. Choose here when a message is acknowledged: with a `queue` as the next node, when *the next node has finished*. A message that is sent again is recognized and passed on once, but after a crash or a deploy one can come twice.\n\n" +
			remotelink.SecurityHelp,
		Icon: "log-in",
		Tags: []string{"flow-control", "link", "mqtt", "server", "instance"},
	})
	if err != nil {
		panic(err)
	}
}
