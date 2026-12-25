// Package mqttin provides the "mqtt in" node implementation - subscribes
// to a topic on a shared mqtt-broker config node (internal/nodes/mqttbroker)
// and sends one message per received publish. It is a source node
// (registry.Starter only) without an input port.
package mqttin

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/GrimbiXcode/Go-RED/internal/hostguard"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/base"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/mqttbroker"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

// Values of Node.Confirm.
const (
	ConfirmTaken = "taken"
	ConfirmNext  = "next"
	ConfirmNodes = "nodes"
)

// Node holds an MQTT-in node's configuration.
type Node struct {
	// Broker is the mqtt-broker config node's ID.
	Broker string
	Topic  string
	QoS    byte
	// Datatype is what the payload becomes, see base.DecodeData.
	Datatype string
	// Confirm is when a message is acknowledged to the broker; Nodes and
	// Timeout belong to ConfirmNodes.
	Confirm string
	Nodes   []string
	Timeout time.Duration

	tracker *tracker // nil with ConfirmTaken
}

// Open implements registry.Opener.
func (n *Node) Open(rt *registry.NodeRuntime) error {
	if n.Confirm == ConfirmNext || n.Confirm == ConfirmNodes {
		n.tracker = newTracker(n, rt)
	}
	return nil
}

// Start implements registry.Starter: it subscribes at the broker node and
// sends one message per received publish, until ctx is cancelled. Then the
// subscription ends, also if the connection stays up for other nodes.
func (n *Node) Start(ctx context.Context, out registry.Output) error {
	rt, ok := registry.RuntimeFromContext(ctx)
	if !ok {
		return fmt.Errorf("mqtt in: no runtime available")
	}
	exec, ok := rt.GetNode(n.Broker)
	if !ok {
		return fmt.Errorf("mqtt in: broker config node %q not found", n.Broker)
	}
	broker, ok := exec.(mqttbroker.Broker)
	if !ok {
		return fmt.Errorf("mqtt in: node %q is not an mqtt-broker", n.Broker)
	}

	// The callback must not wait: the connection may be shared with an
	// "mqtt out" of this flow. A message is acknowledged once the flow took
	// it or is through with it, so the broker holds back more (from QoS 1)
	// while the flow is full.
	inbox := base.NewInbox(rt)
	passed := make(chan struct{})
	go func() {
		defer close(passed)
		if n.tracker == nil {
			inbox.Run(ctx, out)
			return
		}
		inbox.Each(ctx, func(msg registry.Msg, r base.Receipt) { n.tracker.send(ctx, inbox, msg, r) })
	}()

	end := broker.Subscribe(mqttbroker.Subscription{
		Filter: n.Topic,
		QoS:    n.QoS,
		Message: func(msg *mqttbroker.Message) {
			if ctx.Err() != nil {
				inbox.Return(msg)
				return
			}
			out, err := n.decode(msg)
			if err != nil {
				rt.Error(fmt.Errorf("mqtt in: message on %q: %w", msg.Topic, err), out)
				msg.Ack()
				return
			}
			inbox.Put(out, msg)
		},
		Connected: func(connected bool) {
			switch {
			case ctx.Err() != nil:
			case connected:
				rt.Status(registry.Status{Fill: "green", Shape: "dot", Text: strings.TrimSpace("connected " + n.Topic)})
			default:
				rt.Status(registry.Status{Fill: "yellow", Shape: "dot", Text: "connecting"})
			}
		},
		Failed: func(err error) {
			if ctx.Err() == nil {
				status := registry.Status{Fill: "red", Shape: "ring", Text: "not subscribed"}
				switch {
				case errors.Is(err, hostguard.ErrTargetNotReleased):
					status = base.NotReleased
				case broker.Refused() != nil:
					status.Text = "cannot connect"
				}
				rt.Status(status)
				rt.Error(fmt.Errorf("mqtt in: subscribe to %q: %w", n.Topic, err), nil)
			}
		},
	})
	<-ctx.Done()
	end()
	<-passed
	if n.tracker != nil {
		n.tracker.end()
	}
	// Whoever put a message after the last look of the inbox is done, too.
	inbox.Each(ctx, nil)
	return nil
}

// decode makes a message for the flow. On an error it has the payload as it
// came.
func (n *Node) decode(msg *mqttbroker.Message) (registry.Msg, error) {
	out := registry.Msg{"topic": msg.Topic, "qos": float64(msg.QoS), "retain": msg.Retain}
	if p := msg.Properties; p != nil {
		if p.ContentType != "" {
			out["contentType"] = p.ContentType
		}
		if p.ResponseTopic != "" {
			out["responseTopic"] = p.ResponseTopic
		}
		if p.CorrelationData != nil {
			out["correlationData"] = p.CorrelationData
		}
		if p.Expiry != nil {
			out["messageExpiryInterval"] = float64(*p.Expiry)
		}
		if len(p.User) > 0 {
			out["userProperties"] = mqttbroker.UserObject(p.User)
		}
	}
	var err error
	if out["payload"], err = base.DecodeData(msg.Payload, n.Datatype); err != nil {
		out["payload"] = base.TextOrBuffer(msg.Payload)
	}
	return out, err
}

// Validate checks the configuration; SetConfig calls it.
func (n *Node) Validate() error {
	if n.Broker == "" {
		return fmt.Errorf("mqtt in: broker is required")
	}
	if n.Topic == "" {
		return fmt.Errorf("mqtt in: topic is required")
	}
	if n.QoS > 2 {
		return fmt.Errorf("mqtt in: qos must be 0, 1, or 2")
	}
	if n.Datatype != "" && !base.ValidDataType(n.Datatype) {
		return fmt.Errorf("mqtt in: unknown payload type %q", n.Datatype)
	}
	switch n.Confirm {
	case "", ConfirmTaken, ConfirmNext:
	case ConfirmNodes:
		if len(n.Nodes) == 0 {
			return fmt.Errorf("mqtt in: choose the node that confirms the messages")
		}
		if n.Timeout < time.Second {
			return fmt.Errorf("mqtt in: the wait for the confirmation must be a second at least")
		}
	default:
		return fmt.Errorf("mqtt in: unknown value %q for confirm", n.Confirm)
	}
	return nil
}

// SetConfig implements registry.Node.
func (n *Node) SetConfig(config map[string]any) error {
	if v, ok := config["broker"].(string); ok {
		n.Broker = v
	}
	if v, ok := config["topic"].(string); ok {
		n.Topic = v
	}
	if v, ok := config["qos"].(float64); ok {
		n.QoS = byte(v)
	}
	c := base.Config(config)
	n.Datatype = c.String("datatype", base.DataAuto)
	n.Confirm = c.String("confirm", ConfirmTaken)
	n.Nodes = c.StringSlice("nodes")
	n.Timeout = time.Duration(c.Int64("timeoutMs", 60000)) * time.Millisecond
	return n.Validate()
}

func init() {
	reg := registry.GetGlobalRegistry()
	err := reg.RegisterFactory("mqtt in", func() registry.Node {
		return &Node{}
	}, registry.NodeMetadata{
		ID:          "mqtt in",
		Type:        "mqtt in",
		Name:        "MQTT in",
		Description: "Subscribes to a topic of an MQTT broker",
		Category:    "network",
		Inputs:      []registry.Port{},
		Outputs: []registry.Port{
			{ID: "output", Name: "Output", Description: "One message per received publish", Required: true},
		},
		ConfigSchema: registry.Schema{
			Properties: map[string]registry.Property{
				"broker": {
					Type:      "string",
					Default:   "",
					Label:     "Broker",
					Order:     1,
					Widget:    "nodeSelect",
					NodeTypes: []string{"mqtt-broker"},
				},
				"topic": {
					Type:        "string",
					Default:     "",
					Label:       "Topic",
					Placeholder: "sensors/#",
					Order:       2,
					Widget:      "text",
				},
				"qos": {
					Type:    "number",
					Default: float64(0),
					Min:     base.FloatPtr(0),
					Max:     base.FloatPtr(2),
					Label:   "QoS (0–2)",
					Order:   3,
					Widget:  "number",
				},
				"datatype": base.DataTypeProperty(4),
				"confirm": {Type: "string", Default: ConfirmTaken, Label: "Acknowledge to the broker when", Order: 5, Widget: registry.WidgetSelect,
					Options: []registry.Option{
						{Value: ConfirmTaken, Label: "The flow has taken the message"},
						{Value: ConfirmNext, Label: "The next node has finished"},
						{Value: ConfirmNodes, Label: "A chosen node has finished"},
					}, Description: "From QoS 1. Until then the broker keeps it"},
				"nodes": {Type: "array", Default: []any{}, Label: "Nodes that confirm", Order: 6, Widget: registry.WidgetNodeSelect, Multiple: true,
					VisibleWhen: &registry.Condition{Property: "confirm", Values: []string{ConfirmNodes}}, Description: "One of them is enough"},
				"timeoutMs": {Type: "number", Default: 60000.0, Min: base.FloatPtr(1000), Label: "Wait at most", Order: 7, Widget: registry.WidgetDuration, Unit: "ms",
					VisibleWhen: &registry.Condition{Property: "confirm", Values: []string{ConfirmNodes}}, Description: "Then the message is acknowledged with an error"},
			},
			Required: []string{"broker", "topic"},
		},
		Help: "**Subscribes to an MQTT topic** on the selected broker. Each received message has `msg.payload` (the message body, as text or as a buffer if it is none; or parsed, see *Payload*) and `msg.topic`. Wildcards `+` and `#` are allowed.\n\n" +
			"**No message lost in a stop or a crash.** Use QoS 1 or 2, turn *Clean session* off at the broker, and have the message acknowledged when it is safe: with a `queue` as the next node, when *the next node has finished*, because then the message is on disk; otherwise when the node that does the work has finished. The message must reach that node with `msg._mqtt`. What was not acknowledged the broker sends again, so a message can come twice.\n\n" +
			"A message on which a node fails is acknowledged, too; `catch` nodes and the failed messages of the flow have it. Brokers send only a few messages before the first is acknowledged, Mosquitto 20, so a slow flow gets them more slowly.\n\n" +
			"With MQTT 5 a message can also have `msg.responseTopic`, `msg.correlationData`, `msg.contentType`, `msg.messageExpiryInterval` (seconds) and `msg.userProperties`.",
		Icon: "radio-tower",
		Tags: []string{"network", "mqtt", "subscribe"},
	})
	if err != nil {
		panic(err)
	}
}
