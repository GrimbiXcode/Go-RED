package sqlinsert

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/GrimbiXcode/Go-RED/internal/hostguard"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/nodetest"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/sqlconnection"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/sqlitedb"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/sqlquery"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
	"github.com/GrimbiXcode/Go-RED/internal/sqldb"
)

// eachDatabase runs test on SQLite, and on the servers that the variables
// name: GORED_TEST_POSTGRES, GORED_TEST_MYSQL and GORED_TEST_SQLSERVER, each
// host:port of a throw-away database "gored" with the user "gored" and the
// password "secret". CI sets the first two.
func eachDatabase(t *testing.T, test func(t *testing.T, db *database)) {
	t.Run("sqlite", func(t *testing.T) {
		n := &sqlitedb.Node{}
		require.NoError(t, n.SetConfig(map[string]any{"db": ":memory:"}))
		t.Cleanup(func() { _ = n.Close() })
		test(t, newDatabase(t, n, n))
	})
	for kind, variable := range map[string]string{"postgres": "GORED_TEST_POSTGRES", "mysql": "GORED_TEST_MYSQL", "sqlserver": "GORED_TEST_SQLSERVER"} {
		address := os.Getenv(variable)
		if address == "" {
			continue
		}
		t.Run(kind, func(t *testing.T) {
			host, port, err := net.SplitHostPort(address)
			require.NoError(t, err)
			number, err := strconv.Atoi(port)
			require.NoError(t, err)
			n := &sqlconnection.Node{}
			require.NoError(t, n.SetConfig(map[string]any{"kind": kind, "host": host, "port": float64(number), "database": "gored", "user": "gored", "password": "secret"}))
			require.NoError(t, n.Open(registry.NewNodeRuntime(registry.RuntimeOptions{})))
			t.Cleanup(func() { _ = n.Close() })
			test(t, newDatabase(t, n, n))
		})
	}
}

type database struct {
	t   *testing.T
	rt  *registry.NodeRuntime
	ctx context.Context
	d   sqldb.Dialect
}

func newDatabase(t *testing.T, node registry.Node, db sqldb.Database) *database {
	rt := nodetest.Runtime(nil, registry.RuntimeOptions{GetNode: func(id string) (registry.Node, bool) { return node, id == "db" }})
	return &database{t: t, rt: rt, ctx: nodetest.Context(rt), d: db.Dialect()}
}

func (d *database) query(sql string, msg registry.Msg, parameters ...any) (registry.Msg, error) {
	d.t.Helper()
	n := &sqlquery.Node{}
	require.NoError(d.t, n.SetConfig(map[string]any{"database": "db", "sql": sql, "parameters": parameters}))
	return nodetest.Single(d.t, d.ctx, n, msg)
}

func (d *database) must(sql string) []any {
	d.t.Helper()
	msg, err := d.query(sql, registry.Msg{})
	require.NoError(d.t, err)
	rows, _ := msg["payload"].([]any)
	return rows
}

func (d *database) table(name, columns string) {
	d.must("DROP TABLE IF EXISTS " + name)
	d.must("CREATE TABLE " + name + " (" + columns + ")")
	d.t.Cleanup(func() { d.must("DROP TABLE IF EXISTS " + name) })
}

func (d *database) insert(config map[string]any) *Node {
	d.t.Helper()
	config["database"] = "db"
	n := &Node{}
	require.NoError(d.t, n.SetConfig(config))
	return n
}

func item(name, path, as string) any {
	return map[string]any{"name": name, "value": map[string]any{"type": "msg", "path": path}, "as": as}
}

func TestRowsOfAMessage(t *testing.T) {
	eachDatabase(t, func(t *testing.T, d *database) {
		when := map[sqldb.Dialect]string{sqldb.Postgres: "TIMESTAMPTZ", sqldb.MySQL: "TIMESTAMP(3) NULL", sqldb.SQLite: "DATETIME", sqldb.SQLServer: "DATETIMEOFFSET(3)"}[d.d]
		at := map[sqldb.Dialect]string{sqldb.SQLite: "2026-01-31 12:00:00.005"}[d.d]
		if at == "" {
			at = "2026-01-31T12:00:00.005Z"
		}
		d.table("gored_rows", "time "+when+", name VARCHAR(20), temp DOUBLE PRECISION, n INTEGER DEFAULT 7, info "+map[bool]string{true: "JSONB", false: "TEXT"}[d.d == sqldb.Postgres])
		stamp := float64(time.Date(2026, 1, 31, 12, 0, 0, 5e6, time.UTC).UnixMilli())
		columns := []any{item("time", "timestamp", "time"), item("name", "topic", "")}

		// The values of a device, with the time of the message.
		_, err := nodetest.Single(t, d.ctx, d.insert(map[string]any{"table": "gored_rows", "columns": columns}),
			registry.Msg{"timestamp": stamp, "topic": "a", "payload": map[string]any{"temp": 23.1, "n": 3.0, "info": map[string]any{"x": 1.0}}})
		require.NoError(t, err)
		// Rows with different columns. What is missing gets the default of the table.
		_, err = nodetest.Single(t, d.ctx, d.insert(map[string]any{"table": "gored_rows", "columns": columns}),
			registry.Msg{"timestamp": stamp, "topic": "b", "payload": []any{map[string]any{"temp": 1.5}, map[string]any{"temp": nil, "n": nil}}})
		require.NoError(t, err)
		// One value.
		_, err = nodetest.Single(t, d.ctx, d.insert(map[string]any{"table": "gored_rows", "columns": append(columns, item("temp", "payload", ""), item("info", "gone", "")), "others": false}),
			registry.Msg{"timestamp": stamp, "topic": "c", "payload": 9.0})
		require.NoError(t, err)

		var info any = `{"x":1}`
		if d.d == sqldb.Postgres {
			info = map[string]any{"x": 1.0}
		}
		row := func(name string, temp, n, info any) any {
			return map[string]any{"time": at, "name": name, "temp": temp, "n": n, "info": info}
		}
		assert.Equal(t, []any{row("a", 23.1, 3.0, info), row("b", 1.5, 7.0, nil), row("b", nil, nil, nil), row("c", 9.0, 7.0, nil)}, d.must("SELECT * FROM gored_rows ORDER BY name, n DESC"+map[bool]string{true: " NULLS LAST", false: ""}[d.d == sqldb.Postgres]))

		for payload, want := range map[any]string{"x": "no values"} {
			_, err = nodetest.Run(d.ctx, d.insert(map[string]any{"table": "gored_rows"}), registry.Msg{"payload": payload})
			assert.ErrorContains(t, err, want)
		}
		_, err = nodetest.Run(d.ctx, d.insert(map[string]any{"table": "gored_rows"}), registry.Msg{"payload": map[string]any{"gone": 1.0}})
		require.Error(t, err)
		assert.True(t, sqldb.Refused(err), "%v", err)
		// No rows: nothing to do.
		_, err = nodetest.Single(t, d.ctx, d.insert(map[string]any{"table": "gored_rows"}), registry.Msg{"payload": []any{}})
		assert.NoError(t, err)
	})
}

func TestRowsThatExist(t *testing.T) {
	eachDatabase(t, func(t *testing.T, d *database) {
		for conflict, want := range map[string][]any{
			"ignore": {map[string]any{"id": 1.0, "v": "old"}, map[string]any{"id": 2.0, "v": "first"}},
			"update": {map[string]any{"id": 1.0, "v": "new"}, map[string]any{"id": 2.0, "v": "last"}},
			"error":  {map[string]any{"id": 1.0, "v": "old"}},
		} {
			d.table("gored_keys", "id INTEGER PRIMARY KEY, v VARCHAR(20)")
			d.must("INSERT INTO gored_keys VALUES (1, 'old')")
			n := d.insert(map[string]any{"table": "gored_keys", "conflict": conflict, "keys": []any{"id"}})
			_, err := nodetest.Run(d.ctx, n, registry.Msg{"payload": []any{
				map[string]any{"id": 2.0, "v": "first"}, map[string]any{"id": 1.0, "v": "new"}, map[string]any{"id": 2.0, "v": "last"}}})
			assert.Equal(t, conflict == "error", err != nil, "%s: %v", conflict, err)
			assert.Equal(t, want, d.must("SELECT * FROM gored_keys ORDER BY id"), conflict)
		}
		// Only the key.
		d.table("gored_keys", "id INTEGER PRIMARY KEY")
		n := d.insert(map[string]any{"table": "gored_keys", "conflict": "update", "keys": []any{"id"}})
		for range 2 {
			_, err := nodetest.Run(d.ctx, n, registry.Msg{"payload": map[string]any{"id": 1.0}})
			require.NoError(t, err)
		}
	})
}

func TestQuery(t *testing.T) {
	eachDatabase(t, func(t *testing.T, d *database) {
		d.table("gored_q", "id INTEGER, name VARCHAR(40)")
		msg, err := d.query("INSERT INTO gored_q VALUES (:id, :name), (:id, 'b')", registry.Msg{"params": map[string]any{"id": 1.0}, "payload": map[string]any{"id": 9.0, "name": "x'); DROP TABLE gored_q; --"}})
		require.NoError(t, err)
		assert.Equal(t, 2.0, msg["changed"])
		assert.Equal(t, []any{}, msg["payload"])

		msg, err = d.query("SELECT name FROM gored_q WHERE id = :n ORDER BY name DESC", registry.Msg{"payload": 1.0, "changed": 3.0}, item(":n", "payload", ""))
		require.NoError(t, err)
		assert.Equal(t, []any{map[string]any{"name": "x'); DROP TABLE gored_q; --"}, map[string]any{"name": "b"}}, msg["payload"])
		assert.NotContains(t, msg, "changed")

		// The rows found, also if they stay as they were.
		msg, err = d.query("UPDATE gored_q SET id = 1 WHERE id = :id", registry.Msg{"payload": map[string]any{"id": 1.0}})
		require.NoError(t, err)
		assert.Equal(t, 2.0, msg["changed"])

		_, err = d.query("SELECT :gone", registry.Msg{"payload": map[string]any{}})
		assert.ErrorContains(t, err, "no value for :gone")
		switch d.d {
		case sqldb.Postgres, sqldb.MySQL:
			_, err = d.query("SELECT 1; SELECT 2", registry.Msg{})
			assert.Error(t, err)
		case sqldb.SQLServer:
			msg, err = d.query("SELECT 1 AS a; SELECT 2 AS b", registry.Msg{})
			require.NoError(t, err)
			assert.Equal(t, []any{map[string]any{"a": 1.0}}, msg["payload"])
			_, err = d.query("SELECT 1 AS a; SELECT 2 AS b; SELECT 1/0", registry.Msg{})
			assert.ErrorContains(t, err, "zero")
			_, err = d.query("UPDATE gored_q SET id = 1; SELECT * FROM gone", registry.Msg{})
			assert.ErrorContains(t, err, "gone")
		}
		n := &sqlquery.Node{}
		require.NoError(t, n.SetConfig(map[string]any{"database": "db", "sql": "SELECT * FROM gored_q", "maxRows": 1.0}))
		_, err = nodetest.Run(d.ctx, n, registry.Msg{})
		assert.ErrorContains(t, err, "more than 1 rows")
	})
}

func TestQuery_EndsInTime(t *testing.T) {
	eachDatabase(t, func(t *testing.T, d *database) {
		slow := map[sqldb.Dialect]string{sqldb.Postgres: "SELECT pg_sleep(20)", sqldb.MySQL: "SELECT SLEEP(20)", sqldb.SQLServer: "WAITFOR DELAY '00:00:20'",
			sqldb.SQLite: "WITH RECURSIVE c(x) AS (SELECT 1 UNION ALL SELECT x+1 FROM c) SELECT max(x) FROM c"}[d.d]
		n := &sqlquery.Node{}
		require.NoError(t, n.SetConfig(map[string]any{"database": "db", "sql": slow, "timeoutMs": 100.0}))
		start := time.Now()
		_, err := nodetest.Run(d.ctx, n, registry.Msg{})
		assert.ErrorIs(t, err, context.DeadlineExceeded)
		assert.Less(t, time.Since(start), 5*time.Second)
		assert.Len(t, d.must("SELECT 1 AS one"), 1, "the next statement gets a connection")
	})
}

// done is a message whose completion is recorded.
type done struct {
	mu   sync.Mutex
	errs map[int]error
}

func (c *done) context(ctx context.Context, i int) context.Context {
	return registry.WithExecution(ctx, registry.Execution{Defer: func() func(error) {
		return func(err error) {
			c.mu.Lock()
			defer c.mu.Unlock()
			c.errs[i] = err
		}
	}})
}

func (c *done) count() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.errs)
}

func TestManyMessages(t *testing.T) {
	eachDatabase(t, func(t *testing.T, d *database) {
		d.table("gored_many", "id INTEGER PRIMARY KEY, v VARCHAR(10) NOT NULL")
		n := d.insert(map[string]any{"table": "gored_many", "batch": 10.0, "waitMs": 100.0})
		rec := &nodetest.Recorder{}
		stop := nodetest.Start(t, n, d.rt, rec)
		c := &done{errs: map[int]error{}}
		for i := range 25 {
			row := map[string]any{"id": float64(i), "v": fmt.Sprint(i)}
			if i == 3 {
				row["v"] = nil
			}
			require.NoError(t, n.Receive(c.context(d.ctx, i), registry.Msg{"payload": row, "i": i}, rec))
		}
		require.Eventually(t, func() bool { return c.count() == 25 }, 5*time.Second, 5*time.Millisecond)
		for i, err := range c.errs {
			assert.Equal(t, i == 3, err != nil, "%d: %v", i, err)
		}
		assert.Equal(t, 24, rec.Len(), "a bad message does not take others with it")
		assert.Len(t, d.must("SELECT * FROM gored_many"), 24)
		for i, m := range rec.Port(0) {
			want := i
			if i >= 3 {
				want++
			}
			assert.Equal(t, want, m["i"], "in the order they came")
		}

		stop()
		require.NoError(t, n.Close())

		// What waits when the flow stops is stored.
		n = d.insert(map[string]any{"table": "gored_many", "batch": 10.0, "waitMs": 3600000.0})
		stop = nodetest.Start(t, n, d.rt, rec)
		require.NoError(t, n.Receive(c.context(d.ctx, 100), registry.Msg{"payload": map[string]any{"id": 100.0, "v": "x"}}, rec))
		stop()
		require.NoError(t, n.Close())
		assert.Equal(t, 26, c.count())
		assert.NoError(t, c.errs[100])
		assert.Len(t, d.must("SELECT * FROM gored_many"), 25)
		assert.ErrorContains(t, n.Receive(c.context(d.ctx, 101), registry.Msg{"payload": map[string]any{"id": 101.0, "v": "x"}}, rec), "the flow stopped")
	})
}

// An outage fails all messages at once, so that a queue repeats them.
func TestManyMessages_NoConnection(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	port := ln.Addr().(*net.TCPAddr).Port
	require.NoError(t, ln.Close())
	for _, kind := range []string{"postgres", "mysql", "sqlserver"} {
		db := &sqlconnection.Node{}
		require.NoError(t, db.SetConfig(map[string]any{"kind": kind, "host": "127.0.0.1", "port": float64(port), "database": "x", "user": "u", "password": "topsecret"}))
		require.NoError(t, db.Open(registry.NewNodeRuntime(registry.RuntimeOptions{})))
		d := newDatabase(t, db, db)
		n := d.insert(map[string]any{"table": "t", "batch": 3.0})
		stop := nodetest.Start(t, n, d.rt, &nodetest.Recorder{})
		c := &done{errs: map[int]error{}}
		for i := range 3 {
			require.NoError(t, n.Receive(c.context(d.ctx, i), registry.Msg{"payload": map[string]any{"a": 1.0}}, nil))
		}
		require.Eventually(t, func() bool { return c.count() == 3 }, 5*time.Second, 5*time.Millisecond)
		require.Error(t, c.errs[0])
		assert.False(t, sqldb.Refused(c.errs[0]))
		assert.Equal(t, "not connected", sqlconnection.Short(c.errs[0]), "%s: %v", kind, c.errs[0])
		assert.False(t, errors.Is(c.errs[0], hostguard.ErrTargetNotReleased))
		assert.NotContains(t, c.errs[0].Error(), "topsecret")
		stop()
		require.NoError(t, n.Close())
		require.NoError(t, db.Close())
	}
}

func TestSetConfig(t *testing.T) {
	for _, config := range []map[string]any{
		{}, {"table": "t"}, {"database": "db"}, {"database": "db", "table": "a..b"}, {"database": "db", "table": "t", "batch": 0.0}, {"database": "db", "table": "t", "others": false},
		{"database": "db", "table": "t", "columns": []any{item("", "payload", "")}}, {"database": "db", "table": "t", "columns": []any{item("a", "payload", ""), item("a", "payload", "")}},
		{"database": "db", "table": "t", "columns": []any{item("a", "payload", "auto")}},
	} {
		assert.Error(t, (&Node{}).SetConfig(config), "%v", config)
	}
}

func TestBuffer_GivesUpOnlyWhatTheDatabaseWillNeverTake(t *testing.T) {
	eachDatabase(t, func(t *testing.T, d *database) {
		d.table("gored_marked", "id INT NOT NULL PRIMARY KEY, size INT NOT NULL, CHECK (size < 100)")
		store := func(table string, payload any) error {
			_, err := nodetest.Single(t, d.ctx, d.insert(map[string]any{"table": table}), registry.Msg{"payload": payload})
			return err
		}
		require.NoError(t, store("gored_marked", map[string]any{"id": 1.0, "size": 1.0}))
		for name, payload := range map[string]any{
			"twice":     map[string]any{"id": 1.0, "size": 1.0},
			"null":      map[string]any{"id": 2.0, "size": nil},
			"left out":  map[string]any{"id": 2.0},
			"check":     map[string]any{"id": 2.0, "size": 200.0},
			"no values": map[string]any{},
		} {
			err := store("gored_marked", payload)
			require.Error(t, err, name)
			assert.True(t, registry.IsPermanent(err), "%s: %v", name, err)
		}
		if d.d != sqldb.SQLite { // which takes any type
			err := store("gored_marked", map[string]any{"id": 2.0, "size": "many"})
			assert.True(t, registry.IsPermanent(err), "type: %v", err)
		}
		for name, err := range map[string]error{
			"no table":  store("gored_nowhere", map[string]any{"id": 1.0}),
			"no column": store("gored_marked", map[string]any{"id": 3.0, "size": 1.0, "color": "red"}),
		} {
			require.Error(t, err, name)
			assert.False(t, registry.IsPermanent(err), "%s can be repaired: %v", name, err)
		}
		_, err := d.query("INSERT INTO gored_marked (id, size) VALUES (:id, 1)", registry.Msg{"payload": map[string]any{"id": 1.0}})
		assert.True(t, registry.IsPermanent(err), err)
		_, err = d.query("SELECT * FROM gored_marked WHERE id = :id", registry.Msg{})
		assert.True(t, registry.IsPermanent(err), "no value: %v", err)
	})
}
