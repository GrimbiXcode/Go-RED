package hostguard

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A directory as Kubernetes mounts it: links to files behind ..data.
func secretsDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	version := filepath.Join(dir, "..2026")
	require.NoError(t, os.Mkdir(version, 0o755))
	for name, value := range map[string]string{"mqtt": "pass word\n", "key.pem": "a\r\nb\r\n", "empty": "\n", "own": "server"} {
		require.NoError(t, os.WriteFile(filepath.Join(version, name), []byte(value), 0o600))
	}
	require.NoError(t, os.Symlink("..2026", filepath.Join(dir, "..data")))
	for _, name := range []string{"mqtt", "key.pem", "empty", "own"} {
		require.NoError(t, os.Symlink(filepath.Join("..data", name), filepath.Join(dir, name)))
	}
	require.NoError(t, os.Mkdir(filepath.Join(dir, "folder"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(dir, ".hidden"), []byte("x"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "with space"), []byte("x"), 0o600))
	return dir
}

func TestSecrets(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("links need a privilege on Windows")
	}
	dir := secretsDir(t)
	protect(t, filepath.Join(dir, "own"))
	outside := filepath.Join(t.TempDir(), "outside")
	require.NoError(t, os.WriteFile(outside, []byte("x"), 0o600))

	names, released := Secrets()
	assert.Empty(t, names)
	assert.False(t, released)
	_, err := Secret("mqtt")
	assert.ErrorIs(t, err, ErrNoSecrets)

	use(t, Policy{Files: []string{Everything}, Secrets: dir})
	names, released = Secrets()
	assert.Equal(t, []string{"empty", "key.pem", "mqtt"}, names, "not the server's own")
	assert.True(t, released)
	for name, want := range map[string]string{"mqtt": "pass word", "key.pem": "a\r\nb"} {
		got, err := Secret(name)
		require.NoError(t, err)
		assert.Equal(t, want, got)
	}
	for _, name := range []string{"", "empty", "own", "folder", ".hidden", "..data", "../" + filepath.Base(dir) + "/mqtt", outside, "nope"} {
		got, err := Secret(name)
		require.Error(t, err, name)
		assert.Empty(t, got)
		assert.NotContains(t, err.Error(), dir, "a flow's author need not know where they are")
	}

	// Not as files, by whatever name, even if everything is released.
	link := filepath.Join(t.TempDir(), "link")
	require.NoError(t, os.Symlink(dir, link))
	for _, name := range []string{filepath.Join(dir, "mqtt"), filepath.Join(dir, "..2026", "mqtt"), filepath.Join(link, "mqtt"), filepath.Join(dir, "new"), dir} {
		_, err := File(name)
		assert.ErrorIs(t, err, ErrProtected, name)
	}
	_, err = File(outside)
	assert.NoError(t, err)
	use(t, Policy{Files: []string{dir}, Secrets: dir})
	_, err = File("mqtt")
	assert.ErrorIs(t, err, ErrProtected)
}
