package mqttbroker

import (
	"fmt"
	"math"
	"strconv"
	"time"

	"github.com/GrimbiXcode/Go-RED/internal/nodes/base"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

// Values of Node.Version.
const (
	Version3 = "3.1.1"
	Version5 = "5"
)

// Keys of Node.Announcements and the beginnings of their settings.
const (
	whenConnected = "birth"
	whenClosed    = "close"
	whenLost      = "will"
)

const defaultSessionExpiry = 7 * 24 * 3600

var defaultPayloads = map[string]string{whenConnected: "online", whenClosed: "offline", whenLost: "lost"}

// announcement is a message about the connection itself, nil if there is
// none to send.
func (n *Node) announcement(when string) *Publication {
	p, ok := n.Announcements[when]
	if !ok {
		return nil
	}
	return &p
}

// SetConfig implements registry.Node: it decodes and validates the
// configuration.
func (n *Node) SetConfig(config map[string]any) error {
	c := base.Config(config)
	n.URL = c.String("url", "")
	n.Version = c.String("protocolVersion", Version3)
	n.ClientID = c.String("clientId", "")
	n.Username = c.String("username", "")
	n.Password = c.String("password", "")
	n.CleanSession = c.Bool("cleanSession", true)
	n.SessionExpiry = uint32(min(max(c.Int64("sessionExpirySec", defaultSessionExpiry), 0), math.MaxUint32))
	n.KeepAliveSec = c.Int("keepAliveSec", 60)
	n.UseTLS = c.Bool("useTLS", false)
	n.InsecureSkipVerify = c.Bool("insecureSkipVerify", false)
	n.TLS = c.String("tls", "")
	n.Announcements = map[string]Publication{}
	for when, payload := range defaultPayloads {
		if topic := c.String(when+"Topic", ""); topic != "" {
			n.Announcements[when] = Publication{Topic: topic, Payload: []byte(c.String(when+"Payload", payload)),
				QoS: byte(min(max(c.Int(when+"Qos", 0), 0), 3)), Retain: c.Bool(when+"Retain", true)}
		}
	}
	if err := n.Validate(); err != nil {
		return err
	}
	if n.ClientID == "" {
		n.ClientID = "go-red-" + strconv.FormatInt(time.Now().UnixNano(), 36)
		n.unnamed, n.CleanSession = !n.CleanSession, true
	}
	n.prepare()
	return nil
}

func init() {
	properties := map[string]registry.Property{
		"url": {Type: "string", Default: "", Label: "URL", Placeholder: "tcp://broker.example:1883", Group: "Connection", Order: 1, Widget: "text"},
		"protocolVersion": {Type: "string", Default: Version3, Label: "MQTT version", Group: "Connection", Order: 2, Widget: registry.WidgetSelect,
			Options: []registry.Option{{Value: Version3, Label: "3.1.1"}, {Value: Version5, Label: "5"}}},
		"clientId":     {Type: "string", Default: "", Label: "Client ID", Placeholder: "auto", Group: "Connection", Order: 3, Widget: "text"},
		"keepAliveSec": {Type: "number", Default: 60.0, Min: base.FloatPtr(1), Label: "Keep-alive", Group: "Connection", Order: 4, Widget: registry.WidgetDuration, Unit: "s"},
		"cleanSession": {Type: "boolean", Default: true, Label: "Clean session", Group: "Connection", Order: 5, Widget: "boolean",
			Description: "Off: the broker keeps messages meanwhile, see Help"},
		"sessionExpirySec": {Type: "number", Default: float64(defaultSessionExpiry), Min: base.FloatPtr(0), Max: base.FloatPtr(math.MaxUint32), Label: "Keep the session for", Group: "Connection", Order: 6,
			Widget: registry.WidgetDuration, Unit: "s", Description: "After the connection ends, if Clean session is off",
			VisibleWhen: &registry.Condition{Property: "protocolVersion", Values: []string{Version5}}},
		"username": {Type: "string", Default: "", Label: "Username", Group: "Security", Order: 7, Widget: "text"},
		"password": {Type: "string", Default: "", Label: "Password", Group: "Security", Order: 8, Widget: "credential"},
		"useTLS":   {Type: "boolean", Default: false, Label: "Use TLS", Group: "Security", Order: 9, Widget: "boolean"},
		"tls": {Type: "string", Default: "", Label: "TLS configuration", Group: "Security", Order: 10, Widget: "nodeSelect", NodeTypes: []string{"tls-config"},
			Description: "Own CA or a client certificate; decides on the check",
			VisibleWhen: &registry.Condition{Property: "useTLS", Values: []string{"true"}}},
		"insecureSkipVerify": {Type: "boolean", Default: false, Label: "Accept any certificate (insecure)", Group: "Security", Order: 11, Widget: "boolean",
			VisibleWhen: &registry.Condition{Property: "useTLS", Values: []string{"true"}}},
	}
	order := 12
	for _, a := range []struct{ when, group string }{
		{whenConnected, "Message when connected"},
		{whenClosed, "Message before disconnecting"},
		{whenLost, "Message when the connection is lost"},
	} {
		add := func(name string, p registry.Property) {
			p.Group, p.Order = a.group, order
			properties[a.when+name] = p
			order++
		}
		add("Topic", registry.Property{Type: "string", Default: "", Label: "Topic", Placeholder: "plant/line1/state", Widget: "text", Description: "Empty: no message"})
		add("Payload", registry.Property{Type: "string", Default: defaultPayloads[a.when], Label: "Payload", Widget: "text"})
		add("Qos", registry.Property{Type: "number", Default: 0.0, Min: base.FloatPtr(0), Max: base.FloatPtr(2), Label: "QoS (0–2)", Widget: "number"})
		add("Retain", registry.Property{Type: "boolean", Default: true, Label: "Retain", Widget: "boolean"})
	}
	err := registry.GetGlobalRegistry().RegisterFactory("mqtt-broker", func() registry.Node { return &Node{} }, registry.NodeMetadata{
		ID:           "mqtt-broker",
		Type:         "mqtt-broker",
		Name:         "MQTT Broker",
		Description:  "Connection to an MQTT broker, shared by MQTT nodes",
		Category:     "config",
		Inputs:       []registry.Port{},
		Outputs:      []registry.Port{},
		ConfigSchema: registry.Schema{Properties: properties, Required: []string{"url"}},
		Help: "**Connection to an MQTT broker**, shared by every `mqtt in` and `mqtt out` node that references it, also of several flows. It is opened at deploy and reconnects on its own.\n\n" +
			"*Use TLS* encrypts the connection, whatever the URL begins with; the port must be the one for TLS, usually 8883. For a broker with a certificate of your own CA, or one that asks for a client certificate, choose a *TLS configuration*. Its files are read again for every connection. Accept any certificate only for tests.\n\n" +
			"If the certificates or the login do not fit, the nodes show it and the reason; the connection is tried again all the same.\n\n" +
			"**No messages lost while the server is away.** Turn *Clean session* off and enter a *Client ID* that no other client of the broker uses. The broker then keeps what arrives for the `mqtt in` nodes, if both the sender and the node use QoS 1 or 2, and sends it after the restart. How long and how much is up to the broker; with MQTT 5 you can say how long. A message can arrive twice then. If a flow stops while the connection stays open for others, its messages wait for half a minute.\n\n" +
			"**Tell others whether the server is there.** The broker sends the message *when the connection is lost* on behalf of the server when it is gone without a word. Give all three messages the same topic and *Retain*, and the topic always has the current state.\n\n" +
			"**MQTT 5** adds properties to messages, such as `msg.responseTopic` and `msg.userProperties`, and reasons when the broker refuses something. The broker must know it.\n\n" + base.NetworkHelp,
		Icon: "server",
		Tags: []string{"config", "mqtt", "broker"},
	})
	if err != nil {
		panic(fmt.Errorf("mqtt-broker: %w", err))
	}
}
