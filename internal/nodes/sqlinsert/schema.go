package sqlinsert

import (
	"github.com/GrimbiXcode/Go-RED/internal/nodes/base"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/sqlconnection"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
	"github.com/GrimbiXcode/Go-RED/internal/sqldb"
)

// maxUnderWay is how many messages a buffer hands over at a time at most.
const maxUnderWay = 10000

func init() {
	err := registry.GetGlobalRegistry().RegisterFactory("sql insert", func() registry.Node { return &Node{} }, registry.NodeMetadata{
		ID:          "sql insert",
		Type:        "sql insert",
		Name:        "SQL insert",
		Description: "Adds rows to a table, many at a time if wanted",
		Category:    "storage",
		Icon:        "database",
		Tags:        []string{"sql", "database", "insert", "upsert", "batch", "historian", "postgres", "timescaledb", "mysql", "mariadb", "mssql", "sqlite"},
		Inputs:      []registry.Port{{ID: "input", Name: "Input", Description: "The values of a row, or an array of them", Required: true}},
		Outputs:     []registry.Port{{ID: "output", Name: "Output", Description: "The message, once its rows are stored"}},
		// A batch, not more: the next one must not overtake it.
		Buffer: base.Buffer(func(c base.Config) int { return max(1, min(c.Int("batch", 1), maxUnderWay)) }),
		ConfigSchema: base.AddBuffer(registry.Schema{
			Properties: map[string]registry.Property{
				"database": sqlconnection.Property(1),
				"table":    {Type: "string", Default: "", Label: "Table", Order: 2, Widget: registry.WidgetText, Placeholder: "readings"},
				"columns": {Type: "array", Default: []any{}, Label: "Columns", Order: 3, Widget: registry.WidgetList,
					Description: "With an array, msg.payload is one element of it",
					Items: &registry.Schema{Properties: map[string]registry.Property{
						"name":  {Type: "string", Default: "", Label: "Column", Order: 1, Widget: registry.WidgetText, Placeholder: "time"},
						"value": {Type: "object", Label: "Value", Order: 2, Widget: registry.WidgetTypedInput, Default: map[string]any{"type": "msg", "path": "payload"}, TypedInput: &registry.TypedInputOptions{Types: registry.ValueTypes, Default: "msg"}},
						"as":    sqlconnection.AsProperty(3),
					}}},
				"others": {Type: "boolean", Default: true, Label: "All properties of msg.payload", Order: 4, Widget: registry.WidgetBoolean,
					Description: "Each into the column with its name"},
				"conflict": {Type: "string", Default: sqldb.ConflictError, Label: "If a row exists already", Order: 5, Widget: registry.WidgetSelect, Options: []registry.Option{
					{Value: sqldb.ConflictError, Label: "Report an error"}, {Value: sqldb.ConflictIgnore, Label: "Keep it"}, {Value: sqldb.ConflictUpdate, Label: "Overwrite it"}}},
				"keys": {Type: "array", Default: []any{}, Label: "Columns of the key", Order: 6, Widget: registry.WidgetStringList, Placeholder: "time",
					VisibleWhen: &registry.Condition{Property: "conflict", Values: []string{sqldb.ConflictIgnore, sqldb.ConflictUpdate}}, Description: "What makes a row unique in the table"},
				"batch": {Type: "number", Default: float64(1), Min: base.FloatPtr(1), Max: base.FloatPtr(100000), Label: "Rows at a time", Group: "Many messages", Order: 7, Widget: registry.WidgetNumber,
					Description: "More than 1: collect messages"},
				"waitMs": {Type: "number", Default: float64(1000), Min: base.FloatPtr(1), Label: "Wait at most", Group: "Many messages", Order: 8, Widget: registry.WidgetDuration, Unit: "ms",
					Description: "For more rows, from the first one on"},
				"timeoutMs": {Type: "number", Default: float64(30000), Min: base.FloatPtr(1), Label: "Time limit", Group: "Many messages", Order: 9, Widget: registry.WidgetDuration, Unit: "ms",
					Description: "For the database to store the rows"},
			},
			Required: []string{"database", "table"},
		}, 10, false),
		Help: "**Adds rows to a table** and sends the message on when the database has stored them.\n\n" +
			"- An object in `msg.payload` is a row: each property goes into the column with its name. An array of objects is many rows.\n" +
			"- **Columns** adds others or replaces these, for example the column `time` with `msg.timestamp`, passed as *Date and time*. For the values, `msg.payload` is the element of the array.\n" +
			"- A property that is missing leaves the column to its default in the table; `null` is stored as `NULL`.\n\n" +
			"**Many messages**: with *Rows at a time* the node collects messages and stores them together, which is many times faster. The rows of a message are stored all or not at all. If the database refuses a batch, each message is stored on its own, so only the bad ones fail.\n\n" +
			"**Without gaps**: turn the buffer on. It keeps messages until they are stored and repeats them after an outage. A message can come twice then, so choose *Keep it* or *Overwrite it* and give the table a key.\n\n" + base.BufferHelp,
	})
	if err != nil {
		panic(err)
	}
}
