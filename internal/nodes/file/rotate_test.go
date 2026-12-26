package file

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/GrimbiXcode/Go-RED/internal/hostguard"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/nodetest"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

func rotating(t *testing.T, path string, config map[string]any) *Node {
	t.Helper()
	config["filename"] = map[string]any{"type": "str", "value": path}
	n := &Node{}
	require.NoError(t, n.SetConfig(config))
	return n
}

func write(t *testing.T, n *Node, text string) {
	t.Helper()
	_, err := nodetest.Run(context.Background(), n, registry.Msg{"payload": text})
	require.NoError(t, err)
}

// contents are the files in dir by name.
func contents(t *testing.T, dir string) map[string]string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	require.NoError(t, err)
	out := map[string]string{}
	for _, e := range entries {
		data, err := os.ReadFile(filepath.Join(dir, e.Name()))
		require.NoError(t, err)
		out[e.Name()] = string(data)
	}
	return out
}

func TestRotateBySize(t *testing.T) {
	dir := t.TempDir()
	n := rotating(t, filepath.Join(dir, "log"), map[string]any{"rotateMB": 0.000005, "keep": 2.0})
	for _, text := range []string{"aa", "bbb", "c", "larger than that", "d", "eeee", "f"} {
		write(t, n, text)
	}
	assert.Equal(t, map[string]string{"log": "f", "log.1": "deeee", "log.2": "larger than that"}, contents(t, dir))

	require.NoError(t, os.Remove(filepath.Join(dir, "log.1")))
	write(t, n, "ggggg")
	assert.Equal(t, map[string]string{"log": "ggggg", "log.1": "f", "log.2": "larger than that"}, contents(t, dir), "nothing is lost for a gap")
}

func TestRotateEveryDay(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "log")
	n := rotating(t, path, map[string]any{"rotateDaily": true})
	write(t, n, "a")
	write(t, n, "b")
	yesterday := time.Now().AddDate(0, 0, -1)
	require.NoError(t, os.Chtimes(path, yesterday, yesterday))
	write(t, n, "c")
	write(t, n, "d")
	assert.Equal(t, map[string]string{"log": "cd", "log.1": "ab"}, contents(t, dir))

	at := func(day, hour int) time.Time { return time.Date(2026, 3, day, hour, 0, 0, 0, time.Local) }
	assert.False(t, startsNewDay(at(1, 0), at(1, 23)))
	assert.True(t, startsNewDay(at(1, 23), at(2, 0)))
	assert.False(t, startsNewDay(at(2, 1), at(1, 23)), "the clock was set back")
}

func TestRotateOnlyWhenAsked(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "log")
	old := time.Now().AddDate(-1, 0, 0)
	for _, config := range []map[string]any{{}, {"action": "overwrite", "rotateMB": 0.000001, "rotateDaily": true}} {
		n := rotating(t, path, config)
		write(t, n, "aa")
		require.NoError(t, os.Chtimes(path, old, old))
		write(t, n, "bb")
		assert.Len(t, contents(t, dir), 1)
	}
	assert.Error(t, (&Node{}).SetConfig(map[string]any{"rotateMB": -1.0}))
	assert.Error(t, (&Node{}).SetConfig(map[string]any{"rotateDaily": true, "keep": 0.0}))
}

// Nothing is moved if the old file may not be written.
func TestRotateOnlyToReleasedFiles(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "log")
	nodetest.Release(t, hostguard.Policy{Files: []string{path, path + ".1"}})
	n := rotating(t, path, map[string]any{"rotateMB": 0.000001, "keep": 2.0})
	write(t, n, "a")
	_, err := nodetest.Run(context.Background(), n, registry.Msg{"payload": "b"})
	require.ErrorIs(t, err, hostguard.ErrFileNotReleased)
	assert.ErrorContains(t, err, "log.2")
	assert.Equal(t, map[string]string{"log": "a"}, contents(t, dir))

	n = rotating(t, path, map[string]any{"rotateMB": 0.000001, "keep": 1.0})
	write(t, n, "b")
	assert.Equal(t, map[string]string{"log": "b", "log.1": "a"}, contents(t, dir))
}

func TestSeveralNodesWriteToOneFile(t *testing.T) {
	dir := t.TempDir()
	var all sync.WaitGroup
	for i := range 4 {
		n := rotating(t, filepath.Join(dir, "log"), map[string]any{"rotateMB": 0.0001, "keep": 1000.0, "appendNewline": true})
		all.Go(func() {
			for j := range 50 {
				_, err := nodetest.Run(context.Background(), n, registry.Msg{"payload": strconv.Itoa(i) + "-" + strconv.Itoa(j)})
				assert.NoError(t, err)
			}
		})
	}
	all.Wait()
	lines := map[string]bool{}
	for name, text := range contents(t, dir) {
		assert.LessOrEqual(t, len(text), 100, name)
		for _, line := range strings.Split(strings.TrimSpace(text), "\n") {
			lines[line] = true
		}
	}
	assert.Len(t, lines, 200)
}
