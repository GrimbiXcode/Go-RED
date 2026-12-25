// Package sqlquery provides the "sql query" node: it runs a statement on a
// database and puts the rows into msg.payload. Values reach the database only
// as parameters, never as a part of the statement.
package sqlquery

import (
	"cmp"
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/GrimbiXcode/Go-RED/internal/nodes/base"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/sqlconnection"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
	"github.com/GrimbiXcode/Go-RED/internal/sqldb"
	"github.com/GrimbiXcode/Go-RED/internal/typedvalue"
)

type parameter struct {
	value typedvalue.Value
	as    string
}

// Node holds the configuration.
type Node struct {
	database   string
	statement  string
	parameters map[string]parameter
	most       int
	timeout    time.Duration
	reporter   base.Reporter
}

// SetConfig implements registry.Node.
func (n *Node) SetConfig(config map[string]any) error {
	c := base.Config(config)
	n.database, n.statement = c.String("database", ""), c.String("sql", "")
	n.most, n.timeout = c.Int("maxRows", 10000), c.Duration("timeoutMs", 30*time.Second)
	n.parameters = map[string]parameter{}
	switch {
	case n.database == "":
		return fmt.Errorf("sql query: a database is required")
	case strings.TrimSpace(n.statement) == "":
		return fmt.Errorf("sql query: the SQL statement is empty")
	case n.most < 0 || n.timeout <= 0:
		return fmt.Errorf("sql query: the limits must be positive")
	}
	for _, item := range c.Slice("parameters") {
		fields, _ := item.(map[string]any)
		name := strings.TrimPrefix(strings.TrimSpace(base.Config(fields).String("name", "")), ":")
		if name == "" {
			return fmt.Errorf("sql query: a parameter has no name")
		}
		if _, twice := n.parameters[name]; twice {
			return fmt.Errorf("sql query: there are two parameters with the name %q", name)
		}
		p := parameter{value: base.ParseValue(fields["value"]), as: base.Config(fields).String("as", sqldb.AsIs)}
		if err := cmp.Or(p.value.Validate(), sqldb.CheckAs(p.as)); err != nil {
			return fmt.Errorf("sql query: parameter %s: %w", name, err)
		}
		n.parameters[name] = p
	}
	return nil
}

// ReceiveTimeout implements registry.TimeLimited.
func (n *Node) ReceiveTimeout() time.Duration { return n.timeout + 5*time.Second }

// Start implements registry.Starter: what cannot work shows at once.
func (n *Node) Start(ctx context.Context, _ registry.Output) error {
	db, _, err := sqlconnection.Find(ctx, n.database)
	if err == nil {
		var st sqldb.Statement
		if st, err = db.Dialect().Parse(n.statement); err == nil {
			err = n.unused(st)
		}
	}
	if err != nil {
		return fmt.Errorf("sql query: %w", err)
	}
	sqlconnection.WarnTarget(ctx, db)
	return nil
}

func (n *Node) unused(st sqldb.Statement) error {
	used := map[string]bool{}
	for _, name := range st.Names {
		used[name] = true
	}
	for name := range n.parameters {
		if !used[name] {
			return fmt.Errorf("the statement does not use the parameter %q", name)
		}
	}
	return nil
}

// Receive implements registry.InputNode.
func (n *Node) Receive(ctx context.Context, msg registry.Msg, out registry.Output) error {
	db, rt, err := sqlconnection.Find(ctx, n.database)
	if err != nil {
		return fmt.Errorf("sql query: %w", err)
	}
	st, err := db.Dialect().Parse(n.statement)
	if err != nil {
		return fmt.Errorf("sql query: %w", err)
	}
	args, err := n.arguments(ctx, db.Dialect(), st, msg)
	if err != nil {
		return registry.Permanent(fmt.Errorf("sql query: %w", err))
	}
	limited, cancel := context.WithTimeout(ctx, n.timeout)
	defer cancel()
	rows, changed, err := n.run(limited, db, st, args)
	if err != nil && limited.Err() == context.DeadlineExceeded {
		err = fmt.Errorf("no result after %s; the database may have carried out the statement: %w", n.timeout, context.DeadlineExceeded)
	}
	text := fmt.Sprintf("%d rows", len(rows))
	if st.Counts {
		text = fmt.Sprintf("%d changed", changed)
	}
	n.reporter.Report(rt, text, err, sqlconnection.Short(err))
	if err != nil {
		return sqldb.Marked(fmt.Errorf("sql query: %w", err))
	}
	msg["payload"] = rows
	delete(msg, "changed")
	if st.Counts {
		msg["changed"] = float64(changed)
	}
	out.Send(0, msg)
	return nil
}

func (n *Node) run(ctx context.Context, db sqldb.Database, st sqldb.Statement, args []any) ([]any, int64, error) {
	conn, err := db.Conn(ctx, st.SQL)
	if err != nil {
		return nil, 0, err
	}
	defer conn.Close()
	if st.Counts {
		result, err := conn.ExecContext(ctx, st.SQL, args...)
		if err != nil {
			return nil, 0, err
		}
		changed, _ := result.RowsAffected() // 0 where there is no number
		return []any{}, changed, nil
	}
	rows, err := conn.QueryContext(ctx, st.SQL, args...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	out, err := db.Dialect().Rows(rows, n.most)
	if err != nil {
		return nil, 0, err
	}
	// SQL Server runs several statements at once. An error of a later one
	// only shows when the results before it have been read.
	for rows.NextResultSet() {
		for rows.Next() {
		}
	}
	return out, 0, rows.Err()
}

// arguments finds the values of the parameters: in the list of the node, in
// msg.params, in msg.payload.
func (n *Node) arguments(ctx context.Context, d sqldb.Dialect, st sqldb.Statement, msg registry.Msg) ([]any, error) {
	resolver := base.Resolver(ctx, msg)
	args := make([]any, len(st.Names))
	for i, name := range st.Names {
		var value any
		p, listed := n.parameters[name]
		if listed {
			var err error
			if value, err = p.value.Resolve(resolver); err != nil {
				return nil, fmt.Errorf("parameter %s: %w", name, err)
			}
		} else {
			found := false
			for _, from := range []string{"params", "payload"} {
				values, _ := msg[from].(map[string]any)
				if value, found = values[name]; found {
					break
				}
			}
			if !found {
				return nil, fmt.Errorf("there is no value for :%s in the parameters of the node, msg.params or msg.payload", name)
			}
		}
		arg, err := d.Argument(value, p.as)
		if err != nil {
			return nil, fmt.Errorf("parameter %s: %w", name, err)
		}
		args[i] = arg
	}
	return args, nil
}

func init() {
	err := registry.GetGlobalRegistry().RegisterFactory("sql query", func() registry.Node { return &Node{} }, registry.NodeMetadata{
		ID:          "sql query",
		Type:        "sql query",
		Name:        "SQL query",
		Description: "Runs a statement on a SQL database",
		Category:    "storage",
		Icon:        "database",
		Tags:        []string{"sql", "database", "select", "postgres", "timescaledb", "mysql", "mariadb", "mssql", "sqlite"},
		Inputs:      []registry.Port{{ID: "input", Name: "Input", Description: "Message that runs the statement", Required: true}},
		Outputs:     []registry.Port{{ID: "output", Name: "Output", Description: "The message with the rows in msg.payload"}},
		Buffer:      base.Buffer(func(base.Config) int { return 1 }),
		ConfigSchema: base.AddBuffer(registry.Schema{
			Properties: map[string]registry.Property{
				"database": sqlconnection.Property(1),
				"sql": {Type: "string", Default: "", Label: "Statement", Order: 2, Widget: registry.WidgetCode, Language: "text",
					Placeholder: "SELECT * FROM readings WHERE machine = :machine"},
				"parameters": {Type: "array", Default: []any{}, Label: "Parameters", Order: 3, Widget: registry.WidgetList,
					Description: "Others come from msg.params or msg.payload",
					Items: &registry.Schema{Properties: map[string]registry.Property{
						"name":  {Type: "string", Default: "", Label: "Name", Order: 1, Widget: registry.WidgetText, Placeholder: "machine"},
						"value": {Type: "object", Label: "Value", Order: 2, Widget: registry.WidgetTypedInput, Default: map[string]any{"type": "msg", "path": "payload"}, TypedInput: &registry.TypedInputOptions{Types: registry.ValueTypes, Default: "msg"}},
						"as":    sqlconnection.AsProperty(3),
					}}},
				"maxRows": {Type: "number", Default: float64(10000), Min: base.FloatPtr(0), Label: "Rows at most", Order: 4, Widget: registry.WidgetNumber,
					Description: "More are an error; 0: no limit"},
				"timeoutMs": {Type: "number", Default: float64(30000), Min: base.FloatPtr(1), Label: "Time limit", Order: 5, Widget: registry.WidgetDuration, Unit: "ms"},
			},
			Required: []string{"database", "sql"},
		}, 6, false),
		Help: "**Runs a SQL statement** and puts the rows into `msg.payload`, an array of objects. A statement that changes rows gives an empty array, and `msg.changed` is their number.\n\n" +
			"**Values are parameters**, written as `:name` for every database. A name is looked up in the list of the node, then in `msg.params`, then in `msg.payload`. The statement itself never comes from a message: that is how strangers get their SQL into a database.\n\n" +
			"- Objects and arrays are passed as JSON.\n" +
			"- *Date and time* takes milliseconds since 1970, as in `msg.timestamp`, or a text. A text without a zone is UTC.\n" +
			"- PostgreSQL may need the type of a parameter: `:since::timestamptz`.\n\n" +
			"Times in the result are texts like `2026-01-31T12:00:00Z`; columns without a zone have no `Z`. Decimal numbers arrive as numbers: cast them to text if every digit counts.\n\n" +
			"SQL Server can run several statements at once: the first result counts, an error in any of them fails the message.\n\n" +
			"A failed statement is not repeated by itself. To store many readings use `sql insert`.\n\n" + base.BufferHelp,
	})
	if err != nil {
		panic(err)
	}
}
