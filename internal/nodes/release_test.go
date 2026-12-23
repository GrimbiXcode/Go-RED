package nodes_test

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/GrimbiXcode/Go-RED/internal/hostguard"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/filein"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/nodetest"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/tlsconfig"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/watch"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

// Every node that takes a path goes through hostguard; file and sqlitedb
// have tests of their own.
func TestNodesReadOnlyReleasedFiles(t *testing.T) {
	outside := filepath.Join(t.TempDir(), "x")
	require.NoError(t, os.WriteFile(outside, []byte("x"), 0o600))
	nodetest.Release(t, hostguard.Policy{Files: []string{t.TempDir()}, Env: []string{"RELEASED"}})
	t.Setenv("TLS_TEST_HIDDEN", "x")

	in := &filein.Node{}
	require.NoError(t, in.SetConfig(map[string]any{"filename": map[string]any{"type": "str", "value": outside}}))
	_, err := nodetest.Run(context.Background(), in, registry.Msg{})
	assert.ErrorIs(t, err, hostguard.ErrFileNotReleased)

	w := &watch.Node{}
	require.NoError(t, w.SetConfig(map[string]any{"files": outside}))
	assert.ErrorIs(t, w.Start(context.Background(), nil), hostguard.ErrFileNotReleased)

	for _, field := range []string{"cert", "key", "ca"} {
		c := &tlsconfig.Node{}
		require.NoError(t, c.SetConfig(map[string]any{"certType": "files", field: outside}))
		_, err = c.TLSConfig()
		assert.ErrorIs(t, err, hostguard.ErrFileNotReleased, field)

		require.NoError(t, c.SetConfig(map[string]any{"certType": "env", field: "TLS_TEST_HIDDEN"}))
		_, err = c.TLSConfig()
		assert.ErrorContains(t, err, "flows.env", field)
	}
}
