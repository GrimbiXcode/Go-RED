package hostguard

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// use puts a policy in force for one test.
func use(t *testing.T, p Policy) {
	t.Helper()
	before, err := SetPolicy(p)
	require.NoError(t, err)
	t.Cleanup(func() { active.Store(&before) })
}

func TestFileStaysInsideTheReleasedDirectories(t *testing.T) {
	base := t.TempDir()
	root, second, outside := filepath.Join(base, "root"), filepath.Join(base, "second"), filepath.Join(base, "root-other")
	for _, dir := range []string{root, second, outside, filepath.Join(root, "sub")} {
		require.NoError(t, os.MkdirAll(dir, 0o755))
	}
	single := filepath.Join(base, "single.txt")
	for _, f := range []string{single, filepath.Join(outside, "secret"), filepath.Join(root, "in")} {
		require.NoError(t, os.WriteFile(f, nil, 0o600))
	}
	for link, target := range map[string]string{
		"to-dir": outside, "to-file": filepath.Join(outside, "secret"), "to-new": filepath.Join(outside, "new"),
		"loop": filepath.Join(root, "loop"), "inside": filepath.Join(root, "sub"),
	} {
		require.NoError(t, os.Symlink(target, filepath.Join(root, link)))
	}
	// The released directory may itself be a link.
	linked := filepath.Join(base, "linked")
	require.NoError(t, os.Symlink(second, linked))
	use(t, Policy{Files: []string{root, linked, single}})

	for name, want := range map[string]string{
		"new.txt":                             filepath.Join(root, "new.txt"),
		"sub/deep/new.txt":                    filepath.Join(root, "sub", "deep", "new.txt"),
		filepath.Join(root, "in"):             filepath.Join(root, "in"),
		filepath.Join(root, "inside", "x"):    filepath.Join(root, "inside", "x"),
		root:                                  root,
		filepath.Join(second, "x"):            filepath.Join(second, "x"),
		filepath.Join(linked, "x"):            filepath.Join(linked, "x"),
		single:                                single,
		root + "/../second/x":                 filepath.Join(second, "x"),
		filepath.Join(root, "..data", "file"): filepath.Join(root, "..data", "file"),
	} {
		got, err := File(name)
		require.NoError(t, err, name)
		assert.Equal(t, want, got, name)
	}
	for _, name := range []string{
		filepath.Join(outside, "secret"), filepath.Join(outside, "new"), "../root-other/secret", "/etc/passwd", base,
		"to-dir/secret", "to-dir/new", "to-file", "to-new", "to-new/x", "loop", "in/x",
	} {
		_, err := File(name)
		assert.ErrorIs(t, err, ErrFileNotReleased, name)
	}
}

func TestFileWithoutLimitsAndWithNothing(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	got, err := File("x")
	require.NoError(t, err)
	assert.Equal(t, "x", filepath.Base(got))
	assert.True(t, filepath.IsAbs(got))
	assert.False(t, FilesRestricted())

	use(t, Policy{})
	assert.True(t, FilesRestricted())
	_, err = File("x")
	assert.ErrorIs(t, err, ErrFileNotReleased)
}

func TestSecretFilesStayClosedInAReleasedDirectory(t *testing.T) {
	dir := t.TempDir()
	secret := filepath.Join(dir, "secret.key")
	protect(t, secret)
	for _, files := range [][]string{{dir}, {Everything}} {
		use(t, Policy{Files: files})
		_, err := File(secret)
		assert.ErrorIs(t, err, ErrProtected)
	}
}

func TestEnvShowsOnlyReleasedVariables(t *testing.T) {
	for _, name := range []string{"PLANT_LINE", "PLANT", "DB_PASSWORD", "GORED_AUTH_TOKEN", "TZ"} {
		t.Setenv(name, "v")
	}
	use(t, Policy{Env: []string{"PLANT_*", "GORED_*"}})
	for name, want := range map[string]bool{"PLANT_LINE": true, "PLANT": false, "DB_PASSWORD": false, "GORED_AUTH_TOKEN": false, "TZ": true, "PATH": true} {
		_, ok := LookupEnv(name)
		assert.Equal(t, want, ok, name)
	}
	env := CommandEnviron()
	assert.Contains(t, env, "PLANT_LINE=v")
	assert.NotContains(t, env, "DB_PASSWORD=v")
	assert.NotContains(t, env, "GORED_AUTH_TOKEN=v")

	use(t, Policy{Env: []string{Everything}})
	_, ok := LookupEnv("DB_PASSWORD")
	assert.True(t, ok)
	_, ok = LookupEnv("GORED_AUTH_TOKEN")
	assert.False(t, ok, "never the server's settings")
}

func TestCommandRunsOnlyWhatIsReleased(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("needs executable bits and links")
	}
	dir := t.TempDir()
	bin, tools := filepath.Join(dir, "bin"), filepath.Join(dir, "tools")
	require.NoError(t, os.MkdirAll(bin, 0o755))
	require.NoError(t, os.MkdirAll(filepath.Join(tools, "sub"), 0o755))
	for _, f := range []string{filepath.Join(bin, "busybox"), filepath.Join(tools, "a"), filepath.Join(tools, "sub", "b")} {
		require.NoError(t, os.WriteFile(f, []byte("#!/bin/sh\n"), 0o755)) //nolint:gosec
	}
	// As in the Docker image: every command is a link to BusyBox.
	for _, name := range []string{"date", "sh"} {
		require.NoError(t, os.Symlink("busybox", filepath.Join(bin, name)))
	}
	t.Setenv("PATH", bin)

	_, err := Command("date")
	assert.ErrorIs(t, err, ErrCommandNotReleased, "nothing is released by default")
	assert.False(t, CommandsReleased())

	use(t, Policy{Files: []string{t.TempDir()}, Commands: []string{"date", tools + "/*"}})
	real, err := filepath.EvalSymlinks(bin)
	require.NoError(t, err)
	for _, name := range []string{"date", filepath.Join(bin, "date")} {
		got, err := Command(name)
		require.NoError(t, err, name)
		assert.Equal(t, filepath.Join(real, "date"), got)
	}
	_, err = Command(filepath.Join(tools, "a"))
	assert.NoError(t, err)
	for _, name := range []string{"sh", "busybox", filepath.Join(bin, "sh"), filepath.Join(tools, "sub", "b"), "missing", ""} {
		_, err := Command(name)
		assert.ErrorIs(t, err, ErrCommandNotReleased, name)
	}

	use(t, Policy{Commands: []string{Everything}})
	got, err := Command("anything")
	require.NoError(t, err)
	assert.Equal(t, "anything", got)
}

func TestPolicyCheck(t *testing.T) {
	dir := t.TempDir()
	tool := filepath.Join(dir, "tool")
	require.NoError(t, os.WriteFile(tool, nil, 0o755)) //nolint:gosec
	for name, p := range map[string]Policy{
		"flows could replace the command":   {Files: []string{dir}, Commands: []string{tool}},
		"flows could add commands":          {Files: []string{dir}, Commands: []string{dir + "/*"}},
		"star in the middle of a variable":  {Env: []string{"A*B"}},
		"a value instead of a name":         {Env: []string{"A=b"}},
		"star in the middle of a directory": {Commands: []string{"/opt/*/bin/*"}},
	} {
		_, err := SetPolicy(p)
		assert.Error(t, err, name)
	}
	assert.NoError(t, Policy{Files: []string{t.TempDir()}, Env: []string{"A", "B_*", "*"}, Commands: []string{tool, "no-such-command"}}.Check())
}
