// Package sqlitedb provides the "sqlitedb" config node: one SQLite database,
// opened with the pure Go driver modernc.org/sqlite and shared by the sqlite
// nodes that name it.
package sqlitedb

import (
	"context"
	"database/sql"
	"fmt"
	"net/url"
	"regexp"
	"strings"
	"time"

	"modernc.org/sqlite"

	"github.com/GrimbiXcode/Go-RED/internal/hostguard"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/base"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

// Database is implemented by sqlitedb nodes (this package's Node).
type Database interface {
	// Query runs sql and returns the rows of its (last) result.
	Query(ctx context.Context, sql string, args ...any) ([]any, error)
	// Exec runs every statement of script.
	Exec(ctx context.Context, script string) error
	// Mode is the configured open mode: RWC, RW or RO.
	Mode() string
}

// Node holds the open database.
type Node struct {
	mode string
	db   *sql.DB
	// refused is why the server does not let flows use the file.
	refused error
}

var modes = map[string]string{"RWC": "rwc", "RW": "rw", "RO": "ro"}

// dsn is the driver's name for the database: a file: URI, so that the mode
// applies and no character of the path is read as an option.
func dsn(path, mode string) string {
	options := "_pragma=busy_timeout(5000)"
	if path == ":memory:" {
		return "file::memory:?" + options
	}
	return "file:" + (&url.URL{Path: path}).EscapedPath() + "?mode=" + modes[mode] + "&" + options
}

// SetConfig implements registry.Node. The file is opened by the first query.
func (n *Node) SetConfig(config map[string]any) error {
	c := base.Config(config)
	path := strings.TrimSpace(c.String("db", ""))
	if path == "" {
		return fmt.Errorf("sqlitedb: a database file is required")
	}
	n.mode = c.String("mode", "RWC")
	if modes[n.mode] == "" {
		return fmt.Errorf("sqlitedb: unknown mode %q", n.mode)
	}
	if path != ":memory:" {
		file, err := hostguard.File(path)
		if err != nil {
			// The queries fail, the rest of the flow runs.
			n.refused = fmt.Errorf("%s: %w", path, err)
			return nil
		}
		path = file
	}
	db, err := sql.Open("sqlite", dsn(path, n.mode))
	if err != nil {
		return fmt.Errorf("sqlitedb: %w", err)
	}
	// One connection, as in Node-RED: a transaction may span messages, and
	// a :memory: database belongs to its connection.
	db.SetMaxOpenConns(1)
	n.db = db
	return nil
}

// Mode implements Database.
func (n *Node) Mode() string { return n.mode }

// Exec implements Database.
func (n *Node) Exec(ctx context.Context, script string) error {
	conn, err := n.conn(ctx, script)
	if err != nil {
		return err
	}
	defer conn.Close()
	_, err = conn.ExecContext(ctx, script)
	return err
}

// vacuum matches the statement that rebuilds the database in place.
var vacuum = regexp.MustCompile(`(?i)^\s*vacuum\s*;?\s*$`)

const (
	limitAttached   = 7 // SQLITE_LIMIT_ATTACHED
	defaultAttached = 10
)

// conn returns the connection to run query on. Where flows only reach some
// files, SQL must not open others: ATTACH and VACUUM INTO are off. A plain
// VACUUM attaches a temporary database itself, so it is let through.
func (n *Node) conn(ctx context.Context, query string) (*sql.Conn, error) {
	if n.refused != nil {
		return nil, n.refused
	}
	conn, err := n.db.Conn(ctx)
	if err != nil || !hostguard.FilesRestricted() {
		return conn, err
	}
	limit := 0
	if vacuum.MatchString(query) {
		limit = defaultAttached
	}
	if _, err := sqlite.Limit(conn, limitAttached, limit); err != nil {
		_ = conn.Close()
		return nil, err
	}
	return conn, nil
}

// Query implements Database.
func (n *Node) Query(ctx context.Context, query string, args ...any) ([]any, error) {
	conn, err := n.conn(ctx, query)
	if err != nil {
		return nil, err
	}
	defer conn.Close()
	rows, err := conn.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	types, err := rows.ColumnTypes()
	if err != nil {
		return nil, err
	}
	out := []any{}
	values := make([]any, len(types))
	targets := make([]any, len(types))
	for i := range values {
		targets[i] = &values[i]
	}
	for rows.Next() {
		if err := rows.Scan(targets...); err != nil {
			return nil, err
		}
		row := make(map[string]any, len(types))
		for i, t := range types {
			row[t.Name()] = fromSQL(values[i], t.DatabaseTypeName())
		}
		out = append(out, row)
	}
	return out, rows.Err()
}

// fromSQL turns a column value into a message value. The driver reads the
// text of DATE, DATETIME and TIMESTAMP columns as a time; it becomes text
// again, in SQLite's own format.
func fromSQL(v any, declared string) any {
	switch v := v.(type) {
	case int64:
		return float64(v)
	case time.Time:
		layout := "2006-01-02 15:04:05.999999999"
		if declared == "DATE" && v.Equal(v.Truncate(24*time.Hour)) {
			layout = "2006-01-02"
		}
		if _, offset := v.Zone(); offset != 0 {
			layout += "-07:00"
		}
		return v.Format(layout)
	default:
		return v
	}
}

// Close implements registry.Closeable.
func (n *Node) Close() error {
	if n.db == nil {
		return nil
	}
	return n.db.Close()
}

func init() {
	err := registry.GetGlobalRegistry().RegisterFactory("sqlitedb", func() registry.Node { return &Node{} }, registry.NodeMetadata{
		ID:          "sqlitedb",
		Type:        "sqlitedb",
		Name:        "SQLite Database",
		Description: "A SQLite database file, shared by sqlite nodes",
		Category:    "config",
		Icon:        "database",
		Tags:        []string{"storage", "sql"},
		ConfigSchema: registry.Schema{
			Properties: map[string]registry.Property{
				"db": {
					Type: "string", Label: "Database", Order: 1, Widget: registry.WidgetText, Default: "",
					Placeholder: "/data/sensors.db",
					Description: ":memory: is lost on undeploy",
				},
				"mode": {
					Type: "string", Label: "Mode", Order: 2, Widget: registry.WidgetSelect, Default: "RWC",
					Options: []registry.Option{
						{Value: "RWC", Label: "Read, write, create"},
						{Value: "RW", Label: "Read, write"},
						{Value: "RO", Label: "Read only"},
					},
				},
			},
			Required: []string{"db"},
		},
		Help: "**A SQLite database.** The file is opened by the first query. `:memory:` keeps the data in memory until the flow is undeployed.\n\n" + base.FilesHelp + " Where it does, `ATTACH` and `VACUUM INTO` are off.",
	})
	if err != nil {
		panic(err)
	}
}
