package state

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestLibrary(t *testing.T) {
	dir := t.TempDir()
	data, err := OpenDataDir(dir)
	require.NoError(t, err)
	lib := NewLibrary(data)

	entries, err := lib.List("functions")
	require.NoError(t, err)
	assert.Empty(t, entries, "a library nobody saved to is empty")

	require.NoError(t, lib.Put("functions", "Umrechnung/Grad F", []byte("1")))
	require.NoError(t, lib.Put("functions", "Umrechnung", []byte("2")), "an entry may be named like a folder")
	require.NoError(t, lib.Put("functions", "a b (1)", []byte("3")))
	entries, err = lib.List("functions")
	require.NoError(t, err)
	var paths []string
	for _, e := range entries {
		paths = append(paths, e.Path)
	}
	assert.Equal(t, []string{"Umrechnung", "Umrechnung/Grad F", "a b (1)"}, paths)
	got, err := lib.Get("functions", "Umrechnung/Grad F")
	require.NoError(t, err)
	assert.Equal(t, "1", string(got))
	_, err = lib.Get("templates", "a b (1)")
	assert.ErrorIs(t, err, ErrLibraryNotFound)

	require.NoError(t, lib.Delete("functions", "Umrechnung/Grad F"))
	assert.NoDirExists(t, filepath.Join(dir, "library", "functions", "Umrechnung"), "empty folders go")
	assert.ErrorIs(t, lib.Delete("functions", "Umrechnung/Grad F"), ErrLibraryNotFound)
	assert.DirExists(t, filepath.Join(dir, "library", "functions"))
}

func TestLibraryRefusesUnsafePaths(t *testing.T) {
	dir := t.TempDir()
	data, err := OpenDataDir(dir)
	require.NoError(t, err)
	lib := NewLibrary(data)
	require.NoError(t, os.WriteFile(filepath.Join(dir, "secret.json"), []byte("{}"), 0o600))
	for _, path := range []string{"", "..", "../secret", "../../secret", "a/../../../secret", "/etc/passwd", "a//b", "a/", ".hidden",
		`..\secret`, "a\x00b", "con", "NUL.txt", "a.json", "a ", "a.", "a:b", "a/b/c/d/e/f/g"} {
		_, err := lib.Get("flows", path)
		assert.ErrorIs(t, err, ErrLibraryPath, path)
		assert.ErrorIs(t, lib.Put("flows", path, nil), ErrLibraryPath, path)
		assert.ErrorIs(t, lib.Delete("flows", path), ErrLibraryPath, path)
	}
	for _, kind := range []string{"", "..", "../flows", "other"} {
		_, err := lib.List(kind)
		assert.ErrorIs(t, err, ErrLibraryKind, kind)
		assert.ErrorIs(t, lib.Put(kind, "x", nil), ErrLibraryKind, kind)
	}
}
