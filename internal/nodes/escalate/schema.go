package escalate

import (
	"github.com/GrimbiXcode/Go-RED/internal/nodes/base"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

func init() {
	err := registry.GetGlobalRegistry().RegisterFactory("escalate", func() registry.Node { return &Node{} }, registry.NodeMetadata{
		ID:          "escalate",
		Type:        "escalate",
		Name:        "Escalate",
		Description: "Tells more people until somebody reacts",
		Category:    "function",
		Inputs:      []registry.Port{{ID: "input", Name: "Input", Description: "Messages of an alarm node", Required: true}},
		Outputs:     []registry.Port{{ID: "0", Name: "Step 1"}},
		ConfigSchema: registry.Schema{
			Properties: map[string]registry.Property{
				"steps": {Type: "array", Label: "Steps", Order: 1, Widget: registry.WidgetList,
					Default: []any{map[string]any{"name": "Team", "after": 0.0, "onCall": "", "level": ""}, map[string]any{"name": "On call", "after": 600.0, "onCall": "", "level": ""}},
					Items: &registry.Schema{Properties: map[string]registry.Property{
						"name":   {Type: "string", Default: "", Label: "Name", Order: 1, Widget: registry.WidgetText},
						"after":  {Type: "number", Default: 0, Min: base.FloatPtr(0), Label: "After", Order: 2, Widget: registry.WidgetDuration, Unit: "s"},
						"onCall": {Type: "string", Default: "", Label: "On-call schedule", Order: 3, Widget: registry.WidgetNodeSelect, NodeTypes: []string{"on-call"}},
						"level": {Type: "string", Default: "", Label: "Level", Order: 4, Widget: registry.WidgetSelect, Options: []registry.Option{
							{Value: "", Label: "Alarms and warnings"}, {Value: levelAlarm, Label: "Alarms only"},
						}},
					}}},
				"repeat": {Type: "number", Default: 0, Min: base.FloatPtr(0), Label: "Repeat the last step every", Order: 2, Widget: registry.WidgetDuration, Unit: "s",
					Description: "Until somebody reacts; 0: never"},
				"tellEnd": {Type: "boolean", Default: true, Label: "Tell everybody when it is over", Order: 3, Widget: registry.WidgetBoolean},
				"store": {Type: "string", Default: "", Label: "Context store", Placeholder: "default", Order: 4, Widget: registry.WidgetText,
					Description: "One on disk goes on after a restart"},
			},
			Required: []string{"steps"},
		},
		OutputsFrom: &registry.OutputsFrom{Property: "steps", Label: "{{name}}", Min: 1},
		Help: `Passes an alarm on **step by step until somebody reacts**: the team at once, whoever is on call after ten minutes, the manager after half an hour.

Wire **all three outputs of an ` + "`alarm`" + ` node** to it. Each step is an output; wire it to ` + "`notify`, `e-mail` or `http request`" + `. *After* counts from the beginning, not from the step before.

**It ends** when the alarm is acknowledged, over or shelved. Then the outputs that had a message get a last one with the text of the alarm node, so that nobody goes on for nothing. If a warning becomes an alarm, the steps begin again.

**On call**: with an ` + "`on-call`" + ` schedule, ` + "`msg.onCall`" + ` has ` + "`name`, `email` and `phone`" + `, and ` + "`msg.to`" + ` the e-mail address: an ` + "`e-mail`" + ` node without a recipient of its own sends there. If nobody is on call, the next step comes at once; if there is none, the message is sent without a person.

` + "`msg.escalation`" + ` has ` + "`event` (`step`, `repeat` or `ended`), `step`, `name`, `since`, `seconds`" + ` and at the end ` + "`reason`" + `. Everything else is as in the newest message.

**Other sources.** Each ` + "`msg.topic`" + ` is one of its own. A ` + "`watchdog`" + ` node can be wired like an alarm. Any other message begins or renews the one of its topic (` + "`msg.level`" + ` can be ` + "`warning`" + `), and ` + "`msg.acknowledge = true`" + ` ends it, without a topic all. To acknowledge an alarm, send that to the ` + "`alarm`" + ` node: it tells this one.

What is open goes on after a deploy. For a restart, choose a context store on disk, best also in the ` + "`alarm`" + ` node; steps whose time came meanwhile are sent at once. This node informs people. It is no replacement for a safety function in the controller.`,
		Icon: "megaphone",
		Tags: []string{"escalate", "escalation", "alarm", "on-call", "notify", "acknowledge", "pager", "remind"},
	})
	if err != nil {
		panic(err)
	}
}
