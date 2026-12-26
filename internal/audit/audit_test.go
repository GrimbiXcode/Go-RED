package audit

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/GrimbiXcode/Go-RED/internal/engine"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
	"github.com/GrimbiXcode/Go-RED/internal/state"
)

var bg = context.Background()

func TestEntriesStayAndCanBeFound(t *testing.T) {
	data, err := state.OpenDataDir(t.TempDir())
	require.NoError(t, err)
	l, err := Open(data, Options{Days: 30})
	require.NoError(t, err)
	l.Add(Entry{User: "anna", Via: ViaLogin, Action: "flow.deploy", Target: "f1", Name: "Energy", Result: OK, Details: map[string]any{"mode": "full"}})
	l.Add(Entry{User: "ben", Via: ViaDevice, Action: "point.operate", Target: "pump", Result: Failed})
	l.Add(Entry{User: "anna", Via: ViaLogin, Action: "flow.change", Target: "f2", Result: OK, Details: map[string]any{"text": strings.Repeat("x", maxDetails)}})
	require.NoError(t, l.Close())
	require.NoError(t, l.Close(), "twice")

	l, err = Open(data, Options{})
	require.NoError(t, err)
	defer l.Close()
	all, err := l.List(bg, Filter{}, 10)
	require.NoError(t, err)
	require.Len(t, all, 3)
	assert.Equal(t, "flow.change", all[0].Action, "newest first")
	assert.Equal(t, map[string]any{"tooLong": true}, all[0].Details)
	assert.Equal(t, "Energy", all[2].Name)
	assert.Equal(t, "full", all[2].Details["mode"])

	for name, c := range map[string]struct {
		f    Filter
		want int
	}{
		"user":    {Filter{User: "anna"}, 2},
		"kind":    {Filter{Kind: "flow"}, 2},
		"no part": {Filter{Kind: "flo"}, 0},
		"target":  {Filter{Target: "pump"}, 1},
		"result":  {Filter{Result: Failed}, 1},
		"from":    {Filter{From: time.Now().Add(time.Hour)}, 0},
		"to":      {Filter{To: time.Now().Add(time.Hour)}, 3},
		"before":  {Filter{Before: all[0].ID}, 2},
	} {
		got, err := l.List(bg, c.f, 10)
		require.NoError(t, err)
		assert.Len(t, got, c.want, name)
	}
	users, err := l.Users(bg)
	require.NoError(t, err)
	assert.Equal(t, []string{"anna", "ben"}, users)

	info, err := os.Stat(data.Audit())
	require.NoError(t, err)
	if os.PathSeparator == '/' {
		assert.Equal(t, os.FileMode(0o600), info.Mode().Perm())
	}
}

func TestOldEntriesEnd(t *testing.T) {
	now := time.Now()
	l, err := open(filepath.Join(t.TempDir(), "a.db"), Options{Days: 10}, func() time.Time { return now })
	require.NoError(t, err)
	defer l.db.Close()
	l.Add(Entry{Action: "flow.deploy", At: now.AddDate(0, 0, -11)})
	l.Add(Entry{Action: "flow.stop", At: now.AddDate(0, 0, -9)})
	require.NoError(t, l.prune())
	got, err := l.List(bg, Filter{}, 10)
	require.NoError(t, err)
	require.Len(t, got, 1)
	assert.Equal(t, "flow.stop", got[0].Action)

	l.opts.Days, now = 0, now.AddDate(10, 0, 0)
	require.NoError(t, l.prune())
	got, _ = l.List(bg, Filter{}, 10)
	assert.Len(t, got, 1, "0 keeps them for good")
}

func TestDamagedFile(t *testing.T) {
	data, err := state.OpenDataDir(t.TempDir())
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(data.Audit(), []byte(strings.Repeat("not a database ", 100)), 0o600))
	l, err := Open(data, Options{})
	require.NoError(t, err)
	defer l.Close()
	got, err := l.List(bg, Filter{}, 10)
	require.NoError(t, err)
	require.Len(t, got, 1)
	assert.Equal(t, "audit.restart", got[0].Action)
}

func TestNoLog(t *testing.T) {
	var l *Log
	l.Add(Entry{})
	got, err := l.List(bg, Filter{}, 1)
	assert.NoError(t, err)
	assert.Empty(t, got)
	assert.NoError(t, l.Close())
}

func TestChanges(t *testing.T) {
	before := engine.NewFlow("f", "F")
	before.Nodes = map[string]*engine.Node{
		"a": {ID: "a", Type: "mqtt-broker", Name: "Broker", Config: map[string]any{"host": "x", "password": "old", "gone": 1.0}},
		"b": {ID: "b", Type: "debug", Config: map[string]any{}},
		"c": {ID: "c", Type: "inject", Config: map[string]any{}},
	}
	before.Connections = []engine.NodeConnection{{ID: "1", SourceNode: "c", SourcePort: "output", TargetNode: "b", TargetPort: "input"}}

	same := before.Clone()
	same.Connections[0].ID = "other"
	same.Nodes["a"].Config["password"] = registry.SecretPlaceholder
	assert.Nil(t, Changes(before, same), "a placeholder stands for the stored secret")

	after := before.Clone()
	after.Name = "G"
	after.Nodes["a"].Config = map[string]any{"host": "x", "password": "S3cret", "port": 1.0}
	after.Nodes["c"].X = 50
	delete(after.Nodes, "b")
	after.Nodes["d"] = &engine.Node{ID: "d", Type: "function", Name: "Sum"}
	after.Connections = nil
	got := Changes(before, after)
	assert.Equal(t, map[string]any{
		"settings": []string{"name"},
		"changed":  []NodeRef{{ID: "a", Type: "mqtt-broker", Name: "Broker", Fields: []string{"config.gone", "config.password", "config.port"}}},
		"removed":  []NodeRef{{ID: "b", Type: "debug"}},
		"added":    []NodeRef{{ID: "d", Type: "function", Name: "Sum"}},
		"moved":    1,
		"wires":    1,
	}, got)

	many := engine.NewFlow("f", "F")
	for i := range 60 {
		id := string(rune('A' + i))
		many.Nodes[id] = &engine.Node{ID: id, Type: "debug"}
	}
	got = Changes(engine.NewFlow("f", "F"), many)
	assert.Len(t, got["added"], maxListed)
	assert.Equal(t, 10, got["more"])
}
