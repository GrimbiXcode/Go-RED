package alarm

import (
	"github.com/GrimbiXcode/Go-RED/internal/nodes/base"
	"github.com/GrimbiXcode/Go-RED/internal/notices"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

// The modes.
const (
	modeLimits = "limits"
	modeTrue   = "true"
)

func init() {
	limits := &registry.Condition{Property: "mode", Values: []string{modeLimits}}
	limit := func(order int, label string) registry.Property {
		return registry.Property{Type: "number", Label: label, Order: order, Widget: registry.WidgetNumber, Placeholder: "none", VisibleWhen: limits}
	}
	err := registry.GetGlobalRegistry().RegisterFactory("alarm", func() registry.Node { return &Node{} }, registry.NodeMetadata{
		ID:          "alarm",
		Type:        "alarm",
		Name:        "Alarm",
		Description: "Watches a value and tells once when an alarm begins and when it is over",
		Category:    "function",
		Inputs:      []registry.Port{{ID: "input", Name: "Input", Description: "Message with the value, or a command", Required: true}},
		Outputs: []registry.Port{
			{ID: "raised", Name: "Raised", Description: "An alarm begins or gets more urgent"},
			{ID: "cleared", Name: "Cleared", Description: "The alarm is over"},
			{ID: "other", Name: "Other events", Description: "Lowered to a warning, acknowledged, shelved, unshelved"},
		},
		ConfigSchema: registry.Schema{
			Properties: map[string]registry.Property{
				"title": {
					Type: "string", Label: "What it is about", Order: 1, Widget: registry.WidgetText, Placeholder: "Oven temperature", Default: "",
				},
				"value": {
					Type: "object", Label: "Value", Order: 2, Widget: registry.WidgetTypedInput,
					Default:    map[string]any{"type": "msg", "value": "payload"},
					TypedInput: &registry.TypedInputOptions{Types: registry.ValueTypes, Default: "msg"},
				},
				"mode": {
					Type: "string", Label: "Alarm when", Order: 3, Widget: registry.WidgetSelect, Default: modeLimits,
					Options: []registry.Option{{Value: modeLimits, Label: "a limit is reached"}, {Value: modeTrue, Label: "the value is true"}},
				},
				"alarmHigh": limit(4, "Alarm from (above)"),
				"warnHigh":  limit(5, "Warning from (above)"),
				"warnLow":   limit(6, "Warning from (below)"),
				"alarmLow":  limit(7, "Alarm from (below)"),
				"hysteresis": {
					Type: "number", Label: "Hysteresis", Order: 8, Widget: registry.WidgetNumber, Default: 0, Min: base.FloatPtr(0), VisibleWhen: limits,
					Description: "how far the value has to come back before the alarm is over",
				},
				"unit": {Type: "string", Label: "Unit", Order: 9, Widget: registry.WidgetText, Default: "", Placeholder: "°C", VisibleWhen: limits},
				"level": {
					Type: "string", Label: "Level", Order: 10, Widget: registry.WidgetSelect, Default: string(notices.LevelAlarm),
					Options:     []registry.Option{{Value: string(notices.LevelAlarm), Label: "Alarm"}, {Value: string(notices.LevelWarning), Label: "Warning"}},
					VisibleWhen: &registry.Condition{Property: "mode", Values: []string{modeTrue}},
				},
				"onDelay": {
					Type: "number", Label: "Begins after", Order: 11, Widget: registry.WidgetDuration, Unit: "s", Default: 0, Min: base.FloatPtr(0),
					Description: "how long the value has to stay there",
				},
				"offDelay": {
					Type: "number", Label: "Ends after", Order: 12, Widget: registry.WidgetDuration, Unit: "s", Default: 0, Min: base.FloatPtr(0),
					Description: "how long the value has to be back",
				},
				"acknowledge": {
					Type: "boolean", Label: "Somebody has to acknowledge it", Order: 13, Widget: registry.WidgetBoolean, Default: true,
				},
				"notice": {
					Type: "boolean", Label: "Show it on the dashboards", Order: 14, Widget: registry.WidgetBoolean, Default: true,
				},
				"dashboard": dashboard(),
				"text": {
					Type: "string", Label: "Text", Order: 16, Widget: registry.WidgetText, Default: "", Placeholder: "{{topic}}: {{alarm.value}} {{alarm.unit}}",
					Description: "empty = made from the name, the value and the limit",
				},
				"clearText": {
					Type: "string", Label: "Text when it is over", Order: 17, Widget: registry.WidgetText, Default: "",
				},
				"store": {
					Type: "string", Label: "Context store", Order: 18, Widget: registry.WidgetText, Default: "", Placeholder: "default",
					Description: "one on disk keeps the state over a restart",
				},
			},
		},
		Help: `Watches a value and sends a message **once** when an alarm begins and once when it is over, not with every value.

**Limits**: a value at a limit counts already. Leave out what you do not need. With a **hysteresis** of 2, an alarm from 80 is over below 78, so a value around the limit does not cause one alarm after the other. **Begins after** and **Ends after** skip short peaks; the time also runs when no new value comes.

Every ` + "`msg.topic`" + ` has an alarm of its own, so one node can watch many machines with the same limits.

**Outputs**: 1 raised (also when a warning becomes an alarm), 2 cleared, 3 lowered to a warning, acknowledged, shelved, unshelved. ` + "`msg.payload`" + ` is a text that can go straight into an e-mail, ` + "`msg.alarm`" + ` has the details: ` + "`event`, `level`, `name`, `topic`, `value`, `unit`, `limit`, `side`, `since`, `time`, `active`, `open`, `acknowledged`, `user`" + `. Both texts can be your own, with placeholders like ` + "`{{alarm.value}}`" + `.

**Acknowledge**: with the button on a dashboard, or with a message with ` + "`msg.acknowledge = true`" + `. Until then the notice stays, even if the value is back to normal.

**Shelve**, for maintenance: ` + "`msg.shelve = 3600`" + ` keeps the alarm silent for an hour (at most 7 days), ` + "`0`" + ` ends that. If the alarm is still there afterwards, it is raised again.

Commands are for the alarm of ` + "`msg.topic`" + `, without a topic for all of the node. ` + "`msg.user`" + ` can say who it was.

A value that is not a number (or not true or false) is an error and changes nothing. If no values come at all, nothing happens: watch that with a trigger node.

The state outlives a new deploy. For it to outlive a restart, choose a context store on disk; otherwise an alarm that is still there is raised again. This node informs people. It is no replacement for a safety function in the controller.`,
		Icon: "siren",
		Tags: []string{"alarm", "limit", "threshold", "hysteresis", "warning", "acknowledge", "monitor", "dashboard"},
	})
	if err != nil {
		panic(err)
	}
}

func dashboard() registry.Property {
	p := base.DashboardProperty(15)
	p.VisibleWhen = &registry.Condition{Property: "notice", Values: []string{"true"}}
	return p
}
