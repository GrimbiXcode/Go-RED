package aggregate

import (
	"github.com/GrimbiXcode/Go-RED/internal/nodes/base"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

func init() {
	when := func(property string, values ...string) *registry.Condition {
		return &registry.Condition{Property: property, Values: values}
	}
	err := registry.GetGlobalRegistry().RegisterFactory("aggregate", func() registry.Node { return &Node{} }, registry.NodeMetadata{
		ID:          "aggregate",
		Type:        "aggregate",
		Name:        "Aggregate",
		Description: "Makes one value of many: average, maximum, sum and others",
		Category:    "function",
		Inputs:      []registry.Port{{ID: "input", Name: "Input", Description: "Message with a value", Required: true}},
		Outputs:     []registry.Port{{ID: "output", Name: "Output", Description: "One message with the result"}},
		ConfigSchema: registry.Schema{
			Properties: map[string]registry.Property{
				"value": {
					Type: "object", Label: "Value", Order: 1, Widget: registry.WidgetTypedInput,
					Default:    map[string]any{"type": "msg", "value": "payload"},
					TypedInput: &registry.TypedInputOptions{Types: registry.ValueTypes, Default: "msg"},
				},
				"result": {
					Type: "string", Label: "Result", Order: 2, Widget: registry.WidgetSelect, Default: fnAvg,
					Options: []registry.Option{
						{Value: fnAvg, Label: "Average"}, {Value: fnMin, Label: "Minimum"}, {Value: fnMax, Label: "Maximum"},
						{Value: fnSum, Label: "Sum"}, {Value: fnCount, Label: "Number of values"}, {Value: fnFirst, Label: "First value"},
						{Value: fnLast, Label: "Last value"}, {Value: fnRange, Label: "Maximum minus minimum"}, {Value: fnStddev, Label: "Standard deviation"},
						{Value: fnMedian, Label: "Median"}, {Value: fnPercentile, Label: "Percentile"}, {Value: fnAll, Label: "Several at once"},
					},
				},
				"percentile": {
					Type: "number", Label: "Percentile", Order: 3, Widget: registry.WidgetNumber, Default: 95, Min: base.FloatPtr(0), Max: base.FloatPtr(100),
					VisibleWhen: when("result", fnPercentile),
				},
				"window": {
					Type: "string", Label: "Of", Order: 4, Widget: registry.WidgetSelect, Default: windowTime,
					Options: []registry.Option{
						{Value: windowTime, Label: "every period, by the clock"}, {Value: windowCount, Label: "every so many values"},
						{Value: windowLastTime, Label: "the last period, with every value"}, {Value: windowLastCount, Label: "the last values, with every value"},
					},
				},
				"length": {
					Type: "number", Label: "Period", Order: 5, Widget: registry.WidgetDuration, Unit: "s", Default: 900, Min: base.FloatPtr(0.1), Max: base.FloatPtr(24 * 3600),
					VisibleWhen: when("window", windowTime, windowLastTime),
				},
				"count": {
					Type: "number", Label: "Values", Order: 6, Widget: registry.WidgetNumber, Default: 10, Min: base.FloatPtr(1),
					VisibleWhen: when("window", windowCount, windowLastCount),
				},
				"late": {
					Type: "number", Label: "Wait for late values", Order: 7, Widget: registry.WidgetDuration, Unit: "s", Default: 2, Min: base.FloatPtr(0),
					VisibleWhen: when("window", windowTime),
				},
				"store": {
					Type: "string", Label: "Context store", Order: 8, Widget: registry.WidgetText, Default: "", Placeholder: "default",
					Description: "one on disk keeps the values over a restart",
				},
			},
		},
		Help: `Collects values and sends one result, for example the average of every 15 minutes. Every ` + "`msg.topic`" + ` is collected for itself.

**Value** is a number, or an object with numbers like the one of ` + "`modbus read`" + `; then every property gets a result of its own.

**Every period, by the clock**: 15 minutes are 12:00 to 12:15 and so on, counted from midnight in the time zone of the server. The result comes with the first value of the next period, or when the period is over and no value came for the time of **Wait for late values**. A period without values sends nothing.

The time of a value is ` + "`msg.timestamp`" + ` if there is one, otherwise now. So values that waited in a ` + "`queue`" + ` still go into the right period. A value whose period was sent already is an error, which a catch node gets.

**The last period** and **the last values** send a result with every value, which smooths a curve. They hold at most 10,000 messages.

**Output**: ` + "`msg.payload`" + ` is the result, or with **Several at once** an object with ` + "`avg`, `min`, `max`, `sum`, `count`, `first`, `last` and `stddev`" + ` (for an object as value ` + "`temp_avg`" + ` and so on). ` + "`msg.aggregate`" + ` has ` + "`count`, `start` and `end`" + `. For periods, ` + "`msg.timestamp`" + ` is the start of the period, ready for a database or a second aggregate node; give that one more time for late values.

The rest of the message is from the last value. ` + "`msg.reset`" + ` drops what was collected for ` + "`msg.topic`" + `, without a topic for all.

A new deploy goes on with what was collected. For a restart, choose a context store on disk; a crash can still lose the last ten seconds. The average is that of the values: it does not weigh how long each one lasted.`,
		Icon: "sigma",
		Tags: []string{"aggregate", "average", "mean", "min", "max", "sum", "percentile", "median", "window", "smooth", "statistics"},
	})
	if err != nil {
		panic(err)
	}
}
