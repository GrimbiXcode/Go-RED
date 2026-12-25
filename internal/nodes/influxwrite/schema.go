package influxwrite

import (
	"github.com/GrimbiXcode/Go-RED/internal/nodes/base"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/influxconnection"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

// maxUnderWay is how many messages a buffer hands over at a time at most.
const maxUnderWay = 10000

func init() {
	value := registry.Property{Type: "object", Label: "Value", Order: 2, Widget: registry.WidgetTypedInput, Default: map[string]any{"type": "msg", "path": "payload"}, TypedInput: &registry.TypedInputOptions{Types: registry.ValueTypes, Default: "msg"}}
	err := registry.GetGlobalRegistry().RegisterFactory("influxdb write", func() registry.Node { return &Node{} }, registry.NodeMetadata{
		ID:          "influxdb write",
		Type:        "influxdb write",
		Name:        "InfluxDB write",
		Description: "Stores values in InfluxDB, many at a time if wanted",
		Category:    "storage",
		Icon:        "database",
		Tags:        []string{"influxdb", "influx", "time series", "database", "historian", "batch"},
		Inputs:      []registry.Port{{ID: "input", Name: "Input", Description: "The values of a point, or an array of them", Required: true}},
		Outputs:     []registry.Port{{ID: "output", Name: "Output", Description: "The message, once its points are stored"}},
		// A batch, not more: the next one must not overtake it.
		Buffer: base.Buffer(func(c base.Config) int { return max(1, min(c.Int("batch", 1), maxUnderWay)) }),
		ConfigSchema: base.AddBuffer(registry.Schema{
			Properties: map[string]registry.Property{
				"database": influxconnection.Property(1),
				"measurement": {Type: "object", Label: "Measurement", Order: 2, Widget: registry.WidgetTypedInput, Default: map[string]any{"type": "str", "value": ""}, Placeholder: "temperature",
					TypedInput: &registry.TypedInputOptions{Types: registry.ValueTypes, Default: "str"}},
				"tags": {Type: "array", Default: []any{}, Label: "Tags", Order: 3, Widget: registry.WidgetList,
					Description: "What you filter by, such as the machine",
					Items: &registry.Schema{Properties: map[string]registry.Property{
						"name":  {Type: "string", Default: "", Label: "Name", Order: 1, Widget: registry.WidgetText, Placeholder: "machine"},
						"value": value,
					}}},
				"fields": {Type: "array", Default: []any{}, Label: "Fields", Order: 4, Widget: registry.WidgetList,
					Description: "With an array, msg.payload is one element of it",
					Items: &registry.Schema{Properties: map[string]registry.Property{
						"name":  {Type: "string", Default: "", Label: "Name", Order: 1, Widget: registry.WidgetText, Placeholder: "value"},
						"value": value,
						"as": {Type: "string", Default: asIs, Label: "Store as", Order: 3, Widget: registry.WidgetSelect, Options: []registry.Option{
							{Value: asIs, Label: "It is"}, {Value: asNumber, Label: "Number"}, {Value: asInteger, Label: "Integer"}, {Value: asText, Label: "Text"}}},
					}}},
				"others": {Type: "boolean", Default: true, Label: "All properties of msg.payload", Order: 5, Widget: registry.WidgetBoolean,
					Description: "Each as a field with its name"},
				"timeFrom": {Type: "string", Default: timeAuto, Label: "Time", Order: 6, Widget: registry.WidgetSelect, Options: []registry.Option{
					{Value: timeAuto, Label: "Of the message"}, {Value: timeValue, Label: "A value"}}},
				"time": {Type: "object", Label: "Value of the time", Order: 7, Widget: registry.WidgetTypedInput, Default: map[string]any{"type": "msg", "path": "payload.time"}, VisibleWhen: &registry.Condition{Property: "timeFrom", Values: []string{timeValue}},
					TypedInput: &registry.TypedInputOptions{Types: registry.ValueTypes, Default: "msg"}},
				"batch": {Type: "number", Default: float64(1), Min: base.FloatPtr(1), Max: base.FloatPtr(100000), Label: "Points at a time", Group: "Many messages", Order: 8, Widget: registry.WidgetNumber,
					Description: "More than 1: collect messages"},
				"waitMs": {Type: "number", Default: float64(1000), Min: base.FloatPtr(1), Label: "Wait at most", Group: "Many messages", Order: 9, Widget: registry.WidgetDuration, Unit: "ms",
					Description: "For more points, from the first one on"},
				"timeoutMs": {Type: "number", Default: float64(30000), Min: base.FloatPtr(1), Label: "Time limit", Group: "Many messages", Order: 10, Widget: registry.WidgetDuration, Unit: "ms",
					Description: "For the database to store the points"},
			},
			Required: []string{"database", "measurement"},
		}, 11, false),
		Help: "**Stores values in InfluxDB** and sends the message on when they are stored.\n\n" +
			"- A number, a text or a boolean in `msg.payload` becomes the field `value`. An object is one point: each property becomes a field with its name. An array is many points; they need different tags or times, otherwise they would replace each other.\n" +
			"- **Tags** say where a value comes from, such as the machine or the line. InfluxDB finds points by them quickly. A tag without a value is left out.\n" +
			"- **Fields** adds others or replaces these. A property that is a tag already is not stored as a field as well.\n\n" +
			"**Time**: *Of the message* takes `msg.payload.time`, then `msg.timestamp`, then the time the message came. Numbers are milliseconds since 1970; a text without a zone is UTC.\n\n" +
			"**One type for each field**: InfluxDB keeps the type of the first value and refuses others. Numbers are stored as floats unless you choose *Integer*. A property that is sometimes a text and sometimes a number needs an entry in *Fields* that says how to store it.\n\n" +
			"**Many messages**: with *Points at a time* the node collects messages and stores them together, which is many times faster. InfluxDB 3 takes about a second for each request, so there it is a must. If the database refuses a batch, only the messages with the bad points fail.\n\n" +
			"**Without gaps**: turn the buffer on. It keeps messages until they are stored and repeats them after an outage. Points with the same tags and the same time replace each other, so a message that comes twice does no harm. With a `queue` node in front and other nodes in between, set `msg.timestamp` before the queue.\n\n" + base.BufferHelp,
	})
	if err != nil {
		panic(err)
	}
}
