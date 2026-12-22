// Package ask provides the node that asks a question on the dashboards.
package ask

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/GrimbiXcode/Go-RED/internal/nodes/base"
	"github.com/GrimbiXcode/Go-RED/internal/notices"
	"github.com/GrimbiXcode/Go-RED/internal/points"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
	"github.com/GrimbiXcode/Go-RED/internal/typedvalue"
)

// The outputs.
const (
	outAnswer = iota
	outTimeout
)

var errStopped = errors.New("ask: node stopped before somebody answered")

// Node asks Text and sends the answer.
type Node struct {
	Title     string
	Text      typedvalue.Value
	Kind      registry.QuestionKind
	Options   []string
	Fields    []registry.FormField
	Dashboard string
	User      typedvalue.Value
	Timeout   time.Duration

	mu     sync.Mutex
	closed bool
	open   map[*question]struct{}
}

// question waits for its answer.
type question struct {
	withdraw func()
	done     func(error)
}

// Receive implements registry.InputNode. The message completes with the
// answer or when nobody answered in time.
func (n *Node) Receive(ctx context.Context, msg registry.Msg, out registry.Output) error {
	if reset, ok := msg["reset"]; ok && reset != nil && reset != false {
		n.withdrawAll(nil)
		return nil
	}
	rt, _ := base.Runtime(ctx)
	resolver := base.Resolver(ctx, msg)
	text, err := base.ResolveText(n.Text, resolver)
	if err != nil {
		return fmt.Errorf("ask: %w", err)
	}
	user, err := base.ResolveText(n.User, resolver)
	if err != nil {
		return fmt.Errorf("ask: user: %w", err)
	}

	// Held until the question is registered: an answer may be faster.
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.closed {
		return errStopped
	}
	q := &question{}
	q.withdraw, err = rt.Ask(registry.Question{
		Audience: registry.Audience{Dashboard: n.Dashboard, User: strings.TrimSpace(user)},
		Title:    n.Title, Text: text, Kind: n.Kind, Options: n.Options, Fields: n.Fields, For: n.Timeout,
	}, func(a *registry.Answer) {
		n.mu.Lock()
		_, live := n.open[q]
		delete(n.open, q)
		n.mu.Unlock()
		if !live {
			return
		}
		if a == nil {
			out.Send(outTimeout, msg)
		} else {
			answer := map[string]any{"time": a.At.Format(time.RFC3339Nano)}
			if a.User != "" {
				answer["user"] = a.User
			}
			msg["payload"], msg["answer"] = a.Value, answer
			out.Send(outAnswer, msg)
		}
		q.done(nil)
	})
	if err != nil {
		return fmt.Errorf("ask: %w", err)
	}
	q.done = registry.Defer(ctx)
	if n.open == nil {
		n.open = map[*question]struct{}{}
	}
	n.open[q] = struct{}{}
	return nil
}

// withdrawAll takes back every open question.
func (n *Node) withdrawAll(reason error) {
	n.mu.Lock()
	open := n.open
	n.open = nil
	n.mu.Unlock()
	for q := range open {
		q.withdraw()
		q.done(reason)
	}
}

// Close takes back the open questions: nobody waits for the answers.
func (n *Node) Close() error {
	n.mu.Lock()
	n.closed = true
	n.mu.Unlock()
	n.withdrawAll(errStopped)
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
	n.Kind = registry.QuestionKind(c.String("kind", string(registry.QuestionYesNo)))
	switch n.Kind {
	case registry.QuestionYesNo:
	case registry.QuestionChoice:
		n.Options = c.StringSlice("options")
		if err := points.ValidateOptions(n.Options); err != nil {
			return fmt.Errorf("ask: %w", err)
		}
	case registry.QuestionForm:
		var form struct {
			Fields []registry.FormField `json:"fields"`
		}
		if err := base.Decode(map[string]any{"fields": config["fields"]}, &form); err != nil {
			return fmt.Errorf("ask: %w", err)
		}
		if err := points.ValidateFields(form.Fields); err != nil {
			return fmt.Errorf("ask: %w", err)
		}
		n.Fields = form.Fields
	default:
		return fmt.Errorf("ask: unknown kind %q", n.Kind)
	}
	n.Timeout = 5 * time.Minute
	if f, ok := base.ToFloat(config["timeout"]); ok {
		n.Timeout = time.Duration(f * float64(time.Second))
	}
	if n.Timeout < time.Second || n.Timeout > notices.MaxQuestionTime {
		return fmt.Errorf("ask: the time to answer must be between 1 second and 24 hours")
	}
	return nil
}

func init() {
	err := registry.GetGlobalRegistry().RegisterFactory("ask", func() registry.Node { return &Node{} }, registry.NodeMetadata{
		ID:          "ask",
		Type:        "ask",
		Name:        "Ask",
		Description: "Asks a question on the dashboards and sends the answer",
		Category:    "dashboard",
		Inputs:      []registry.Port{{ID: "input", Name: "Input", Description: "Message that asks", Required: true}},
		Outputs: []registry.Port{
			{ID: "answer", Name: "Answer", Description: "The message with the answer"},
			{ID: "timeout", Name: "No answer", Description: "The message, when nobody answered in time"},
		},
		ConfigSchema: registry.Schema{
			Properties: map[string]registry.Property{
				"title": {
					Type: "string", Label: "Title", Order: 1, Widget: registry.WidgetText, Default: "",
					Description: "Short heading, optional",
				},
				"text": {
					Type: "object", Label: "Question", Order: 2, Widget: registry.WidgetTypedInput,
					Description: "The question",
					Default:     map[string]any{"type": "msg", "value": "payload"},
					TypedInput:  &registry.TypedInputOptions{Types: registry.ValueTypes, Default: "msg"},
				},
				"kind": {
					Type: "string", Label: "Answer", Order: 3, Widget: registry.WidgetSelect, Default: string(registry.QuestionYesNo),
					Description: "How the question is answered",
					Options: []registry.Option{
						{Value: string(registry.QuestionYesNo), Label: "Yes or no"},
						{Value: string(registry.QuestionChoice), Label: "Choice"},
						{Value: string(registry.QuestionForm), Label: "Form"},
					},
				},
				"options": {
					Type: "array", Label: "Choices", Order: 4, Widget: registry.WidgetStringList, Default: []string{},
					Description: "What can be chosen",
					VisibleWhen: &registry.Condition{Property: "kind", Values: []string{string(registry.QuestionChoice)}},
				},
				"fields": {
					Type: "array", Label: "Fields", Order: 5, Widget: registry.WidgetList, Default: []any{},
					Description: "What to fill in",
					VisibleWhen: &registry.Condition{Property: "kind", Values: []string{string(registry.QuestionForm)}},
					Items: &registry.Schema{
						Properties: map[string]registry.Property{
							"name":     {Type: "string", Label: "Name", Order: 1, Widget: registry.WidgetText, Default: "", Description: "Key of the field in msg.payload"},
							"label":    {Type: "string", Label: "Label", Order: 2, Widget: registry.WidgetText, Default: "", Description: "What the dashboard shows; empty: the name"},
							"kind":     {Type: "string", Label: "Kind", Order: 3, Widget: registry.WidgetSelect, Enum: registry.FormFieldKinds, Default: string(registry.FieldText), Description: "What can be entered"},
							"required": {Type: "boolean", Label: "Required", Order: 4, Widget: registry.WidgetBoolean, Default: false, Description: "Must be filled in"},
							"options": {
								Type: "array", Label: "Choices", Order: 5, Widget: registry.WidgetStringList, Default: []string{}, Description: "What can be chosen",
								VisibleWhen: &registry.Condition{Property: "kind", Values: []string{string(registry.FieldSelect)}},
							},
						},
						Required: []string{"name"},
					},
				},
				"timeout": {
					Type: "number", Label: "Time to answer", Order: 6, Widget: registry.WidgetDuration, Unit: "s", Default: 300, Min: base.FloatPtr(1),
					Description: "After this time the message leaves by the second output",
				},
				"dashboard": base.DashboardProperty(7),
				"user":      base.AudienceUserProperty(8),
			},
		},
		Help: `Shows a question on every open dashboard and sends the answer. The first answer counts; the question then disappears everywhere.

**Output 1, answer**: the message with

- ` + "`msg.payload`" + `: true or false, the chosen text, or an object with the fields of the form. A field that was left empty is missing.
- ` + "`msg.answer`" + `: ` + "`time`" + ` and, with a login, ` + "`user`" + `.

**Output 2, no answer**: the unchanged message, when the time is over. Wire it: nobody may be in front of a dashboard.

Every message asks a question of its own, at most 20 at a time. ` + "`msg.reset`" + ` takes back all open ones without sending anything. So does stopping the flow or a new deploy.

Only somebody who may operate the dashboard sees the question. **Dashboard** and **User** narrow it further; without a login nobody has a name, so a question for a user reaches nobody.`,
		Icon: "message-circle-question",
		Tags: []string{"dashboard", "ask", "question", "confirm", "form", "dialog"},
	})
	if err != nil {
		panic(err)
	}
}
