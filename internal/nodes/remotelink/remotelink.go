// Package remotelink is what the nodes "remote link in", "remote link out"
// and "remote link call" share: the topics on the MQTT broker and the form
// that messages between servers have there (docs/PROTOCOL.md, "Links between
// servers").
package remotelink

import (
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/GrimbiXcode/Go-RED/internal/instance"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/base"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/mqttbroker"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
	"github.com/GrimbiXcode/Go-RED/internal/typedvalue"
)

// DefaultPrefix is what the topics start with.
const DefaultPrefix = "gored/link"

// Server is one end of a link.
type Server struct {
	ID   string `json:"id"`
	Name string `json:"name,omitempty"`
}

func (s Server) String() string {
	if s.Name != "" {
		return s.Name
	}
	return s.ID
}

var (
	// run tells this process from others, also from those of a server whose
	// data directory was copied with its ID.
	run     = uuid.NewString()
	started = time.Now()
)

// Self is this server.
func Self() Server {
	id := instance.Current()
	if id.ID == "" {
		return Server{ID: run, Name: id.Name}
	}
	return Server{ID: id.ID, Name: id.Name}
}

// Topics are the topics of links.
type Topics struct{ Prefix string }

// All is the topic for every server that has the link.
func (t Topics) All(link string) string { return t.Prefix + "/all/" + level(link) }

// To is the topic for the server with this name or ID.
func (t Topics) To(server, link string) string {
	return t.Prefix + "/to/" + level(server) + "/" + level(link)
}

// Answer is the topic for the answers to a "remote link call" node.
func (t Topics) Answer(server, flow, node string) string {
	return t.Prefix + "/answer/" + level(server) + "/" + level(flow) + "/" + level(node)
}

// Mine are the topics of a link on server self.
func (t Topics) Mine(self Server, link string) []string {
	list := []string{t.All(link), t.To(self.ID, link)}
	if self.Name != "" && self.Name != self.ID {
		list = append(list, t.To(self.Name, link))
	}
	return list
}

// level writes text so that it is one level of a topic.
var level = strings.NewReplacer("%", "%25", "/", "%2F", "+", "%2B", "#", "%23").Replace

// Settings are those that all three nodes have.
type Settings struct {
	Broker string // ID of the mqtt-broker node
	Topics
	QoS byte
}

// ReadSettings reads and checks them.
func ReadSettings(c base.Config) (Settings, error) {
	s := Settings{Broker: c.String("broker", ""), Topics: Topics{strings.Trim(strings.TrimSpace(c.String("prefix", DefaultPrefix)), "/")}}
	if s.Prefix == "" {
		s.Prefix = DefaultPrefix
	}
	if s.Broker == "" {
		return s, errors.New("broker is required")
	}
	if strings.ContainsAny(s.Prefix, "+#\x00") || strings.HasPrefix(s.Prefix, "$") {
		return s, fmt.Errorf("%q cannot be the beginning of the topics: it must not have + or # nor start with $", s.Prefix)
	}
	qos := c.Int("qos", 1)
	if qos < 0 || qos > 2 {
		return s, errors.New("qos must be 0, 1, or 2")
	}
	s.QoS = byte(qos)
	return s, nil
}

// CheckLink checks the name of a link.
func CheckLink(link string) error {
	if link == "" {
		return errors.New("the name of the link is required")
	}
	return checkText("the name of the link", link)
}

func checkText(what, s string) error {
	if len(s) > 200 || strings.ContainsFunc(s, func(r rune) bool { return r < ' ' }) {
		return fmt.Errorf("%s must be a single line of at most 200 bytes", what)
	}
	return nil
}

// ReadServer reads the setting that ServerProperty describes.
func ReadServer(raw any) (typedvalue.Value, error) {
	v := base.ParseValue(raw)
	if v.Type == "" {
		v.Type = typedvalue.TypeString
	}
	if v.Type == typedvalue.TypeString {
		if _, err := ServerName(v.Value); err != nil {
			return v, err
		}
	}
	return v, v.Validate()
}

// ServerName reads which server v means: a text, or what msg.remote is.
func ServerName(v any) (string, error) {
	if from, ok := v.(map[string]any); ok {
		v = from["id"]
	}
	s, _ := v.(string)
	if s = strings.TrimSpace(s); s == "" {
		return "", errors.New("the name or ID of the server is missing")
	}
	return s, checkText("the name of the server", s)
}

// LeftOut warns of properties that could not be sent, once of each.
type LeftOut struct{ warned sync.Map }

// Warn is called with what New returned.
func (l *LeftOut) Warn(rt *registry.NodeRuntime, nodeType string, left []string) {
	for _, key := range left {
		if _, before := l.warned.LoadOrStore(key, true); !before {
			rt.Warn(fmt.Sprintf("%s: msg.%s cannot be sent to another server", nodeType, key))
		}
	}
}

// Find returns the broker node.
func (s Settings) Find(rt *registry.NodeRuntime) (mqttbroker.Broker, error) {
	return mqttbroker.Find(rt, s.Broker)
}

// AddProperties adds the settings of all three nodes to those of one; order is
// the first free place behind them.
func AddProperties(properties map[string]registry.Property, order int) map[string]registry.Property {
	properties["broker"] = registry.Property{Type: "string", Default: "", Label: "Broker", Order: 1, Widget: registry.WidgetNodeSelect, NodeTypes: []string{"mqtt-broker"}}
	properties["qos"] = registry.Property{Type: "number", Default: 1.0, Min: base.FloatPtr(0), Max: base.FloatPtr(2), Label: "QoS (0–2)", Order: order, Widget: registry.WidgetNumber}
	properties["prefix"] = registry.Property{Type: "string", Default: DefaultPrefix, Label: "Topics start with", Order: order + 1, Widget: registry.WidgetText,
		Description: "The same on both sides"}
	return properties
}

// LinkProperty is the name of the link; order is its place.
func LinkProperty(order int) registry.Property {
	return registry.Property{Type: "string", Default: "", Label: "Link", Placeholder: "orders", Order: order, Widget: registry.WidgetText, Description: "The same name on both sides"}
}

// ServerProperty is the server a message goes to; order is its place.
func ServerProperty(order int) registry.Property {
	return registry.Property{Type: "object", Default: map[string]any{"type": "str", "value": ""}, Label: "Server", Order: order, Widget: registry.WidgetTypedInput,
		TypedInput:  &registry.TypedInputOptions{Types: []string{"str", "msg", "flow", "global", "env"}, Default: "str"},
		Description: "Its name or ID"}
}

// SecurityHelp is the paragraph about access in the help of the nodes.
const SecurityHelp = "**Who may use a link** is up to the broker: whoever may publish on its topics can send messages into the flow and claim to be any server. Give the broker logins and TLS, and allow each server only the topics it needs."
