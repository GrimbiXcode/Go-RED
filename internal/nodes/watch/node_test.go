package watch

import (
	"os"
	"path/filepath"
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
