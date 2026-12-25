// Package sqlinsert provides the "sql insert" node: it adds rows to a table,
// many messages at a time if wanted. A message is done when the database has
// stored its rows, so that a queue node in front keeps it until then.
package sqlinsert

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/GrimbiXcode/Go-RED/internal/nodes/base"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/sqlconnection"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
	"github.com/GrimbiXcode/Go-RED/internal/sqldb"
	"github.com/GrimbiXcode/Go-RED/internal/typedvalue"
)

// stopWait is how long a stopping flow waits for the last rows.
const stopWait = 2 * time.Second

var errStopped = errors.New("sql insert: the flow stopped before the rows were stored")

type column struct {
	name  string
	value typedvalue.Value
	as    string
}

// pending is a message whose rows are not stored yet.
type pending struct {
	msg  registry.Msg
	rows []sqldb.Row
	done func(error)
}

// Node holds the configuration and the messages that wait.
type Node struct {
	database string
	insert   sqldb.Insert
	columns  []column
	named    map[string]bool // the names of columns
	others   bool
	batch    int
	wait     time.Duration
	timeout  time.Duration
	buffered bool // there is a buffer in front (base.Buffer)
	reporter base.Reporter

	full chan struct{} // there are enough rows
	mu   sync.Mutex
	held []pending
	rows int
	// since is when the first of held came.
	since  time.Time
	closed bool
}

// SetConfig implements registry.Node.
func (n *Node) SetConfig(config map[string]any) error {
	c := base.Config(config)
	n.database, n.others = c.String("database", ""), c.Bool("others", true)
	n.insert = sqldb.Insert{Table: strings.TrimSpace(c.String("table", "")), Conflict: c.String("conflict", sqldb.ConflictError), Keys: base.TrimmedList(c.StringSlice("keys"))}
	n.buffered = c.Buffered()
	n.batch, n.wait, n.timeout = c.Int("batch", 1), c.Duration("waitMs", time.Second), c.Duration("timeoutMs", 30*time.Second)
	n.full, n.named, n.columns = make(chan struct{}, 1), map[string]bool{}, nil
	switch {
	case n.database == "":
		return fmt.Errorf("sql insert: a database is required")
	case n.insert.Table == "" || strings.Contains("."+n.insert.Table+".", ".."):
		return fmt.Errorf("sql insert: a table is required")
	case n.batch < 1 || n.wait <= 0 || n.timeout <= 0:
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
	if n.batch > 1 && len(rows) > 0 {
		return n.hold(ctx, pending{msg: msg, rows: rows})
	}
	if len(rows) > 0 {
		err = n.store(ctx, db, rows)
		n.report(rt, len(rows), err)
		if err != nil {
			return sqldb.Marked(fmt.Errorf("sql insert: %w", err))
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

// hold keeps a message until enough rows have come or the time is up.
func (n *Node) hold(ctx context.Context, p pending) error {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.closed {
		return errStopped
	}
	p.done = registry.Defer(ctx)
	if len(n.held) == 0 {
		n.since = time.Now()
	}
	n.held = append(n.held, p)
	n.rows += len(p.rows)
	if n.rows >= n.batch || len(n.held) == 1 {
		select {
		case n.full <- struct{}{}:
		default:
		}
	}
	return nil
}

// take returns the messages to store now, or how long to wait for more.
func (n *Node) take(all bool) ([]pending, time.Duration) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if len(n.held) == 0 {
		return nil, time.Hour
	}
	if left := n.wait - time.Since(n.since); left > 0 && n.rows < n.batch && !all {
		return nil, left
	}
	count, rows := 0, 0
	for count < len(n.held) && (count == 0 || rows+len(n.held[count].rows) <= n.batch) {
		rows += len(n.held[count].rows)
		count++
	}
	batch := n.held[:count:count]
	n.held = n.held[count:]
	n.rows -= rows
	return batch, 0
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
	if n.batch == 1 {
		return nil
	}
	// What is there when the flow stops does not have to get lost.
	late, cancel := context.WithCancel(context.WithoutCancel(ctx))
	defer cancel()
	defer context.AfterFunc(ctx, func() { time.AfterFunc(stopWait, cancel) })()
	timer := time.NewTimer(time.Hour)
	defer timer.Stop()
	for late.Err() == nil {
		stopping := ctx.Err() != nil
		batch, wait := n.take(stopping)
		if len(batch) > 0 {
			n.storeBatch(late, db, rt, batch, out)
			continue
		}
		if stopping {
			break
		}
		timer.Reset(wait)
		select {
		case <-ctx.Done():
		case <-n.full:
		case <-timer.C:
		}
	}
	return nil
}

// storeBatch stores the rows of all messages. If the database refuses them,
// every message is stored on its own, so that a bad one does not take the
// others with it.
func (n *Node) storeBatch(ctx context.Context, db sqldb.Database, rt *registry.NodeRuntime, batch []pending, out registry.Output) {
	var rows []sqldb.Row
	for _, p := range batch {
		rows = append(rows, p.rows...)
	}
	err := n.store(ctx, db, rows)
	apart := len(batch) > 1 && err != nil && sqldb.Refused(err)
	if !apart {
		n.report(rt, len(rows), err)
	}
	for _, p := range batch {
		// With a buffer the messages behind one that comes again must wait.
		if apart && (err == nil || !n.buffered || sqldb.Refused(err)) {
			err = n.store(ctx, db, p.rows)
			n.report(rt, len(p.rows), err)
		}
		if err != nil {
			p.done(sqldb.Marked(fmt.Errorf("sql insert: %w", err)))
			continue
		}
		out.Send(0, p.msg)
		p.done(nil)
	}
}

// Close implements registry.Closeable.
func (n *Node) Close() error {
	n.mu.Lock()
	held := n.held
	n.held, n.rows, n.closed = nil, 0, true
	n.mu.Unlock()
	for _, p := range held {
		p.done(errStopped)
	}
	return nil
}
