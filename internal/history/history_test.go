package history

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestHistory(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "project")
	repo := New(dir, "flows", "subflows")

	one := Snapshot{"flows/a.json": []byte("1"), "flows/b.json": []byte("1")}
	versions, err := repo.Log(LogOptions{Limit: 10})
	require.NoError(t, err)
	assert.Empty(t, versions)
	assert.NoDirExists(t, dir, "looking creates nothing")

	first, err := repo.Commit(Save{Files: one, Message: "first", Author: "ada"})
	require.NoError(t, err)
	assert.Equal(t, "ada", first.Author)
	assert.Empty(t, first.Parent)
	_, err = repo.Commit(Save{Files: one, Message: "again", Author: "ada"})
	assert.ErrorIs(t, err, ErrNothingToCommit)

	// A file the user added stays, and is not part of a version.
	require.NoError(t, os.WriteFile(filepath.Join(dir, "README.md"), []byte("hi"), 0o644))

	two := Snapshot{"flows/a.json": []byte("2"), "subflows/s.json": []byte("1")}
	assert.Equal(t, []Change{{"flows/a.json", Modified}, {"flows/b.json", Removed}, {"subflows/s.json", Added}}, Diff(one, two))
	second, err := repo.Commit(Save{Files: two, Message: "second\n\nwith a body", Author: "ada"})
	require.NoError(t, err)
	assert.Equal(t, first.Hash, second.Parent)
	assert.NoFileExists(t, filepath.Join(dir, "flows", "b.json"))
	assert.FileExists(t, filepath.Join(dir, "README.md"))

	// A new instance (a restart) sees the same.
	repo = New(dir, "flows", "subflows")
	version, files, err := repo.Get(first.Hash)
	require.NoError(t, err)
	assert.Equal(t, first, version)
	assert.Equal(t, one, files)
	versions, err = repo.Log(LogOptions{Limit: 10})
	require.NoError(t, err)
	assert.Equal(t, []Version{second, first}, versions)
	versions, err = repo.Log(LogOptions{After: second.Hash, Limit: 10})
	require.NoError(t, err)
	assert.Equal(t, []Version{first}, versions)

	for _, hash := range []string{"", "HEAD", "0123456789012345678901234567890123456789"} {
		_, _, err = repo.Get(hash)
		assert.ErrorIs(t, err, ErrNotFound, hash)
	}
	for _, path := range []string{"../x", "flows/../../x", "other/x.json", ".git/config", "flows", "flows/x", "flows/x/y.json"} {
		_, err = repo.Commit(Save{Files: Snapshot{path: nil}, Message: "bad", Author: "ada"})
		assert.ErrorContains(t, err, "invalid path", path)
	}
}

func TestCommitDoesNotFollowLinksOut(t *testing.T) {
	outside := t.TempDir()
	dir := filepath.Join(t.TempDir(), "project")
	repo := New(dir, "flows")
	_, err := repo.Commit(Save{Files: Snapshot{"flows/a.json": []byte("1")}, Message: "first", Author: "ada"})
	require.NoError(t, err)
	require.NoError(t, os.RemoveAll(filepath.Join(dir, "flows")))
	require.NoError(t, os.Symlink(outside, filepath.Join(dir, "flows")))
	_, err = repo.Commit(Save{Files: Snapshot{"flows/a.json": []byte("2")}, Message: "second", Author: "ada"})
	assert.Error(t, err)
	entries, err := os.ReadDir(outside)
	require.NoError(t, err)
	assert.Empty(t, entries)
}
