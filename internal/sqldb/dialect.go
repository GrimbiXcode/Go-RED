// Package sqldb is what the SQL nodes know about databases: how parameters
// are written, how message values become parameters and columns become message
// values, and how rows are inserted. It makes no connections.
package sqldb

import (
	"context"
	"database/sql"
	"errors"
	"strconv"
	"strings"

	"github.com/go-sql-driver/mysql"
	"github.com/jackc/pgx/v5/pgconn"
	mssql "github.com/microsoft/go-mssqldb"
	"modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"

	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

// Dialect is a kind of database.
type Dialect string

// The databases.
const (
	Postgres  Dialect = "postgres"
	MySQL     Dialect = "mysql" // also MariaDB
	SQLServer Dialect = "sqlserver"
	SQLite    Dialect = "sqlite"
)

// Database is a config node with a database.
type Database interface {
	Dialect() Dialect
	// Conn returns a connection to run query on. The caller closes it.
	Conn(ctx context.Context, query string) (*sql.Conn, error)
}

// placeholder is parameter i, counted from 1.
func (d Dialect) placeholder(i int) string {
	switch d {
	case Postgres:
		return "$" + strconv.Itoa(i)
	case SQLServer:
		return "@p" + strconv.Itoa(i)
	}
	return "?"
}

// numbered reports whether a statement can use a parameter twice.
func (d Dialect) numbered() bool { return d == Postgres || d == SQLServer }

// quote makes a name of a table or column safe to use in a statement, however
// it is spelled.
func (d Dialect) quote(name string) string {
	switch d {
	case MySQL:
		return "`" + strings.ReplaceAll(name, "`", "``") + "`"
	case SQLServer:
		return "[" + strings.ReplaceAll(name, "]", "]]") + "]"
	}
	return `"` + strings.ReplaceAll(name, `"`, `""`) + `"`
}

// quoteTable quotes a table, which may be written with its schema.
func (d Dialect) quoteTable(table string) string {
	parts := strings.Split(table, ".")
	for i, p := range parts {
		parts[i] = d.quote(p)
	}
	return strings.Join(parts, ".")
}

// maxParameters is how many parameters a statement can have.
func (d Dialect) maxParameters() int {
	switch d {
	case SQLServer:
		return 2000
	case SQLite:
		return 32766
	}
	return 65535
}

// Refused reports whether err is the database's answer to a statement, not a
// problem of the connection: sending the same again leads to the same.
func Refused(err error) bool {
	var pg *pgconn.PgError
	var my *mysql.MySQLError
	var ms mssql.Error
	var lite *sqlite.Error
	return errors.As(err, &pg) || errors.As(err, &my) || errors.As(err, &ms) || errors.As(err, &lite)
}

// Marked marks err as permanent (registry.Permanent) if the database refused
// the values of a statement: a duplicate, a missing or an impossible value.
// Everything else, such as a missing table, somebody can repair.
func Marked(err error) error {
	if ofValues(err) {
		return registry.Permanent(err)
	}
	return err
}

func ofValues(err error) bool {
	// SQLSTATE 22 is about values, 23 about constraints.
	state := func(s string) bool { return strings.HasPrefix(s, "22") || strings.HasPrefix(s, "23") }
	var pg *pgconn.PgError
	var my *mysql.MySQLError
	var ms mssql.Error
	var lite *sqlite.Error
	switch {
	case errors.As(err, &pg):
		return state(pg.Code)
	case errors.As(err, &my):
		switch my.Number {
		case 1265, 1364, 1366, 3819, 4025: // truncated, no default, not of the type, CHECK (MySQL, MariaDB)
			return true
		}
		return state(string(my.SQLState[:]))
	case errors.As(err, &ms):
		switch ms.Number {
		case 220, 232, 241, 242, 245, 248, 295, 515, 547, 2601, 2627, 2628, 8114, 8115, 8152:
			return true
		}
	case errors.As(err, &lite):
		switch lite.Code() & 0xff {
		case sqlite3.SQLITE_CONSTRAINT, sqlite3.SQLITE_MISMATCH, sqlite3.SQLITE_TOOBIG:
			return true
		}
	}
	return false
}
