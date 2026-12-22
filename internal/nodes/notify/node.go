// Package notify provides the node that shows a notice on the dashboards.
package notify

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/GrimbiXcode/Go-RED/internal/nodes/base"
	"github.com/GrimbiXcode/Go-RED/internal/notices"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
	"github.com/GrimbiXcode/Go-RED/internal/typedvalue"
)

// levelFromMsg takes the level from msg.level.
const levelFromMsg = "msg"

// Node shows Text as a notice.
type Node struct {
	Title     string
	Text      typedvalue.Value
	Level     string
	Dashboard string
	User      typedvalue.Value
	// Seconds is how long the notice is shown; 0 means until it is withdrawn.
	Seconds float64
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
	if strings.TrimSpace(text) == "" {
		rt.WithdrawNotices(topic)
		return nil
	}
	user, err := base.ResolveText(n.User, resolver)
	if err != nil {
		return fmt.Errorf("notify: user: %w", err)
	}
	level := n.Level
	if level == levelFromMsg {
		level, _ = msg["level"].(string)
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
	err := registry.GetGlobalRegistry().RegisterFactory("notify", func() registry.Node { return &Node{} }, registry.NodeMetadata{
		ID:          "notify",
		Type:        "notify",
		Name:        "Notify",
		Description: "Shows a notice on the dashboards",
		Category:    "dashboard",
		Inputs:      []registry.Port{{ID: "input", Name: "Input", Description: "Message with the text", Required: true}},
		ConfigSchema: registry.Schema{
			Properties: map[string]registry.Property{
				"title": {
					Type: "string", Label: "Title", Order: 1, Widget: registry.WidgetText, Default: "",
					Description: "Short heading, optional",
				},
				"text": {
					Type: "object", Label: "Text", Order: 2, Widget: registry.WidgetTypedInput,
					Description: "What to show. An empty text takes the notice back",
					Default:     map[string]any{"type": "msg", "value": "payload"},
					TypedInput:  &registry.TypedInputOptions{Types: registry.ValueTypes, Default: "msg"},
				},
				"level": {
					Type: "string", Label: "Level", Order: 3, Widget: registry.WidgetSelect, Default: "info",
					Description: "Warnings and alarms count in the headline of the dashboard",
					Options: []registry.Option{
						{Value: "info", Label: "Information"}, {Value: "warning", Label: "Warning"},
						{Value: "alarm", Label: "Alarm"}, {Value: levelFromMsg, Label: "from msg.level"},
					},
				},
				"seconds": {
					Type: "number", Label: "Show for", Order: 4, Widget: registry.WidgetDuration, Unit: "s", Default: 60, Min: base.FloatPtr(0),
					Description: "0 shows it until an empty text or a new notice with the same topic comes",
				},
				"dashboard": base.DashboardProperty(5),
				"user":      base.AudienceUserProperty(6),
			},
		},
		Help: `Shows a notice on every open dashboard.

- **Text**: what to show, normally ` + "`msg.payload`" + `. An **empty text takes the notice back**.
- ` + "`msg.topic`" + `: a notice with the same topic replaces the one before, so a state that lasts is one notice and not many.
- **Level**: a warning or an alarm colours the notice and counts in the headline. ` + "`msg.level`" + ` can hold ` + "`info`, `warning` or `alarm`" + `.
- **Dashboard** and **User**: who sees it; empty means everybody. The user can also be a paired device. Without a login nobody has a name, so a notice for a user reaches nobody.

People can close a notice, on their own screen only. All notices of this node end when it stops, also with a new deploy, and are not kept over a restart. There is no notification on a locked phone: the dashboard has to be open.`,
		Icon: "message-square-warning",
		Tags: []string{"dashboard", "notify", "notice", "notification", "toast", "alert"},
	})
	if err != nil {
		panic(err)
	}
}
