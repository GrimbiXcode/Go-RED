package oee

import (
	"time"

	"github.com/GrimbiXcode/Go-RED/internal/nodes/base"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/workcalendar"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

func init() {
	value := func(field, label string, order int) registry.Property {
		return registry.Property{Type: "object", Default: map[string]any{"type": "msg", "value": "payload." + field}, Label: label, Order: order, Group: "Values", Widget: registry.WidgetTypedInput,
			TypedInput: &registry.TypedInputOptions{Types: []string{"msg", "jsonata"}, Default: "msg"}}
	}
	seconds := func(def float64, label string, order int, description string) registry.Property {
		return registry.Property{Type: "integer", Default: def, Min: base.FloatPtr(0), Label: label, Order: order, Widget: registry.WidgetDuration, Unit: "s", Description: description}
	}
	calendar := workcalendar.Property(2)
	calendar.Description = "Only time in its shifts counts"
	err := registry.GetGlobalRegistry().RegisterFactory("oee", func() registry.Node { return &Node{now: time.Now} }, registry.NodeMetadata{
		ID:          "oee",
		Type:        "oee",
		Name:        "OEE",
		Description: "Calculates how well machines were used",
		Category:    "function",
		Icon:        "gauge",
		Tags:        []string{"function", "oee", "availability", "performance", "quality", "downtime", "machine", "shift"},
		Inputs:      []registry.Port{{ID: "input", Name: "Input", Description: "News of a machine, named by msg.topic; msg.reset begins anew", Required: true}},
		Outputs: []registry.Port{
			{ID: "output", Name: "Now", Description: "The shift or day until now, for each machine", Required: true},
			{ID: "ended", Name: "Ended", Description: "What came of a shift or day that is over"},
		},
		ConfigSchema: registry.Schema{Required: []string{"cycle"}, Properties: map[string]registry.Property{
			"per": {Type: "string", Default: perShift, Label: "A result for each", Order: 1, Widget: registry.WidgetSelect, Options: []registry.Option{
				{Value: perShift, Label: "Shift"}, {Value: perDay, Label: "Day"},
			}},
			"calendar": calendar,
			"cycle": {Type: "number", Default: 1.0, Min: base.FloatPtr(0), Label: "Ideal time for a piece", Order: 3, Widget: registry.WidgetDuration, Unit: "s",
				Description: "A message can give another one"},
			"planned": {Type: "array", Default: []any{}, Label: "Planned stops", Order: 4, Widget: registry.WidgetStringList, Placeholder: "break, maintenance",
				Description: "Reasons that do not count as a loss"},
			"every": seconds(60, "Send every", 5, "0: only what ended"),
			"late":  seconds(5, "Wait for late messages", 6, "After the end of a shift or day"),
			"store": {Type: "string", Default: "", Label: "Context store", Placeholder: "default", Order: 7, Widget: registry.WidgetText,
				Description: "one on disk keeps the counts over a restart"},
			"runningValue": value(fieldRunning, "Runs", 10),
			"reasonValue":  value(fieldReason, "Reason of the stop", 11),
			"goodValue":    value(fieldGood, "Good pieces more", 12),
			"badValue":     value(fieldBad, "Bad pieces more", 13),
			"cycleValue":   value(fieldCycle, "Ideal time (s)", 14),
		}},
		Help: "**Overall equipment effectiveness**: of the time a machine should have worked, how much went into good pieces? Every `msg.topic` is a machine of its own.\n\n" +
			"- **Availability**: time it ran, of the planned time\n- **Performance**: ideal time of the pieces, of the time it ran\n- **Quality**: good pieces, of all pieces\n- **OEE**: the product of the three\n\n" +
			"**What goes in.** A message says what is new, by default as an object in `msg.payload`; what it leaves out stays as it was:\n\n" +
			"- `running`: true or false, or a number such as the speed (0: stopped)\n- `reason`: why it stopped. It can come later than the stop and counts for all of it; another reason begins another stop\n" +
			"- `good`, `bad`: pieces made since the last message. A `counter` node makes them from the total of a controller. A negative number takes some back\n- `cycle`: ideal seconds for a piece when the product changes, for the pieces of this message and later ones\n\n" +
			"`msg.timestamp` is the time of the news if there is one.\n\n" +
			"**What comes out.** `msg.payload` is the OEE in per cent. `msg.oee` has `availability`, `performance`, `quality` and `oee` in per cent, `planned`, `running` and `stopped` in seconds, `stops` and `plannedStops` with the seconds by reason (`\"\"`: none was named), `good`, `bad`, and the `name`, `day`, `start` and `end` of the shift. " +
			"What cannot be known is `null`: without pieces there is no quality.\n\n" +
			"**Planned time** is that in the shifts of the work calendar, less the stops with a reason under *Planned stops*. Time and pieces outside of the shifts do not count. Without a calendar the whole day counts.\n\n" +
			"Performance above 100 % means that the ideal time is set too long. While the server is off, a machine counts as it was before; that needs a context store on disk.",
	})
	if err != nil {
		panic(err)
	}
}
