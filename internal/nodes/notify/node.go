// Package notify provides the node that shows a notice on the dashboards or
// sends it to Teams, Slack or a webhook.
package notify

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/GrimbiXcode/Go-RED/internal/nodes/base"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/notifychannel"
	"github.com/GrimbiXcode/Go-RED/internal/notices"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
	"github.com/GrimbiXcode/Go-RED/internal/typedvalue"
)

// levelFromMsg takes the level from the message, see msgLevel.
const levelFromMsg = "msg"

// The values of the property "to".
const (
	toDashboards = "dashboards"
	toChannel    = "channel"
)

// Node shows Text as a notice.
type Node struct {
	Title     string
	Text      typedvalue.Value
	Level     string
	Dashboard string
	User      typedvalue.Value
	// Seconds is how long the notice is shown; 0 means until it is withdrawn.
	Seconds float64
	// Channel is the notify-channel node to send to instead of showing a
	// notice, or "".
	Channel string
}

// Receive implements registry.InputNode. An empty text takes back what the
// node showed: for this topic, or without a topic everything.
func (n *Node) Receive(ctx context.Context, msg registry.Msg, _ registry.Output) error {
	rt, _ := base.Runtime(ctx)
	resolver := base.Resolver(ctx, msg)
	text, err := base.ResolveText(n.Text, resolver)
	if err != nil {
		return fmt.Errorf("notify: %w", err)
	}
	topic, _ := msg["topic"].(string)
	level := n.Level
	if level == levelFromMsg {
		level = msgLevel(msg)
	}
	if n.Channel != "" {
		if strings.TrimSpace(text) == "" {
			return nil // what was sent cannot be taken back
		}
		return n.send(ctx, rt, msg, notifychannel.Message{Title: n.Title, Text: text, Level: level, Topic: topic})
	}
	if strings.TrimSpace(text) == "" {
		rt.WithdrawNotices(topic)
		return nil
	}
	user, err := base.ResolveText(n.User, resolver)
	if err != nil {
		return fmt.Errorf("notify: user: %w", err)
	}
	if err := rt.Notify(registry.Notice{
		Audience: registry.Audience{Dashboard: n.Dashboard, User: strings.TrimSpace(user)},
		Key:      topic, Level: level, Title: n.Title, Text: text,
		For: time.Duration(n.Seconds * float64(time.Second)),
	}); err != nil {
		return fmt.Errorf("notify: %w", err)
	}
	return nil
}

// send sends m to the channel and waits until it is sent.
func (n *Node) send(ctx context.Context, rt *registry.NodeRuntime, msg registry.Msg, m notifychannel.Message) error {
	if m.Level == "" {
		m.Level = string(notices.LevelInfo)
	}
	if !slices.Contains(notices.Levels, m.Level) {
		return registry.Permanent(fmt.Errorf("notify: unknown level %q", m.Level))
	}
	m.Time = time.Now()
	if entry, ok := registry.EntryOf(ctx); ok {
		m.Time = entry.At
	}
	if person, ok := msg["onCall"].(map[string]any); ok {
		c := base.Config(person)
		m.OnCall = &notifychannel.Contact{Name: c.String("name", ""), Email: c.String("email", ""), Phone: c.String("phone", "")}
	}
	channel, err := notifychannel.Find(rt, n.Channel)
	if err != nil {
		return fmt.Errorf("notify: %w", err)
	}
	wait, err := channel.Post(ctx, m)
	if err == nil {
		registry.AllowNext(ctx) // the channel keeps the order
		err = wait()
	}
	if err != nil {
		return fmt.Errorf("notify: %w", err)
	}
	return nil
}

// ReceiveTimeout implements registry.TimeLimited.
func (n *Node) ReceiveTimeout() time.Duration {
	if n.Channel == "" {
		return 0
	}
	return notifychannel.MaxWait
}

// msgLevel is msg.level, or the level of the alarm that the message is about:
// once it is over or somebody has seen it, it is an information.
func msgLevel(msg registry.Msg) string {
	if level, ok := msg["level"].(string); ok {
		return level
	}
	alarm, ok := msg["alarm"].(map[string]any)
	if !ok {
		return ""
	}
	if event := alarm["event"]; event != "raised" && event != "lowered" {
		return string(notices.LevelInfo)
	}
	level, _ := alarm["level"].(string)
	return level
}

// Start implements registry.Starter: the notices end with the node.
func (n *Node) Start(ctx context.Context, _ registry.Output) error {
	rt, _ := base.Runtime(ctx)
	defer rt.WithdrawNotices("")
	<-ctx.Done()
	return nil
}

// SetConfig implements registry.Node.
func (n *Node) SetConfig(config map[string]any) error {
	c := base.Config(config)
	n.Title = strings.TrimSpace(c.String("title", ""))
	n.Text = typedvalue.Value{Type: typedvalue.TypeMsg, Value: "payload"}
	if raw, ok := config["text"]; ok {
		n.Text = base.ParseValue(raw)
	}
	n.User = base.AudienceUser(config)
	n.Dashboard = strings.TrimSpace(c.String("dashboard", ""))
	n.Level = c.String("level", string(notices.LevelInfo))
	if n.Level != levelFromMsg && !slices.Contains(notices.Levels, n.Level) {
		return fmt.Errorf("notify: unknown level %q", n.Level)
	}
	n.Channel = ""
	switch to := c.String("to", toDashboards); to {
	case toDashboards:
	case toChannel:
		if n.Channel = strings.TrimSpace(c.String("channel", "")); n.Channel == "" {
			return fmt.Errorf("notify: choose a channel")
		}
	default:
		return fmt.Errorf("notify: unknown target %q", to)
	}
	n.Seconds = 60
	if f, ok := base.ToFloat(config["seconds"]); ok {
		n.Seconds = f
	}
	if n.Seconds < 0 || n.Seconds > 366*24*3600 {
		return fmt.Errorf("notify: the time to show the notice is out of range")
	}
	return nil
}

func init() {
	when := func(to string) *registry.Condition { return &registry.Condition{Property: "to", Values: []string{to}} }
	onDashboards := func(p registry.Property) registry.Property {
		p.VisibleWhen = when(toDashboards)
		return p
	}
	schema := base.AddBuffer(registry.Schema{
		Properties: map[string]registry.Property{
			"to": {
				Type: "string", Label: "Tell people", Order: 1, Widget: registry.WidgetSelect, Default: toDashboards,
				Options: []registry.Option{{Value: toDashboards, Label: "On the dashboards"}, {Value: toChannel, Label: "In Teams, Slack or with a webhook"}},
			},
			"channel": {
				Type: "string", Label: "Channel", Order: 2, Widget: registry.WidgetNodeSelect, NodeTypes: []string{"notify-channel"}, Default: "",
				VisibleWhen: when(toChannel),
			},
			"title": {
				Type: "string", Label: "Title", Order: 3, Widget: registry.WidgetText, Default: "",
			},
			"text": {
				Type: "object", Label: "Text", Order: 4, Widget: registry.WidgetTypedInput,
				Default:    map[string]any{"type": "msg", "value": "payload"},
				TypedInput: &registry.TypedInputOptions{Types: registry.ValueTypes, Default: "msg"},
			},
			"level": {
				Type: "string", Label: "Level", Order: 5, Widget: registry.WidgetSelect, Default: "info",
				Options: []registry.Option{
					{Value: "info", Label: "Information"}, {Value: "warning", Label: "Warning"},
					{Value: "alarm", Label: "Alarm"}, {Value: levelFromMsg, Label: "From the message"},
				},
			},
			"seconds": {
				Type: "number", Label: "Show for", Order: 6, Widget: registry.WidgetDuration, Unit: "s", Default: 60, Min: base.FloatPtr(0),
				Description: "0 = until replaced or taken back", VisibleWhen: when(toDashboards),
			},
			"dashboard": onDashboards(base.DashboardProperty(7)),
			"user":      onDashboards(base.AudienceUserProperty(8)),
		},
	}, 9, false)
	buffer := schema.Properties[base.BufferProperty]
	buffer.VisibleWhen = when(toChannel)
	schema.Properties[base.BufferProperty] = buffer
	err := registry.GetGlobalRegistry().RegisterFactory("notify", func() registry.Node { return &Node{} }, registry.NodeMetadata{
		ID:           "notify",
		Type:         "notify",
		Name:         "Notify",
		Description:  "Tells people on the dashboards, in Teams or Slack",
		Category:     "dashboard",
		Inputs:       []registry.Port{{ID: "input", Name: "Input", Description: "Message with the text", Required: true}},
		ConfigSchema: schema,
		Buffer: func(config map[string]any) map[string]any {
			if base.Config(config).String("to", toDashboards) != toChannel {
				return nil
			}
			// The channel sends what waits together, and in order.
			return base.Buffer(func(base.Config) int { return 50 })(config)
		},
		Help: `Tells people something: as a notice on every open dashboard, or as a message in Teams, Slack or to a webhook. For both, use two nodes.

- **Text**: what to say, normally ` + "`msg.payload`" + `. On the dashboards an **empty text takes the notice back**; to a channel it sends nothing.
- ` + "`msg.topic`" + `: a notice with the same topic replaces the one before, so a state that lasts is one notice and not many.
- **Level**: a warning or an alarm colours the notice and counts in the headline. *From the message* reads ` + "`msg.level`" + ` (` + "`info`, `warning` or `alarm`" + `), or takes the level of the message of an ` + "`alarm`" + ` node.
- **Dashboard** and **User or device**: who sees it; empty means everybody. The user can also be a paired device. Without a login nobody has a name, so a notice for a user reaches nobody.

People can close a notice, on their own screen only. All notices of this node end when it stops, also with a new deploy, and are not kept over a restart. There is no notification on a locked phone: the dashboard has to be open.

**In a channel** the message stands with title and text; with ` + "`msg.onCall`" + ` of an ` + "`escalate`" + ` node also who has to act. The message is completed when the service has taken it. If it does not after three tries, the node reports an error for ` + "`catch`" + `. To tell people about an alarm step by step until somebody reacts, put an ` + "`escalate`" + ` node before it.

` + base.BufferHelp,
		Icon: "message-square-warning",
		Tags: []string{"dashboard", "notify", "notice", "notification", "toast", "alert", "teams", "slack", "webhook"},
	})
	if err != nil {
		panic(err)
	}
}
