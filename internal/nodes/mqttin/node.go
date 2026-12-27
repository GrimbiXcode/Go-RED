// Package mqttin provides the "mqtt in" node implementation - subscribes
// to a topic on a shared mqtt-broker config node (internal/nodes/mqttbroker)
// and sends one message per received publish. It is a source node
// (registry.Starter only) without an input port.
package mqttin

import (
	"context"
	"fmt"

	"github.com/GrimbiXcode/Go-RED/internal/nodes/base"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/mqttbroker"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

// Node holds an MQTT-in node's configuration.
type Node struct {
	// Broker is the mqtt-broker config node's ID.
	Broker string
	Topic  string
	QoS    byte
	// Datatype is what the payload becomes, see base.DecodeData.
	Datatype string
	base.Confirmation

	source *Source
}

// Open implements registry.Opener.
func (n *Node) Open(rt *registry.NodeRuntime) error {
	n.source = n.newSource()
	n.source.Open(rt)
	return nil
}

func (n *Node) newSource() *Source {
	return &Source{
		Name: "mqtt in", Broker: n.Broker, Filters: []string{n.Topic}, QoS: n.QoS, Label: n.Topic,
		Confirmation: n.Confirmation,
		Decode: func(msg *mqttbroker.Message) (registry.Msg, base.Receipt, error) {
			out, err := n.decode(msg)
			return out, msg, err
		},
	}
}

// Start implements registry.Starter: it sends one message per received
// publish until ctx is cancelled.
func (n *Node) Start(ctx context.Context, out registry.Output) error {
	if n.source == nil {
		n.source = n.newSource()
	}
	return n.source.Run(ctx, out)
}

// traceProperty is the user property that tells the step of a trace the message
// comes from.
const traceProperty = "traceparent"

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
			for _, u := range p.User {
				if u.Name == traceProperty {
					registry.NoteRemoteTrace(out, u.Value)
				}
			}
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
	if err := n.Confirmation.Validate(); err != nil {
		return fmt.Errorf("mqtt in: %w", err)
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
	n.Confirmation = base.ReadConfirmation(c, base.ConfirmTaken)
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
			Properties: base.AddConfirmation(map[string]registry.Property{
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
			}, 5, base.ConfirmTaken, ConfirmHelp),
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
