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

	"github.com/GrimbiXcode/Go-RED/internal/hostguard"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/base"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/mqttbroker"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
	mqtt "github.com/eclipse/paho.mqtt.golang"
)

// Node holds an MQTT-in node's configuration.
type Node struct {
	// Broker is the mqtt-broker config node's ID.
	Broker string
	Topic  string
	QoS    byte
	// Datatype is what the payload becomes, see base.DecodeData.
	Datatype string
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
	// it, so the broker holds back more (from QoS 1) while the flow is full.
	inbox := base.NewInbox(rt)
	go inbox.Run(ctx, out)

	defer broker.Subscribe(mqttbroker.Subscription{
		Filter: n.Topic,
		QoS:    n.QoS,
		Message: func(msg mqtt.Message) {
			if ctx.Err() != nil {
				msg.Ack()
				return
			}
			out := registry.Msg{
				"topic":  msg.Topic(),
				"qos":    float64(msg.Qos()),
				"retain": msg.Retained(),
			}
			var err error
			if out["payload"], err = base.DecodeData(msg.Payload(), n.Datatype); err != nil {
				out["payload"] = base.TextOrBuffer(msg.Payload())
				rt.Error(fmt.Errorf("mqtt in: message on %q: %w", msg.Topic(), err), out)
				msg.Ack()
				return
			}
			inbox.Put(out, msg.Ack)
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
	})()
	<-ctx.Done()
	return nil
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
	n.Datatype = base.Config(config).String("datatype", base.DataAuto)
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
			},
			Required: []string{"broker", "topic"},
		},
		Help: "**Subscribes to an MQTT topic** on the selected broker. Each received message has `msg.payload` (the message body, as text or as a buffer if it is none; or parsed, see *Payload*) and `msg.topic`. Wildcards `+` and `#` are allowed.",
		Icon: "radio-tower",
		Tags: []string{"network", "mqtt", "subscribe"},
	})
	if err != nil {
		panic(err)
	}
}
