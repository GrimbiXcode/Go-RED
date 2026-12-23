package file

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/GrimbiXcode/Go-RED/internal/hostguard"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/nodetest"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

func TestWritesOnlyBelowTheReleasedDirectories(t *testing.T) {
	dir, outside := t.TempDir(), t.TempDir()
	victim := filepath.Join(outside, "victim")
	require.NoError(t, os.WriteFile(victim, []byte("old"), 0o600))
	require.NoError(t, os.Symlink(victim, filepath.Join(dir, "link")))
	nodetest.Release(t, hostguard.Policy{Files: []string{dir}})

	run := func(action, name string) error {
		n := &Node{}
		require.NoError(t, n.SetConfig(map[string]any{"filename": map[string]any{"type": "str", "value": name}, "action": action, "createDir": true}))
		_, err := nodetest.Run(context.Background(), n, registry.Msg{"payload": "new"})
		return err
	}
	require.NoError(t, run("overwrite", "reports/a.txt"))
	assert.FileExists(t, filepath.Join(dir, "reports", "a.txt"), "relative names start at the released directory")
	for _, action := range []string{"overwrite", "append", "delete"} {
		for _, name := range []string{victim, "link", filepath.Join(outside, "sub", "x")} {
			assert.ErrorIs(t, run(action, name), hostguard.ErrFileNotReleased, "%s %s", action, name)
		}
	}
	content, err := os.ReadFile(victim)
	require.NoError(t, err)
	assert.Equal(t, "old", string(content))
	assert.NoDirExists(t, filepath.Join(outside, "sub"))
}

func TestStartShowsAPathThatIsNotReleased(t *testing.T) {
	nodetest.Release(t, hostguard.Policy{Files: []string{t.TempDir()}})
	for name, want := range map[string]string{"/etc/x": "path not released on the server", "ok.txt": ""} {
		n := &Node{}
		require.NoError(t, n.SetConfig(map[string]any{"filename": map[string]any{"type": "str", "value": name}}))
		bus, got := registry.NewEventBus(), ""
		bus.OnStatus(func(evt registry.NodeStatusEvent) { got = evt.Status.Text })
		rt := nodetest.Runtime(&nodetest.Recorder{}, registry.RuntimeOptions{NodeID: "x", Events: bus})
		require.NoError(t, n.Start(nodetest.Context(rt), nil))
		assert.Equal(t, want, got)
	}
}
