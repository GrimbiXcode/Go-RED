package hostguard

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestLookupEnvHidesServerSettings(t *testing.T) {
	t.Setenv("GORED_AUTH_TOKEN", "secret")
	t.Setenv("HOSTGUARD_PLAIN", "plain")

	for _, name := range []string{"GORED_AUTH_TOKEN", "gored_auth_token", "GORED_"} {
		v, ok := LookupEnv(name)
		assert.False(t, ok, name)
		assert.Empty(t, v, name)
	}
	v, ok := LookupEnv("HOSTGUARD_PLAIN")
	assert.True(t, ok)
	assert.Equal(t, "plain", v)
}

func TestEnvironLeavesServerSettingsOut(t *testing.T) {
	t.Setenv("GORED_CREDENTIAL_SECRET", "secret")
	t.Setenv("HOSTGUARD_PLAIN", "plain")
	env := Environ()
	assert.NotContains(t, env, "GORED_CREDENTIAL_SECRET=secret")
	assert.Contains(t, env, "HOSTGUARD_PLAIN=plain")
}

// checkFile is File without the path.
func checkFile(name string) error {
	_, err := File(name)
	return err
}

// protect registers files for one test.
func protect(t *testing.T, files ...string) {
	t.Helper()
	protectedMu.Lock()
	before := protected
	protectedMu.Unlock()
	t.Cleanup(func() {
		protectedMu.Lock()
		protected = before
		protectedMu.Unlock()
	})
	Protect(files...)
}

func TestFileFindsProtectedFilesByAnyPath(t *testing.T) {
	dir := t.TempDir()
	secret := filepath.Join(dir, "secret.key")
	plain := filepath.Join(dir, "plain.txt")
	require.NoError(t, os.WriteFile(secret, []byte("s"), 0o600))
	require.NoError(t, os.WriteFile(plain, []byte("p"), 0o600))
	link, linkedDir, hard := filepath.Join(dir, "link"), filepath.Join(t.TempDir(), "dir"), filepath.Join(dir, "hard")
	require.NoError(t, os.Symlink(secret, link))
	require.NoError(t, os.Symlink(dir, linkedDir))
	require.NoError(t, os.Link(secret, hard))
	protect(t, secret, filepath.Join(dir, "later.key"), "")

	for _, name := range []string{
		secret, link, hard,
		filepath.Join(linkedDir, "secret.key"),
		dir + "/sub/../secret.key",
		filepath.Join(dir, "later.key"),
		filepath.Join(linkedDir, "later.key"),
	} {
		assert.ErrorIs(t, checkFile(name), ErrProtected, name)
	}
	for _, name := range []string{plain, filepath.Join(dir, "new.txt"), filepath.Join(dir, "missing", "later.key")} {
		assert.NoError(t, checkFile(name), name)
	}
}

func TestFileFindsARelativePath(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	require.NoError(t, os.WriteFile("secret.key", []byte("s"), 0o600))
	protect(t, "secret.key")
	assert.ErrorIs(t, checkFile("./secret.key"), ErrProtected)
	assert.ErrorIs(t, checkFile(filepath.Join(dir, "secret.key")), ErrProtected)
}

func TestFileRefusesTheEnvironmentOfProcesses(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("needs /proc")
	}
	for _, name := range []string{
		"/proc/self/environ", "/proc/self/cmdline", "/proc/thread-self/environ",
		"/proc/self/root/proc/self/environ", "/proc/1/environ",
	} {
		assert.ErrorIs(t, checkFile(name), ErrProtected, name)
	}
	for _, name := range []string{"/proc/loadavg", "/proc/cmdline", "/proc/self/status"} {
		assert.NoError(t, checkFile(name), name)
	}
}
