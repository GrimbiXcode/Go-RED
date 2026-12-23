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

	"modernc.org/sqlite"

	"github.com/GrimbiXcode/Go-RED/internal/hostguard"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/base"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
	"github.com/GrimbiXcode/Go-RED/internal/sqldb"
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
	conn, err := n.Conn(ctx, script)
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

// Dialect implements sqldb.Database.
func (n *Node) Dialect() sqldb.Dialect { return sqldb.SQLite }

// Conn implements sqldb.Database. Where flows only reach some
// files, SQL must not open others: ATTACH and VACUUM INTO are off. A plain
// VACUUM attaches a temporary database itself, so it is let through.
func (n *Node) Conn(ctx context.Context, query string) (*sql.Conn, error) {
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
	conn, err := n.Conn(ctx, query)
	if err != nil {
		return nil, err
	}
	defer conn.Close()
	rows, err := conn.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return sqldb.SQLite.Rows(rows, 0)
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
		Description: "A SQLite database file for sqlite and SQL nodes",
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
