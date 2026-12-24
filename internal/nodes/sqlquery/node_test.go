package sqlquery

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/GrimbiXcode/Go-RED/internal/nodes/nodetest"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/sqlitedb"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

// The statements themselves are tested on all databases in sqlinsert.

func TestSetConfig(t *testing.T) {
	name := func(name string) any {
		return map[string]any{"name": name, "value": map[string]any{"type": "msg", "path": "payload"}}
	}
	for _, config := range []map[string]any{
		{}, {"database": "db"}, {"sql": "SELECT 1"}, {"database": "db", "sql": "SELECT 1", "maxRows": -1.0}, {"database": "db", "sql": "SELECT 1", "timeoutMs": 0.0},
		{"database": "db", "sql": "SELECT :a", "parameters": []any{name("")}}, {"database": "db", "sql": "SELECT :a", "parameters": []any{name("a"), name(":a")}},
	} {
		assert.Error(t, (&Node{}).SetConfig(config), "%v", config)
	}
}

func TestStart_ShowsMistakes(t *testing.T) {
	db := &sqlitedb.Node{}
	require.NoError(t, db.SetConfig(map[string]any{"db": ":memory:"}))
	defer db.Close()
	ctx := nodetest.Context(nodetest.Runtime(nil, registry.RuntimeOptions{GetNode: func(id string) (registry.Node, bool) { return db, id == "db" }}))
	for want, config := range map[string]map[string]any{
		"does not exist":              {"database": "gone", "sql": "SELECT 1"},
		"not closed":                  {"database": "db", "sql": "SELECT '"},
		"write parameters as :name":   {"database": "db", "sql": "SELECT ?"},
		`not use the parameter "tmp"`: {"database": "db", "sql": "SELECT :temp", "parameters": []any{map[string]any{"name": "tmp", "value": map[string]any{"type": "num", "value": "1"}}}},
	} {
		n := &Node{}
		require.NoError(t, n.SetConfig(config))
		assert.ErrorContains(t, n.Start(ctx, nil), want)
	}
}
