package sqlitenode

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/GrimbiXcode/Go-RED/internal/nodes/nodetest"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/sqlitedb"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

func open(t *testing.T, config map[string]any) registry.Node {
	t.Helper()
	db := &sqlitedb.Node{}
	require.NoError(t, db.SetConfig(config))
	t.Cleanup(func() { require.NoError(t, db.Close()) })
	return db
}

func contextWith(db registry.Node) context.Context {
	return nodetest.Context(nodetest.Runtime(nil, registry.RuntimeOptions{GetNode: func(id string) (registry.Node, bool) { return db, id == "db" }}))
}

func run(t *testing.T, ctx context.Context, config map[string]any, msg registry.Msg) (registry.Msg, error) {
	t.Helper()
	n := &Node{}
	config["mydb"] = "db"
	require.NoError(t, n.SetConfig(config))
	return nodetest.Single(t, ctx, n, msg)
}

func TestQueries(t *testing.T) {
	ctx := contextWith(open(t, map[string]any{"db": filepath.Join(t.TempDir(), "with ?#% signs.db")}))
	msg, err := run(t, ctx, map[string]any{"sqlquery": "batch"}, registry.Msg{"topic": `
		CREATE TABLE r (id INTEGER PRIMARY KEY, name TEXT, v REAL, raw BLOB, at DATETIME, day DATE);
		INSERT INTO r VALUES (1, 'a', 1.5, x'00ff', '2026-01-02 03:04:05', '2026-01-02');`})
	require.NoError(t, err)
	assert.Equal(t, []any{}, msg["payload"])

	msg, err = run(t, ctx, map[string]any{}, registry.Msg{"topic": "SELECT * FROM r", "keep": 1})
	require.NoError(t, err)
	assert.Equal(t, []any{map[string]any{"id": 1.0, "name": "a", "v": 1.5, "raw": []byte{0, 255}, "at": "2026-01-02 03:04:05", "day": "2026-01-02"}}, msg["payload"])
	assert.Equal(t, 1, msg["keep"])

	// An array fills named parameters in the order of their first use.
	msg, err = run(t, ctx, map[string]any{}, registry.Msg{
		"topic": "INSERT INTO r (name, id) VALUES ($name, $id) -- $no", "payload": []any{"it's; DROP TABLE r", 2.0},
	})
	require.NoError(t, err)
	assert.Equal(t, []any{}, msg["payload"], "no rows")

	msg, err = run(t, ctx, map[string]any{"sqlquery": "prepared", "sql": "SELECT name, typeof(id) t FROM r WHERE id = $id AND name != '$x'"},
		registry.Msg{"params": map[string]any{"$id": 2.0}})
	require.NoError(t, err)
	assert.Equal(t, []any{map[string]any{"name": "it's; DROP TABLE r", "t": "integer"}}, msg["payload"])

	msg, err = run(t, ctx, map[string]any{"sqlquery": "fixed", "sql": "SELECT count(*) AS n FROM r WHERE id > ?1 OR 1"}, registry.Msg{})
	assert.Error(t, err, "a parameter without a value")
	assert.Nil(t, msg)
	msg, err = run(t, ctx, map[string]any{"sqlquery": "fixed", "sql": "SELECT count(*) AS n FROM r"}, registry.Msg{})
	require.NoError(t, err)
	assert.Equal(t, []any{map[string]any{"n": 2.0}}, msg["payload"])
}

func TestErrors(t *testing.T) {
	ctx := contextWith(open(t, map[string]any{"db": ":memory:"}))
	for name, c := range map[string]struct {
		config map[string]any
		msg    registry.Msg
	}{
		"no SQL":           {map[string]any{}, registry.Msg{}},
		"bad SQL":          {map[string]any{}, registry.Msg{"topic": "SELEC"}},
		"no params":        {map[string]any{"sqlquery": "prepared", "sql": "SELECT $a"}, registry.Msg{}},
		"object parameter": {map[string]any{"sqlquery": "prepared", "sql": "SELECT $a"}, registry.Msg{"params": map[string]any{"a": map[string]any{}}}},
		"extension":        {map[string]any{}, registry.Msg{"topic": "SELECT 1", "extension": "x.so"}},
	} {
		_, err := run(t, ctx, c.config, c.msg)
		assert.Error(t, err, name)
	}
	assert.Error(t, (&Node{}).SetConfig(map[string]any{}))
	assert.Error(t, (&Node{}).SetConfig(map[string]any{"mydb": "db", "sqlquery": "fixed"}))
	assert.Error(t, (&sqlitedb.Node{}).SetConfig(map[string]any{}))
	assert.Error(t, (&sqlitedb.Node{}).SetConfig(map[string]any{"db": "x", "mode": "?"}))
}

func TestModes(t *testing.T) {
	path := filepath.Join(t.TempDir(), "m.db")
	create := registry.Msg{"topic": "CREATE TABLE t (a)"}
	_, err := run(t, contextWith(open(t, map[string]any{"db": path, "mode": "RW"})), map[string]any{}, create)
	assert.Error(t, err, "RW does not create the file")
	_, err = run(t, contextWith(open(t, map[string]any{"db": path})), map[string]any{}, create)
	require.NoError(t, err)
	_, err = run(t, contextWith(open(t, map[string]any{"db": path, "mode": "RO"})), map[string]any{}, registry.Msg{"topic": "INSERT INTO t VALUES (1)"})
	assert.ErrorContains(t, err, "readonly")
}

func TestCancellationInterruptsAQuery(t *testing.T) {
	ctx, cancel := context.WithTimeout(contextWith(open(t, map[string]any{"db": ":memory:"})), 100*time.Millisecond)
	defer cancel()
	started := time.Now()
	_, err := run(t, ctx, map[string]any{}, registry.Msg{"topic": "WITH RECURSIVE c(x) AS (SELECT 1 UNION ALL SELECT x+1 FROM c) SELECT count(*) FROM c"})
	assert.Error(t, err)
	assert.Less(t, time.Since(started), 2*time.Second)
}
