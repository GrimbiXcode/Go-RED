package dashboard

import (
	"os"
	"path/filepath"
	"strings"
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

func section(id string, tiles ...Tile) Section { return Section{ID: id, Name: id, Tiles: tiles} }

func TestPublish(t *testing.T) {
	s, data := open(t)
	changed, stop := s.Watch(HomeID)
	defer stop()
	tile := Tile{ID: "t1", Point: "a", Size: SizeWide, View: ViewBar, First: true}
	d, err := s.Publish(HomeID, 0, "Home", []Section{section("s1", tile), section("s2")})
	require.NoError(t, err)
	assert.Equal(t, 1, d.Revision)
	<-changed

	_, err = s.Publish(HomeID, 0, "Late", nil)
	assert.ErrorIs(t, err, ErrConflict)
	for name, sections := range map[string][]Section{
		"same id twice": {section("s1", tile), section("s2", tile)},
		"bad id":        {section("../x")},
		"bad view":      {section("s", Tile{ID: "t", Point: "a", Size: SizeSmall, View: "gauge"})},
		"bad point":     {section("s", Tile{ID: "t", Point: "", Size: SizeSmall})},
	} {
		_, err = s.Publish(HomeID, 1, "", sections)
		assert.ErrorIs(t, err, ErrInvalid, name)
	}
	reopened, err := Open(data)
	require.NoError(t, err)
	got, _ := reopened.Get(HomeID)
	assert.Equal(t, d, got, "nothing refused was stored")
}

func TestCreateAndDelete(t *testing.T) {
	s, data := open(t)
	for want, name := range map[string]string{"kueche-bad": " Küche & Bad ", "dashboard": "温室", "home-2": "Home"} {
		d, err := s.Create("", name, nil)
		require.NoError(t, err)
		assert.Equal(t, want, d.ID)
	}
	d, err := s.Create("KUECHE-bad", "x", nil)
	require.NoError(t, err)
	assert.Equal(t, "KUECHE-bad-2", d.ID, "file systems may ignore case")
	d, err = s.Create("../../etc", "Plan", nil)
	require.NoError(t, err)
	assert.Equal(t, "plan", d.ID)

	changed, stop := s.Watch("plan")
	defer stop()
	require.NoError(t, s.Delete("plan"))
	<-changed
	assert.ErrorIs(t, s.Delete("plan"), ErrNotFound)
	assert.ErrorIs(t, s.Delete(HomeID), ErrHome)
	reopened, err := Open(data)
	require.NoError(t, err)
	assert.Len(t, reopened.List(), 5)

	d, err = s.Restore(Dashboard{ID: "plan", Name: "Plan", Sections: []Section{section("s")}})
	require.NoError(t, err)
	assert.Equal(t, 1, d.Revision)
	d, err = s.Restore(d)
	require.NoError(t, err)
	assert.Equal(t, 2, d.Revision, "open pages see a new revision")
}

func TestReadsVersion1(t *testing.T) {
	_, data := open(t)
	require.NoError(t, os.MkdirAll(data.Dashboards(), 0o755))
	raw := `{"schemaVersion":1,"id":"home","name":"","revision":3,"sections":[{"id":"s","name":"S","tiles":[{"id":"t","point":"a","size":"small"}]}]}`
	require.NoError(t, os.WriteFile(filepath.Join(data.Dashboards(), "home.json"), []byte(raw), 0o644))
	s, err := Open(data)
	require.NoError(t, err)
	d, err := s.Publish(HomeID, 3, "", nil)
	require.NoError(t, err)
	assert.Equal(t, 4, d.Revision)
}

func TestCustomTiles(t *testing.T) {
	s, _ := open(t)
	custom := &Custom{Name: "Mine", HTML: "<b data-point=a></b>", Points: []string{"a", "b"}}
	d, err := s.Create("", "Board", []Section{section("s", Tile{ID: "c", Size: SizeWide, Custom: custom}, Tile{ID: "t", Point: "b", Size: SizeSmall})})
	require.NoError(t, err)
	assert.Equal(t, []string{"a", "b"}, d.Points())
	for _, bad := range []Tile{
		{ID: "x", Size: SizeSmall},
		{ID: "x", Size: SizeSmall, Point: "a", Custom: custom},
		{ID: "x", Size: SizeSmall, Custom: &Custom{Points: []string{"../a"}}},
		{ID: "x", Size: SizeSmall, Custom: &Custom{HTML: strings.Repeat("x", maxHTML+1)}},
	} {
		assert.Error(t, Check("Board", []Section{section("s", bad)}))
	}
}
