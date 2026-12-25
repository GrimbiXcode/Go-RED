// Package influxquery provides the "influxdb query" node: it runs a query and
// puts the rows into msg.payload. Values of messages reach InfluxDB only as
// parameters, never as a part of the query.
package influxquery

import (
	"context"
	"errors"
	"fmt"
	"math"
	"regexp"
	"strings"
	"time"

	"github.com/GrimbiXcode/Go-RED/internal/influx"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/base"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/influxconnection"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
	"github.com/GrimbiXcode/Go-RED/internal/typedvalue"
)

// How a parameter is passed.
const (
	asIs      = "auto"
	asTime    = "time"
	asInteger = "integer"
)

var validName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

type parameter struct {
	value typedvalue.Value
	as    string
}

// Node holds the configuration.
type Node struct {
	database   string
	query      influx.Query
	parameters map[string]parameter
	timeout    time.Duration
	reporter   base.Reporter
}

// SetConfig implements registry.Node.
func (n *Node) SetConfig(config map[string]any) error {
	c := base.Config(config)
	n.database, n.timeout = c.String("database", ""), c.Duration("timeoutMs", 30*time.Second)
	n.query = influx.Query{Language: influx.Language(c.String("language", string(influx.InfluxQL))), Text: c.String("query", ""), Most: c.Int("maxRows", 10000)}
	n.parameters = map[string]parameter{}
	switch {
	case n.database == "":
		return errors.New("influxdb query: a database is required")
	case strings.TrimSpace(n.query.Text) == "":
		return errors.New("influxdb query: the query is empty")
	case n.query.Most < 0 || n.timeout <= 0:
		return errors.New("influxdb query: the limits must be positive")
	}
	for _, raw := range c.Slice("parameters") {
		properties, _ := raw.(map[string]any)
		c := base.Config(properties)
		name := strings.TrimPrefix(strings.TrimSpace(c.String("name", "")), "$")
		p := parameter{value: base.ParseValue(properties["value"]), as: c.String("as", asIs)}
		if !validName.MatchString(name) {
			return fmt.Errorf("influxdb query: %q is no name for a parameter", name)
		}
		if _, twice := n.parameters[name]; twice {
			return fmt.Errorf("influxdb query: there are two parameters with the name %q", name)
		}
		if p.as != asIs && p.as != asTime && p.as != asInteger {
			return fmt.Errorf("influxdb query: parameter %s: unknown type %q", name, p.as)
		}
		if err := p.value.Validate(); err != nil {
			return fmt.Errorf("influxdb query: parameter %s: %w", name, err)
		}
		if used := regexp.MustCompile(regexp.QuoteMeta(n.prefix()+name) + `\b`); !used.MatchString(n.query.Text) {
			return fmt.Errorf("influxdb query: the query does not use the parameter %s%s", n.prefix(), name)
		}
		n.parameters[name] = p
	}
	return nil
}

// prefix is what stands before the name of a parameter in the query.
func (n *Node) prefix() string {
	if n.query.Language == influx.Flux {
		return "params."
	}
	return "$"
}

// ReceiveTimeout implements registry.TimeLimited.
func (n *Node) ReceiveTimeout() time.Duration { return n.timeout + 5*time.Second }

// Start implements registry.Starter: what cannot work shows at once.
func (n *Node) Start(ctx context.Context, _ registry.Output) error {
	db, _, err := influxconnection.Find(ctx, n.database)
	if err == nil && !db.Version().Speaks(n.query.Language) {
		err = fmt.Errorf("InfluxDB %s does not understand the language of the query", db.Version())
	}
	if err != nil {
		return fmt.Errorf("influxdb query: %w", err)
	}
	influxconnection.WarnTarget(ctx, db)
	return nil
}

// Receive implements registry.InputNode.
func (n *Node) Receive(ctx context.Context, msg registry.Msg, out registry.Output) error {
	db, rt, err := influxconnection.Find(ctx, n.database)
	if err != nil {
		return fmt.Errorf("influxdb query: %w", err)
	}
	query := n.query
	if query.Parameters, err = n.values(ctx, msg); err != nil {
		return registry.Permanent(fmt.Errorf("influxdb query: %w", err))
	}
	limited, cancel := context.WithTimeout(ctx, n.timeout)
	defer cancel()
	rows, err := db.Query(limited, query)
	if err != nil && limited.Err() == context.DeadlineExceeded {
		err = fmt.Errorf("no result after %s: %w", n.timeout, context.DeadlineExceeded)
	}
	n.reporter.Report(rt, fmt.Sprintf("%d rows", len(rows)), err, influxconnection.Short(err))
	if err != nil {
		return fmt.Errorf("influxdb query: %w", err)
	}
	msg["payload"] = rows
	out.Send(0, msg)
	return nil
}

// values are the parameters of the node and those in msg.params.
func (n *Node) values(ctx context.Context, msg registry.Msg) (map[string]any, error) {
	values := map[string]any{}
	add := func(name string, value any, as string) error {
		value, err := convert(value, as)
		if err != nil {
			return fmt.Errorf("parameter %s: %w", name, err)
		}
		values[name] = value
		return nil
	}
	given, _ := msg["params"].(map[string]any)
	for name, value := range given {
		if _, listed := n.parameters[name]; listed {
			continue
		}
		if err := add(name, value, asIs); err != nil {
			return nil, err
		}
	}
	resolver := base.Resolver(ctx, msg)
	for name, p := range n.parameters {
		value, err := p.value.Resolve(resolver)
		if err != nil {
			return nil, fmt.Errorf("parameter %s: %w", name, err)
		}
		if err := add(name, value, p.as); err != nil {
			return nil, err
		}
	}
	return values, nil
}

func convert(value any, as string) (any, error) {
	switch as {
	case asTime:
		return typedvalue.ToTime(value)
	case asInteger:
		if i, ok := value.(int64); ok {
			return i, nil
		}
		f, ok := base.ToReading(value)
		if !ok || f != math.Trunc(f) || math.Abs(f) > 1<<53 {
			return nil, fmt.Errorf("%s is not a whole number", base.Quoted(value))
		}
		return int64(f), nil
	}
	if value == nil {
		return nil, errors.New("there is no value")
	}
	return value, nil
}

func init() {
	err := registry.GetGlobalRegistry().RegisterFactory("influxdb query", func() registry.Node { return &Node{} }, registry.NodeMetadata{
		ID:          "influxdb query",
		Type:        "influxdb query",
		Name:        "InfluxDB query",
		Description: "Reads values from InfluxDB",
		Category:    "storage",
		Icon:        "database",
		Tags:        []string{"influxdb", "influx", "time series", "database", "influxql", "flux", "sql"},
		Inputs:      []registry.Port{{ID: "input", Name: "Input", Description: "Message that runs the query", Required: true}},
		Outputs:     []registry.Port{{ID: "output", Name: "Output", Description: "The message with the rows in msg.payload"}},
		ConfigSchema: registry.Schema{
			Properties: map[string]registry.Property{
				"database": influxconnection.Property(1),
				"language": {Type: "string", Default: string(influx.InfluxQL), Label: "Language", Order: 2, Widget: registry.WidgetSelect, Options: []registry.Option{
					{Value: string(influx.InfluxQL), Label: "InfluxQL (all versions)"}, {Value: string(influx.Flux), Label: "Flux (InfluxDB 2)"}, {Value: string(influx.SQL), Label: "SQL (InfluxDB 3)"}}},
				"query": {Type: "string", Default: "", Label: "Query", Order: 3, Widget: registry.WidgetCode, Language: "text",
					Placeholder: "SELECT mean(value) FROM temperature WHERE machine = $machine AND time > now() - 1h"},
				"parameters": {Type: "array", Default: []any{}, Label: "Parameters", Order: 4, Widget: registry.WidgetList,
					Description: "Others come from msg.params",
					Items: &registry.Schema{Properties: map[string]registry.Property{
						"name":  {Type: "string", Default: "", Label: "Name", Order: 1, Widget: registry.WidgetText, Placeholder: "machine"},
						"value": {Type: "object", Label: "Value", Order: 2, Widget: registry.WidgetTypedInput, Default: map[string]any{"type": "msg", "path": "payload"}, TypedInput: &registry.TypedInputOptions{Types: registry.ValueTypes, Default: "msg"}},
						"as": {Type: "string", Default: asIs, Label: "Pass as", Order: 3, Widget: registry.WidgetSelect, Options: []registry.Option{
							{Value: asIs, Label: "It is"}, {Value: asTime, Label: "Date and time"}, {Value: asInteger, Label: "Integer"}}},
					}}},
				"maxRows": {Type: "number", Default: float64(10000), Min: base.FloatPtr(0), Label: "Rows at most", Order: 5, Widget: registry.WidgetNumber,
					Description: "More are an error; 0: no limit"},
				"timeoutMs": {Type: "number", Default: float64(30000), Min: base.FloatPtr(1), Label: "Time limit", Order: 6, Widget: registry.WidgetDuration, Unit: "ms"},
			},
			Required: []string{"database", "query"},
		},
		Help: "**Reads from InfluxDB** and puts the rows into `msg.payload`, an array of objects. Times are texts like `2026-01-31T12:00:00Z`.\n\n" +
			"**Languages**: every version understands InfluxQL. Flux is for InfluxDB 2, SQL for InfluxDB 3. In InfluxQL and Flux `_measurement` is the name of the measurement.\n\n" +
			"**Values are parameters**: `$name` in InfluxQL and SQL, `params.name` in Flux. They come from the list of the node or from `msg.params`. The query itself never comes from a message: that is how strangers get their own query into a database.\n\n" +
			"- *Date and time* takes milliseconds since 1970, as in `msg.timestamp`, or a text.\n" +
			"- Flux is strict about numbers: `limit(n: params.n)` needs *Integer*.\n\n" +
			"**Flux** gives a row for each field. `pivot` puts the fields of a point into one:\n\n" +
			"```\nfrom(bucket: \"plant\")\n  |> range(start: -1h)\n  |> filter(fn: (r) => r.machine == params.machine)\n  |> pivot(rowKey: [\"_time\"], columnKey: [\"_field\"], valueColumn: \"_value\")\n```",
	})
	if err != nil {
		panic(err)
	}
}
