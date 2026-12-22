package state

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestOpenDataDir(t *testing.T) {
	base := filepath.Join(t.TempDir(), "nested", "data")
	dir, err := OpenDataDir(base)
	require.NoError(t, err)
	assert.DirExists(t, base)
	assert.Equal(t, filepath.Join(base, "flows"), dir.Flows())
	assert.Equal(t, filepath.Join(base, "backups"), dir.Backups())
	assert.Equal(t, filepath.Join(base, "quarantine"), dir.Quarantine())

	blocked := filepath.Join(t.TempDir(), "file")
	require.NoError(t, os.WriteFile(blocked, nil, 0o644))
	_, err = OpenDataDir(filepath.Join(blocked, "data"))
	assert.Error(t, err, "a path blocked by a file")
}

func TestWriteFileAtomic(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "secret.json")

	require.NoError(t, WriteFileAtomic(path, []byte("one"), 0o600))
	require.NoError(t, WriteFileAtomic(path, []byte("two"), 0o600))

	data, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.Equal(t, "two", string(data))
	info, err := os.Stat(path)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o600), info.Mode().Perm())

	entries, err := os.ReadDir(dir)
	require.NoError(t, err)
	assert.Len(t, entries, 1, "no temp files left behind")

	assert.Error(t, WriteFileAtomic(filepath.Join(dir, "missing", "x"), nil, 0o644))
}
