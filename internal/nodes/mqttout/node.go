// Package mqttout provides the "mqtt out" node implementation - publishes
// msg.payload to a topic on a shared mqtt-broker config node
// (internal/nodes/mqttbroker).
package mqttout

import (
	"context"
	"encoding/json"
	"fmt"
	"math"

	"github.com/GrimbiXcode/Go-RED/internal/nodes/base"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/mqttbroker"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

// Node holds an MQTT-out node's configuration.
type Node struct {
	// Broker is the mqtt-broker config node's ID.
	Broker string
	// Topic overrides msg.topic when non-empty.
	Topic  string
	QoS    byte
	Retain bool
}

// Receive implements registry.InputNode: it publishes msg.payload
// (converted to bytes: passed through as-is for a string/[]byte,
// JSON-encoded otherwise) to Topic (or msg.topic if Topic is unset) via the
// shared broker connection, then sends msg on unchanged.
func (n *Node) Receive(ctx context.Context, msg registry.Msg, out registry.Output) error {
	rt, ok := registry.RuntimeFromContext(ctx)
	if !ok {
		return fmt.Errorf("mqtt out: no runtime available")
	}
	exec, ok := rt.GetNode(n.Broker)
	if !ok {
		return fmt.Errorf("mqtt out: broker config node %q not found", n.Broker)
	}
	broker, ok := exec.(mqttbroker.Broker)
	if !ok {
		return fmt.Errorf("mqtt out: node %q is not an mqtt-broker", n.Broker)
	}

	topic := n.Topic
	if topic == "" {
		if t, ok := msg["topic"].(string); ok {
			topic = t
		}
	}
	if topic == "" {
		return fmt.Errorf("mqtt out: no topic configured and msg.topic is empty")
	}

	payload, err := toPayloadBytes(msg["payload"])
	if err != nil {
		return fmt.Errorf("mqtt out: %w", err)
	}

	p := mqttbroker.Publication{Topic: topic, Payload: payload, QoS: n.QoS, Retain: n.Retain}
	if p.Properties, err = properties(msg); err != nil {
		return fmt.Errorf("mqtt out: %w", err)
	}
	// Once a message is on its way the next one can follow.
	if err := broker.Publish(ctx, p, func() { registry.AllowNext(ctx) }); err != nil {
		return fmt.Errorf("mqtt out: publish to %q: %w", topic, err)
	}

	out.Send(0, msg)
	return nil
}

// properties are those of MQTT 5 that msg has.
func properties(msg registry.Msg) (*mqttbroker.Properties, error) {
	p, found := &mqttbroker.Properties{}, false
	for key, to := range map[string]*string{"contentType": &p.ContentType, "responseTopic": &p.ResponseTopic} {
		if v, ok := msg[key].(string); ok && v != "" {
			*to, found = v, true
		}
	}
	if v, ok := msg["correlationData"]; ok && v != nil {
		data, err := toPayloadBytes(v)
		if err != nil {
			return nil, fmt.Errorf("msg.correlationData: %w", err)
		}
		p.CorrelationData, found = data, true
	}
	if v, ok := msg["messageExpiryInterval"]; ok && v != nil {
		seconds, ok := base.ToReading(v)
		if !ok || seconds < 0 || seconds > math.MaxUint32 {
			return nil, fmt.Errorf("msg.messageExpiryInterval must be a number of seconds")
		}
		expiry := uint32(seconds)
		p.Expiry, found = &expiry, true
	}
	if v, ok := msg["userProperties"].(map[string]any); ok && len(v) > 0 {
		p.User, found = mqttbroker.UserProperties(v), true
	}
	if !found {
		return nil, nil
	}
	return p, nil
}

func toPayloadBytes(payload interface{}) ([]byte, error) {
	switch v := payload.(type) {
	case []byte:
		return v, nil
	case string:
		return []byte(v), nil
	case nil:
		return []byte{}, nil
	case bool, float64:
		return []byte(fmt.Sprint(v)), nil
	default:
		encoded, err := json.Marshal(v)
		if err != nil {
			return nil, fmt.Errorf("payload cannot be encoded: %w", err)
		}
		return encoded, nil
	}
}

// Validate checks the configuration; SetConfig calls it.
func (n *Node) Validate() error {
	if n.Broker == "" {
		return fmt.Errorf("mqtt out: broker is required")
	}
	if n.QoS > 2 {
		return fmt.Errorf("mqtt out: qos must be 0, 1, or 2")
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
	if v, ok := config["retain"].(bool); ok {
		n.Retain = v
	}
	return n.Validate()
}

func init() {
	reg := registry.GetGlobalRegistry()
	err := reg.RegisterFactory("mqtt out", func() registry.Node {
		return &Node{}
	}, registry.NodeMetadata{
		ID:          "mqtt out",
		Type:        "mqtt out",
		Name:        "MQTT out",
		Description: "Publishes msg.payload to a topic of an MQTT broker",
		Category:    "network",
		Inputs: []registry.Port{
			{ID: "input", Name: "Input", Description: "Message to publish", Required: true},
		},
		Outputs: []registry.Port{
			{ID: "output", Name: "Output", Description: "Message after a successful publish", Required: true},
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
					Placeholder: "msg.topic",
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
				"retain": {
					Type:    "boolean",
					Default: false,
					Label:   "Retain",
					Order:   4,
					Widget:  "boolean",
				},
			},
			Required: []string{"broker"},
		},
		Help: "**Publishes `msg.payload`** to an MQTT topic on the selected broker. Leave the topic empty to use `msg.topic`. The message is passed on when it was sent; from QoS 1 that means when the broker has confirmed it.\n\nWithout a connection the node waits up to ten seconds for it and then reports an error: the message was not sent. To keep messages until the broker is back, put a `queue` node in front.\n\n*Retain* makes the broker keep the message for later subscribers.\n\nIf the broker node uses MQTT 5, these are sent along: `msg.responseTopic`, `msg.correlationData`, `msg.contentType`, `msg.messageExpiryInterval` (seconds, then the broker drops the message) and `msg.userProperties` (an object with texts).",
		Icon: "radio",
		Tags: []string{"network", "mqtt", "publish"},
	})
	if err != nil {
		panic(err)
	}
}
