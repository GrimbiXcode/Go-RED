// Package sqlinsert provides the "sql insert" node: it adds rows to a table,
// many messages at a time if wanted. A message is done when the database has
// stored its rows, so that a queue node in front keeps it until then.
package sqlinsert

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

type column struct {
	name  string
	value typedvalue.Value
	as    string
}

// pending is a message whose rows are not stored yet.
type pending struct {
	msg  registry.Msg
	rows []sqldb.Row
}

// Node holds the configuration and the messages that wait.
type Node struct {
	database string
	insert   sqldb.Insert
	columns  []column
	named    map[string]bool // the names of columns
	others   bool
	timeout  time.Duration
	reporter base.Reporter
	held     base.Batch[pending]
}

// SetConfig implements registry.Node.
func (n *Node) SetConfig(config map[string]any) error {
	c := base.Config(config)
	n.database, n.others = c.String("database", ""), c.Bool("others", true)
	n.insert = sqldb.Insert{Table: strings.TrimSpace(c.String("table", "")), Conflict: c.String("conflict", sqldb.ConflictError), Keys: base.TrimmedList(c.StringSlice("keys"))}
	n.held.Size, n.held.Wait, n.timeout = c.Int("batch", 1), c.Duration("waitMs", time.Second), c.Duration("timeoutMs", 30*time.Second)
	n.held.Refused, n.held.Failed = sqldb.Refused, failed
	n.named, n.columns = map[string]bool{}, nil
	switch {
	case n.database == "":
		return fmt.Errorf("sql insert: a database is required")
	case n.insert.Table == "" || strings.Contains("."+n.insert.Table+".", ".."):
		return fmt.Errorf("sql insert: a table is required")
	case n.held.Size < 1 || n.held.Wait <= 0 || n.timeout <= 0:
		return fmt.Errorf("sql insert: the number of rows and the times must be positive")
	}
	for _, item := range c.Slice("columns") {
		fields, _ := item.(map[string]any)
		col := column{name: strings.TrimSpace(base.Config(fields).String("name", "")), value: base.ParseValue(fields["value"]), as: base.Config(fields).String("as", sqldb.AsIs)}
		if col.name == "" {
			return fmt.Errorf("sql insert: a column has no name")
		}
		if n.named[col.name] {
			return fmt.Errorf("sql insert: the column %q is there twice", col.name)
		}
		if err := cmp.Or(col.value.Validate(), sqldb.CheckAs(col.as)); err != nil {
			return fmt.Errorf("sql insert: column %s: %w", col.name, err)
		}
		n.named[col.name] = true
		n.columns = append(n.columns, col)
	}
	if len(n.columns) == 0 && !n.others {
		return fmt.Errorf("sql insert: a column is required")
	}
	return nil
}

func failed(err error) error { return sqldb.Marked(fmt.Errorf("sql insert: %w", err)) }

// ReceiveTimeout implements registry.TimeLimited.
func (n *Node) ReceiveTimeout() time.Duration { return n.timeout + 5*time.Second }

// Receive implements registry.InputNode.
func (n *Node) Receive(ctx context.Context, msg registry.Msg, out registry.Output) error {
	db, rt, err := sqlconnection.Find(ctx, n.database)
	if err != nil {
		return fmt.Errorf("sql insert: %w", err)
	}
	rows, err := n.rowsOf(ctx, db.Dialect(), msg)
	if err != nil {
		return registry.Permanent(fmt.Errorf("sql insert: %w", err))
	}
	if n.held.Size > 1 && len(rows) > 0 {
		return n.held.Add(ctx, pending{msg, rows}, len(rows))
	}
	if len(rows) > 0 {
		err = n.store(ctx, db, rows)
		n.report(rt, len(rows), err)
		if err != nil {
			return failed(err)
		}
	}
	out.Send(0, msg)
	return nil
}

// rowsOf makes the rows of a message: one for each element of an array in
// msg.payload, or one. For the values of the columns msg.payload is the
// element.
func (n *Node) rowsOf(ctx context.Context, d sqldb.Dialect, msg registry.Msg) ([]sqldb.Row, error) {
	list, ok := msg["payload"].([]any)
	if !ok {
		row, err := n.row(ctx, d, msg)
		if err != nil {
			return nil, err
		}
		return []sqldb.Row{row}, nil
	}
	rows := make([]sqldb.Row, 0, len(list))
	one := make(registry.Msg, len(msg))
	for k, v := range msg {
		one[k] = v
	}
	for i, element := range list {
		one["payload"] = element
		row, err := n.row(ctx, d, one)
		if err != nil {
			return nil, fmt.Errorf("row %d: %w", i+1, err)
		}
		rows = append(rows, row)
	}
	return rows, nil
}

func (n *Node) row(ctx context.Context, d sqldb.Dialect, msg registry.Msg) (sqldb.Row, error) {
	row := sqldb.Row{}
	valueOf, propertyOf := base.Resolvers(ctx, msg)
	for _, c := range n.columns {
		if c.value.Type == typedvalue.TypeMsg {
			// Nothing there is not the same as null: the table decides.
			if _, there := (typedvalue.PropertyRef{Type: typedvalue.TypeMsg, Path: c.value.Value}).Get(propertyOf); !there {
				continue
			}
		}
		value, err := c.value.Resolve(valueOf)
		if err == nil {
			value, err = d.Argument(value, c.as)
		}
		if err != nil {
			return nil, fmt.Errorf("column %s: %w", c.name, err)
		}
		row[c.name] = value
	}
	if n.others {
		properties, _ := msg["payload"].(map[string]any)
		for name, value := range properties {
			if n.named[name] {
				continue
			}
			value, err := d.Argument(value, sqldb.AsIs)
			if err != nil {
				return nil, fmt.Errorf("column %s: %w", name, err)
			}
			row[name] = value
		}
	}
	if len(row) == 0 {
		return nil, fmt.Errorf("the message has no values for the table")
	}
	return row, nil
}

func (n *Node) store(ctx context.Context, db sqldb.Database, rows []sqldb.Row) error {
	limited, cancel := context.WithTimeout(ctx, n.timeout)
	defer cancel()
	conn, err := db.Conn(limited, "")
	if err == nil {
		err = n.insert.Run(limited, conn, db.Dialect(), rows)
		_ = conn.Close()
	}
	if err != nil && limited.Err() == context.DeadlineExceeded {
		err = fmt.Errorf("no answer after %s; the rows may have been stored: %w", n.timeout, context.DeadlineExceeded)
	}
	return err
}

func (n *Node) report(rt *registry.NodeRuntime, rows int, err error) {
	n.reporter.Report(rt, fmt.Sprintf("%d rows stored", rows), err, sqlconnection.Short(err))
}

// Start implements registry.Starter: it stores the rows that wait.
func (n *Node) Start(ctx context.Context, out registry.Output) error {
	db, rt, err := sqlconnection.Find(ctx, n.database)
	if err == nil {
		err = n.insert.Check(db.Dialect())
	}
	if err != nil {
		return fmt.Errorf("sql insert: %w", err)
	}
	sqlconnection.WarnTarget(ctx, db)
	if n.held.Size == 1 {
		return nil
	}
	n.held.Store = func(ctx context.Context, batch []pending) error {
		var rows []sqldb.Row
		for _, p := range batch {
			rows = append(rows, p.rows...)
		}
		err := n.store(ctx, db, rows)
		if len(batch) == 1 || !sqldb.Refused(err) { // otherwise it is not the last word
			n.report(rt, len(rows), err)
		}
		return err
	}
	n.held.Stored = func(p pending) { out.Send(0, p.msg) }
	n.held.Run(ctx)
	return nil
}

// Close implements registry.Closeable.
func (n *Node) Close() error {
	n.held.Close()
	return nil
}
