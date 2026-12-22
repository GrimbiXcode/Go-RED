// Package sqlitenode provides the "sqlite" node: it runs SQL on a sqlitedb
// config node and puts the rows into msg.payload.
package sqlitenode

import (
	"context"
	"database/sql"
	"fmt"
	"math"
	"strings"

	"github.com/GrimbiXcode/Go-RED/internal/nodes/base"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/sqlitedb"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

// Where the SQL comes from.
const (
	fromTopic = "msg.topic"
	fixed     = "fixed"
	prepared  = "prepared"
	batch     = "batch"
)

// Node holds the configuration.
type Node struct {
	db, source, sql string
}

// SetConfig implements registry.Node.
func (n *Node) SetConfig(config map[string]any) error {
	c := base.Config(config)
	n.db, n.source, n.sql = c.String("mydb", ""), c.String("sqlquery", fromTopic), c.String("sql", "")
	if n.db == "" {
		return fmt.Errorf("sqlite: a database is required")
	}
	switch n.source {
	case fromTopic, batch:
	case fixed, prepared:
		if strings.TrimSpace(n.sql) == "" {
			return fmt.Errorf("sqlite: the SQL statement is empty")
		}
	default:
		return fmt.Errorf("sqlite: unknown query type %q", n.source)
	}
	return nil
}

// Receive implements registry.InputNode.
func (n *Node) Receive(ctx context.Context, msg registry.Msg, out registry.Output) error {
	rt, ok := base.Runtime(ctx)
	if !ok {
		return fmt.Errorf("sqlite: no runtime available")
	}
	node, _ := rt.GetNode(n.db)
	db, ok := node.(sqlitedb.Database)
	if !ok {
		return fmt.Errorf("sqlite: database config node %q not found", n.db)
	}
	if _, ok := msg["extension"]; ok {
		return fmt.Errorf("sqlite: loading SQLite extensions (msg.extension) is not supported")
	}
	payload, err := n.run(ctx, db, msg)
	if err != nil {
		rt.Status(registry.Status{Fill: "red", Shape: "dot", Text: "error"})
		return fmt.Errorf("sqlite: %w", err)
	}
	rt.Status(registry.Status{Fill: "green", Shape: "dot", Text: db.Mode()})
	msg["payload"] = payload
	out.Send(0, msg)
	return nil
}

func (n *Node) run(ctx context.Context, db sqlitedb.Database, msg registry.Msg) ([]any, error) {
	query := n.sql
	if n.source == fromTopic || n.source == batch {
		query, _ = msg["topic"].(string)
		if strings.TrimSpace(query) == "" {
			return nil, fmt.Errorf("msg.topic must hold the SQL statement")
		}
	}
	var args []any
	var err error
	switch n.source {
	case batch:
		return []any{}, db.Exec(ctx, query)
	case prepared:
		if msg["params"] == nil {
			return nil, fmt.Errorf("msg.params is missing")
		}
		args, err = arguments(query, msg["params"])
	case fromTopic:
		if list, ok := msg["payload"].([]any); ok && strings.ContainsAny(query, "$?") {
			args, err = arguments(query, list)
		}
	}
	if err != nil {
		return nil, err
	}
	return db.Query(ctx, query, args...)
}

// arguments are the values for the parameters of query: an object names
// them (with or without the $, : or @), an array lists them in the order
// in which they first appear.
func arguments(query string, params any) ([]any, error) {
	var args []any
	switch params := params.(type) {
	case map[string]any:
		for name, v := range params {
			value, err := toSQL(v)
			if err != nil {
				return nil, fmt.Errorf("parameter %s: %w", name, err)
			}
			args = append(args, sql.Named(strings.TrimLeft(name, "$:@"), value))
		}
	case []any:
		names := parameterNames(query)
		for i, v := range params {
			value, err := toSQL(v)
			if err != nil {
				return nil, fmt.Errorf("parameter %d: %w", i+1, err)
			}
			if i < len(names) {
				value = sql.Named(names[i], value)
			}
			args = append(args, value)
		}
	default:
		return nil, fmt.Errorf("the parameters must be an object or an array")
	}
	return args, nil
}

// toSQL is the reverse of what a query returns; whole numbers are bound as
// integers, as JavaScript drivers do.
func toSQL(v any) (any, error) {
	switch v := v.(type) {
	case nil, string, []byte, bool, int, int64:
		return v, nil
	case float64:
		if v == math.Trunc(v) && math.Abs(v) < 1<<53 {
			return int64(v), nil
		}
		return v, nil
	default:
		return nil, fmt.Errorf("an object or array cannot be stored in a column; convert it to JSON first")
	}
}

// parameterNames lists the named parameters ($a, :a, @a) of query in the
// order of their first use, skipping strings, quoted names and comments.
func parameterNames(query string) []string {
	var names []string
	seen := map[string]bool{}
	for i := 0; i < len(query); i++ {
		skipTo := ""
		switch c := query[i]; {
		case c == '\'' || c == '"' || c == '`':
			skipTo = string(c)
		case c == '[':
			skipTo = "]"
		case strings.HasPrefix(query[i:], "--"):
			skipTo = "\n"
		case strings.HasPrefix(query[i:], "/*"):
			skipTo = "*/"
			i++
		case c == '$' || c == ':' || c == '@':
			end := i + 1
			for end < len(query) && isNameByte(query[end]) {
				end++
			}
			name := query[i+1 : end]
			if name != "" && (name[0] < '0' || name[0] > '9') && !seen[name] {
				seen[name] = true
				names = append(names, name)
			}
			i = end - 1
		}
		if skipTo != "" {
			end := strings.Index(query[i+1:], skipTo)
			if end < 0 {
				break
			}
			i += end + len(skipTo)
		}
	}
	return names
}

func isNameByte(c byte) bool {
	return c == '_' || c >= '0' && c <= '9' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= 0x80
}

func init() {
	err := registry.GetGlobalRegistry().RegisterFactory("sqlite", func() registry.Node { return &Node{} }, registry.NodeMetadata{
		ID:          "sqlite",
		Type:        "sqlite",
		Name:        "SQLite",
		Description: "Runs SQL on a SQLite database",
		Category:    "storage",
		Icon:        "database",
		Tags:        []string{"storage", "sql", "database"},
		Inputs:      []registry.Port{{ID: "input", Name: "Input", Description: "Message that runs the statement", Required: true}},
		Outputs:     []registry.Port{{ID: "output", Name: "Output", Description: "The message with the rows in msg.payload", Required: true}},
		ConfigSchema: registry.Schema{
			Properties: map[string]registry.Property{
				"mydb": {
					Type: "string", Label: "Database", Order: 1, Widget: registry.WidgetNodeSelect, Default: "", NodeTypes: []string{"sqlitedb"},
				},
				"sqlquery": {
					Type: "string", Label: "SQL", Order: 2, Widget: registry.WidgetSelect, Default: fromTopic,
					Options: []registry.Option{
						{Value: fromTopic, Label: "From msg.topic"},
						{Value: fixed, Label: "Fixed statement"},
						{Value: prepared, Label: "Prepared statement (msg.params)"},
						{Value: batch, Label: "Batch from msg.topic (no result)"},
					},
				},
				"sql": {
					Type: "string", Label: "Statement", Order: 3, Widget: registry.WidgetCode, Language: "text", Default: "",
					Placeholder: "SELECT * FROM readings WHERE sensor = $sensor",
					VisibleWhen: &registry.Condition{Property: "sqlquery", Values: []string{fixed, prepared}},
				},
			},
			Required: []string{"mydb"},
		},
		Help: "**Runs SQL** and puts the rows into `msg.payload`, an array of objects (empty for statements without a result).\n\n" +
			"- *From msg.topic*: if `msg.payload` is an array, its values fill the parameters (`$a`, `?`) in order.\n" +
			"- *Prepared statement*: `msg.params` holds the parameters, `{\"$sensor\": \"a\"}` or an array. Use this for values from outside; never build SQL out of them.\n" +
			"- *Batch*: runs all statements in `msg.topic`; `msg.payload` is an empty array.\n\n" +
			"Text in `DATE`, `DATETIME` and `TIMESTAMP` columns is returned as `YYYY-MM-DD HH:MM:SS`; `CAST(col AS TEXT)` returns it as stored.",
	})
	if err != nil {
		panic(err)
	}
}
