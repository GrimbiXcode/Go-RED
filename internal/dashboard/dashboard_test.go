package dashboard

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/GrimbiXcode/Go-RED/internal/points"
	"github.com/GrimbiXcode/Go-RED/internal/state"
)

func open(t *testing.T) (*Store, state.DataDir) {
	t.Helper()
	data, err := state.OpenDataDir(t.TempDir())
	require.NoError(t, err)
	s, err := Open(data)
	require.NoError(t, err)
	return s, data
}

func TestTiles(t *testing.T) {
	s, data := open(t)
	home, err := s.Get(HomeID)
	require.NoError(t, err)
	assert.Empty(t, home.Sections)
	_, err = s.Get("other")
	assert.ErrorIs(t, err, ErrNotFound)

	changed, stop := s.Watch(HomeID)
	defer stop()
	_, err = s.AddTile(HomeID, "House", "a/b", "")
	require.NoError(t, err)
	<-changed
	d, err := s.AddTile(HomeID, "House", "a/c", SizeWide)
	require.NoError(t, err)
	again, err := s.AddTile(HomeID, "Other", "a/b", "")
	require.NoError(t, err)
	assert.Equal(t, d, again, "a point is shown once")
	assert.Equal(t, 2, d.Revision)
	assert.Equal(t, []string{"a/b", "a/c"}, d.Points())
	assert.Equal(t, SizeSmall, d.Sections[0].Tiles[0].Size)

	_, err = s.AddTile(HomeID, "House", "../x", "")
	assert.ErrorIs(t, err, points.ErrPath)
	_, err = s.AddTile(HomeID, "House", "x", "huge")
	assert.ErrorIs(t, err, ErrInvalid)

	reopened, err := Open(data)
	require.NoError(t, err)
	got, err := reopened.Get(HomeID)
	require.NoError(t, err)
	assert.Equal(t, d, got)

	_, err = s.RemoveTile(HomeID, "nope")
	assert.ErrorIs(t, err, ErrTile)
	for _, tile := range d.Sections[0].Tiles {
		d, err = s.RemoveTile(HomeID, tile.ID)
		require.NoError(t, err)
	}
	assert.Empty(t, d.Sections, "the section goes with its last tile")
}

func TestCopiesAreIndependent(t *testing.T) {
	s, _ := open(t)
	d, err := s.AddTile(HomeID, "S", "p", "")
	require.NoError(t, err)
	d.Sections[0].Tiles[0].Point = "changed"
	got, _ := s.Get(HomeID)
	assert.Equal(t, "p", got.Sections[0].Tiles[0].Point)
}

func TestDamagedFileGoesToQuarantine(t *testing.T) {
	_, data := open(t)
	require.NoError(t, os.MkdirAll(data.Dashboards(), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(data.Dashboards(), "home.json"), []byte("{"), 0o644))
	s, err := Open(data)
	require.NoError(t, err)
	assert.Len(t, s.List(), 1)
	kept, _ := filepath.Glob(filepath.Join(data.Quarantine(), "dashboard-home.*.json"))
	assert.Len(t, kept, 1)
}
