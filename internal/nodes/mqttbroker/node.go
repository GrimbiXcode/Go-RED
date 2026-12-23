// Package mqttbroker provides the "mqtt-broker" config node - a single
// shared paho.mqtt.golang connection, referenced by ID from mqtt in/mqtt
// out nodes rather than each opening its own connection (see
// docs/NODE_PALETTE_PLAN.md, Phase 6's config-node concept).
//
// SetConfig creates the client, Open connects it. Both happen before the
// Start of any node, so that "mqtt in" and "mqtt out" find the client. It
// keeps trying to connect in the background; a broker that is not there does
// not fail the deploy. Nodes subscribe through the config node, which shares
// the subscriptions among them (subscriptions.go).
package mqttbroker

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/GrimbiXcode/Go-RED/internal/nodes/base"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
	mqtt "github.com/eclipse/paho.mqtt.golang"
)

// Broker is implemented by mqtt-broker nodes (this package's Node),
// exposing the shared client to mqtt in/mqtt out.
type Broker interface {
	// Client returns the shared paho client, for publishing. Callers should
	// not change its options and never subscribe on it.
	Client() mqtt.Client
	// Reserve waits until another message may be published with qos; call the
	// returned function once the broker has confirmed it.
	Reserve(ctx context.Context, qos byte) (release func(), err error)
	// Ready waits for a connection, but not longer than an outage lasts
	// maxOutage. Without one nothing may be published: the client library
	// reports messages with QoS 0 as sent although they are lost, and sends
	// the others later, after their sender was told that they failed.
	Ready(ctx context.Context) error
	// Subscribe delivers messages until the returned function is called,
	// across reconnects.
	Subscribe(sub Subscription) (cancel func())
	// Refused is why there is no connection and will be none until somebody
	// changes something: flows may not connect to the broker, the two sides
	// do not agree on TLS, or the broker refuses the login. Otherwise nil.
	Refused() error
}

// maxUnconfirmed is how many messages with QoS 2 are under way at a time.
// Brokers limit them, Mosquitto to 20 unless configured otherwise, and stop
// answering when there are more; the client library does not hold back.
const maxUnconfirmed = 10

// maxOutage is how long Ready waits for a lost connection to come back,
// counted from the loss: later messages fail at once.
const maxOutage = 10 * time.Second

// ErrNotConnected is returned by Ready.
var ErrNotConnected = errors.New("not connected to the broker")

// Node holds an MQTT-broker node's configuration and shared client.
type Node struct {
	URL                string
	ClientID           string
	Username           string
	Password           string
	CleanSession       bool
	KeepAliveSec       int
	UseTLS             bool
	InsecureSkipVerify bool
	// TLS is the ID of a tls-config node, used with UseTLS. It decides about
	// the check of the certificate instead of InsecureSkipVerify.
	TLS string
	rt  *registry.NodeRuntime
	// unconfirmed has an entry for each message with QoS 2 under way.
	unconfirmed chan struct{}

	mu     sync.Mutex
	client mqtt.Client
	// down is since when there is no connection.
	down time.Time
	subs subscriptions
}

// Ready implements Broker.
func (n *Node) Ready(ctx context.Context) error {
	for {
		n.mu.Lock()
		client, down := n.client, n.down
		n.mu.Unlock()
		if err := n.Refused(); err != nil {
			return err
		}
		if client != nil && client.IsConnectionOpen() {
			return nil
		}
		if client == nil || time.Since(down) > maxOutage {
			return ErrNotConnected
		}
		select {
		case <-time.After(20 * time.Millisecond):
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

func (n *Node) lost(mqtt.Client, error) {
	n.mu.Lock()
	n.down = time.Now()
	n.mu.Unlock()
	n.subs.lost()
}

// Reserve implements Broker.
func (n *Node) Reserve(ctx context.Context, qos byte) (release func(), err error) {
	if qos < 2 {
		return func() {}, nil
	}
	select {
	case n.unconfirmed <- struct{}{}:
		return func() { <-n.unconfirmed }, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// Client implements Broker.
func (n *Node) Client() mqtt.Client {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.client
}

// Subscribe implements Broker.
func (n *Node) Subscribe(sub Subscription) (cancel func()) { return n.subs.add(sub) }

// Refused implements Broker.
func (n *Node) Refused() error { return n.subs.refusal() }

// newClient creates the client from the configuration; Open connects it.
func (n *Node) newClient() {
	n.unconfirmed = make(chan struct{}, maxUnconfirmed)
	opts := mqtt.NewClientOptions()
	opts.AddBroker(n.URL)
	opts.SetClientID(n.ClientID)
	if n.Username != "" {
		opts.SetUsername(n.Username)
		opts.SetPassword(n.Password)
	}
	opts.SetCleanSession(n.CleanSession)
	keepAlive := n.KeepAliveSec
	if keepAlive <= 0 {
		keepAlive = 60
	}
	opts.SetKeepAlive(time.Duration(keepAlive) * time.Second)
	opts.SetAutoReconnect(true)
	opts.SetConnectRetry(true)
	opts.SetConnectRetryInterval(5 * time.Second)
	opts.SetCustomOpenConnectionFn(n.open)
	opts.SetAutoAckDisabled(true) // "mqtt in" acknowledges what its flow took
	opts.SetDefaultPublishHandler(n.subs.dispatch)
	opts.SetOnConnectHandler(n.subs.connected)
	opts.SetConnectionLostHandler(n.lost)
	opts.SetConnectionNotificationHandler(n.notify)

	n.mu.Lock()
	n.client, n.down = mqtt.NewClient(opts), time.Now()
	n.mu.Unlock()
}

// Open implements registry.Opener: it starts to connect in the background.
// This is not done in SetConfig, because a deploy that replaces the node
// configures the new one while the old one is still connected, and a broker
// allows each client ID once.
func (n *Node) Open(rt *registry.NodeRuntime) error {
	n.rt = rt
	n.Client().Connect()
	return nil
}

// Close disconnects the shared client, waiting up to 250ms for in-flight
// work to complete.
func (n *Node) Close() error {
	n.mu.Lock()
	client := n.client
	n.mu.Unlock()
	if client != nil {
		client.Disconnect(250)
	}
	return nil
}

// Validate checks the configuration; SetConfig calls it.
func (n *Node) Validate() error {
	if n.URL == "" {
		return fmt.Errorf("mqtt-broker: url is required")
	}
	return nil
}

// SetConfig implements registry.Node: it decodes and validates the
// configuration.
func (n *Node) SetConfig(config map[string]any) error {
	if v, ok := config["url"].(string); ok {
		n.URL = v
	}
	if v, ok := config["clientId"].(string); ok {
		n.ClientID = v
	}
	if v, ok := config["username"].(string); ok {
		n.Username = v
	}
	if v, ok := config["password"].(string); ok {
		n.Password = v
	}
	n.CleanSession = true
	if v, ok := config["cleanSession"].(bool); ok {
		n.CleanSession = v
	}
	if v, ok := config["keepAliveSec"].(float64); ok {
		n.KeepAliveSec = int(v)
	}
	if v, ok := config["useTLS"].(bool); ok {
		n.UseTLS = v
	}
	if v, ok := config["insecureSkipVerify"].(bool); ok {
		n.InsecureSkipVerify = v
	}
	n.TLS, _ = config["tls"].(string)
	if err := n.Validate(); err != nil {
		return err
	}
	n.newClient()
	return nil
}

func init() {
	reg := registry.GetGlobalRegistry()
	err := reg.RegisterFactory("mqtt-broker", func() registry.Node {
		return &Node{ClientID: fmt.Sprintf("go-red-%d", time.Now().UnixNano())}
	}, registry.NodeMetadata{
		ID:          "mqtt-broker",
		Type:        "mqtt-broker",
		Name:        "MQTT Broker",
		Description: "Connection to an MQTT broker, shared by MQTT nodes",
		Category:    "config",
		Inputs:      []registry.Port{},
		Outputs:     []registry.Port{},
		ConfigSchema: registry.Schema{
			Properties: map[string]registry.Property{
				"url": {
					Type:        "string",
					Default:     "",
					Label:       "URL",
					Placeholder: "tcp://broker.example:1883",
					Group:       "Connection",
					Order:       1,
					Widget:      "text",
				},
				"clientId": {
					Type:        "string",
					Default:     "",
					Label:       "Client ID",
					Placeholder: "auto",
					Group:       "Connection",
					Order:       2,
					Widget:      "text",
				},
				"keepAliveSec": {
					Type:    "number",
					Default: float64(60),
					Min:     base.FloatPtr(1),
					Label:   "Keep-alive",
					Group:   "Connection",
					Order:   3,
					Widget:  "duration",
					Unit:    "s",
				},
				"cleanSession": {
					Type:    "boolean",
					Default: true,
					Label:   "Clean session",
					Group:   "Connection",
					Order:   4,
					Widget:  "boolean",
				},
				"username": {
					Type:    "string",
					Default: "",
					Label:   "Username",
					Group:   "Security",
					Order:   5,
					Widget:  "text",
				},
				"password": {
					Type:    "string",
					Default: "",
					Label:   "Password",
					Group:   "Security",
					Order:   6,
					Widget:  "credential",
				},
				"useTLS": {
					Type:    "boolean",
					Default: false,
					Label:   "Use TLS",
					Group:   "Security",
					Order:   7,
					Widget:  "boolean",
				},
				"tls": {
					Type:        "string",
					Default:     "",
					Label:       "TLS configuration",
					Group:       "Security",
					Order:       8,
					Widget:      "nodeSelect",
					NodeTypes:   []string{"tls-config"},
					Description: "Own CA or a client certificate; decides on the check",
					VisibleWhen: &registry.Condition{Property: "useTLS", Values: []string{"true"}},
				},
				"insecureSkipVerify": {
					Type:        "boolean",
					Default:     false,
					Label:       "Accept any certificate (insecure)",
					Group:       "Security",
					Order:       9,
					Widget:      "boolean",
					VisibleWhen: &registry.Condition{Property: "useTLS", Values: []string{"true"}},
				},
			},
			Required: []string{"url"},
		},
		Help: "**Connection to an MQTT broker**, shared by every `mqtt in` and `mqtt out` node that references it, also of several flows. It is opened at deploy and reconnects on its own.\n\n*Use TLS* encrypts the connection, whatever the URL begins with; the port must be the one for TLS, usually 8883. For a broker with a certificate of your own CA, or one that asks for a client certificate, choose a *TLS configuration*. Its files are read again for every connection.\n\nIf the certificates or the login do not fit, the nodes show it and the reason; the connection is tried again all the same. Accept any certificate only for tests. A client ID is made up when none is given; *Clean session* off lets the broker keep subscriptions and missed messages for it.\n\n" + base.NetworkHelp,
		Icon: "server",
		Tags: []string{"config", "mqtt", "broker"},
	})
	if err != nil {
		panic(err)
	}
}
