package sqlitedb

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/GrimbiXcode/Go-RED/internal/hostguard"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/nodetest"
)

func open(t *testing.T, file string) *Node {
	t.Helper()
	n := &Node{}
	require.NoError(t, n.SetConfig(map[string]any{"db": file}))
	t.Cleanup(func() { _ = n.Close() })
	return n
}

func TestSQLStaysInsideTheReleasedFiles(t *testing.T) {
	ctx, dir, outside := context.Background(), t.TempDir(), t.TempDir()
	nodetest.Release(t, hostguard.Policy{Files: []string{dir}})

	for _, file := range []string{"a.db", filepath.Join(dir, "b.db"), ":memory:"} {
		n := open(t, file)
		require.NoError(t, n.Exec(ctx, "CREATE TABLE t (a); INSERT INTO t VALUES (1)"), file)
		other := filepath.Join(outside, "x.db")
		for _, sql := range []string{
			"ATTACH '" + other + "' AS o", "attach database '" + other + "' as o", "VACUUM INTO '" + other + "'",
			"VACUUM; ATTACH '" + other + "' AS o", "/* VACUUM */ ATTACH '" + other + "' AS o",
		} {
			assert.Error(t, n.Exec(ctx, sql), sql)
			_, err := n.Query(ctx, sql)
			assert.Error(t, err, sql)
		}
		assert.NoError(t, n.Exec(ctx, " vacuum ; "), "in place")
		assert.Error(t, n.Exec(ctx, "ATTACH '"+other+"' AS o"), "still off afterwards")
		assert.NoFileExists(t, other)
		rows, err := n.Query(ctx, "SELECT a FROM t")
		require.NoError(t, err)
		assert.Len(t, rows, 1)
	}
	assert.FileExists(t, filepath.Join(dir, "a.db"))

	n := open(t, filepath.Join(outside, "y.db"))
	_, err := n.Query(ctx, "SELECT 1")
	assert.ErrorIs(t, err, hostguard.ErrFileNotReleased)
	assert.ErrorIs(t, n.Exec(ctx, "SELECT 1"), hostguard.ErrFileNotReleased)
	assert.NoError(t, n.Close())
}

func TestAttachWorksWithoutLimits(t *testing.T) {
	n := open(t, ":memory:")
	assert.NoError(t, n.Exec(context.Background(), "ATTACH '"+filepath.Join(t.TempDir(), "x.db")+"' AS o"))
}
