package watch

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/GrimbiXcode/Go-RED/internal/nodes/nodetest"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestNode_SetConfig(t *testing.T) {
	n := &Node{}
	require.NoError(t, n.SetConfig(map[string]interface{}{
		"files":     " /tmp/a.txt , /tmp/b.txt ",
		"recursive": true,
	}))
	assert.Equal(t, []string{"/tmp/a.txt", "/tmp/b.txt"}, n.Files)
	assert.True(t, n.Recursive)
}

func TestNode_SetConfig_RequiresFiles(t *testing.T) {
	assert.Error(t, (&Node{}).SetConfig(map[string]interface{}{"files": " , "}))
}

func TestNode_Validate(t *testing.T) {
	assert.Error(t, (&Node{}).Validate())
	assert.NoError(t, (&Node{Files: []string{"/tmp"}}).Validate())
}

func TestNode_Start_EmitsOnFileWrite(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "watched.txt")
	require.NoError(t, os.WriteFile(path, []byte("initial"), 0o644))

	n := &Node{Files: []string{dir}}
	rec := &nodetest.Recorder{}
	stop := nodetest.Start(t, n, nil, rec)

	// The watcher has no ready signal (it depends on the filesystem), so
	// keep changing the file until the first event arrives.
	require.Eventually(t, func() bool {
		if rec.Len() > 0 {
			return true
		}
		_ = os.WriteFile(path, []byte("changed"), 0o644)
		return false
	}, 2*time.Second, 20*time.Millisecond)

	stop() // asserts Start returns within 1s of cancellation

	sent := rec.All()
	assert.Equal(t, 0, sent[0].Port)
	last := rec.Last()
	assert.Equal(t, path, last["filename"])
	assert.Equal(t, filepath.Base(path), last["file"])
	assert.Equal(t, "file", last["type"])
}

func TestNode_Start_MissingPathFails(t *testing.T) {
	n := &Node{Files: []string{filepath.Join(t.TempDir(), "missing")}}
	err := n.Start(t.Context(), &nodetest.Recorder{})
	assert.Error(t, err)
}

func TestNewFolders(t *testing.T) {
	dir := t.TempDir()
	sub := filepath.Join(dir, "sub")
	require.NoError(t, os.Mkdir(sub, 0o755))
	n := &Node{Files: []string{dir}, Recursive: true}
	rec := &nodetest.Recorder{}
	stop := nodetest.Start(t, n, nil, rec)
	defer stop()
	events := func(path string) (all []string) {
		for _, s := range rec.All() {
			if s.Msg["filename"] == path {
				all = append(all, s.Msg["event"].(string))
			}
		}
		return all
	}
	has := func(path, event string) {
		t.Helper()
		require.Eventually(t, func() bool { return slices.Contains(events(path), event) }, 5*time.Second, 5*time.Millisecond, "%s %s", path, event)
	}
	write := func(path string) { require.NoError(t, os.WriteFile(path, []byte("x"), 0o600)) }
	require.Eventually(t, func() bool { write(filepath.Join(sub, "ready")); return rec.Len() > 0 }, 5*time.Second, 20*time.Millisecond)

	// Everything at once: nobody can watch the folders yet.
	deep := filepath.Join(sub, "a", "b")
	require.NoError(t, os.MkdirAll(deep, 0o755))
	write(filepath.Join(deep, "first"))
	has(filepath.Join(deep, "first"), "write")
	assert.Len(t, slices.DeleteFunc(events(filepath.Join(deep, "first")), func(e string) bool { return e != "create" }), 1)
	write(filepath.Join(deep, "second"))
	has(filepath.Join(deep, "second"), "write")

	// Under another name it is watched there.
	moved := filepath.Join(dir, "moved")
	require.NoError(t, os.Rename(filepath.Join(sub, "a"), moved))
	has(filepath.Join(moved, "b", "second"), "create")
	write(filepath.Join(moved, "b", "third"))
	has(filepath.Join(moved, "b", "third"), "write")
	assert.Empty(t, events(filepath.Join(deep, "third")))

	require.NoError(t, os.RemoveAll(moved))
	has(moved, "remove")
	require.NoError(t, os.Mkdir(moved, 0o755))
	write(filepath.Join(moved, "again"))
	has(filepath.Join(moved, "again"), "write")
}
