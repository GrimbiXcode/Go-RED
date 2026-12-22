package points

import (
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/GrimbiXcode/Go-RED/internal/registry"
	"github.com/GrimbiXcode/Go-RED/internal/state"
)

func ptr[T any](v T) *T { return &v }

var src = registry.PointSource{FlowID: "f", NodeID: "n"}

func TestNormalize(t *testing.T) {
	for _, c := range []struct {
		kind  Kind
		in    any
		want  any
		shows Kind
	}{
		{KindAuto, 21.5, 21.5, KindNumber},
		{KindAuto, "21.5", 21.5, KindNumber},
		{KindAuto, []byte("-3"), -3.0, KindNumber},
		{KindAuto, true, true, KindBoolean},
		{KindAuto, "false", false, KindBoolean},
		{KindAuto, "inf", "inf", KindText},
		{KindAuto, "0x10", "0x10", KindText},
		{KindAuto, "", "", KindText},
		{KindAuto, map[string]any{"a": 1.0}, `{"a":1}`, KindText},
		{KindText, "0800", "0800", KindText},
		{KindText, 5.0, "5", KindText},
		{KindBoolean, "ON", true, KindBoolean},
		{KindBoolean, 0.0, false, KindBoolean},
	} {
		got, shows, err := normalize(c.kind, c.in)
		require.NoError(t, err, "%v", c.in)
		assert.Equal(t, c.want, got, "%v as %s", c.in, c.kind)
		assert.Equal(t, c.shows, shows, "%v as %s", c.in, c.kind)
	}
	for _, c := range []struct {
		kind Kind
		in   any
	}{{KindAuto, nil}, {KindNumber, "warm"}, {KindNumber, "1e999"}, {KindBoolean, 2.0}, {KindAuto, []byte{0xff}}} {
		_, _, err := normalize(c.kind, c.in)
		assert.Error(t, err, "%v as %s", c.in, c.kind)
	}
}

func TestValidate(t *testing.T) {
	good := Definition{Path: "Büro/temp 1", Limits: Limits{WarnLow: ptr(1.0), AlarmHigh: ptr(9.0)}}
	require.NoError(t, good.Validate())
	assert.Equal(t, KindAuto, good.Kind)
	assert.Equal(t, "temp 1", good.Label())
	for _, path := range []string{"", "/a", "a/", "a//b", "../a", "a/.b", "a\nb", "a/b/c/d/e/f/g"} {
		assert.ErrorIs(t, ValidPath(path), ErrPath, path)
	}
	for _, d := range []Definition{
		{Path: "a", Kind: "gauge"},
		{Path: "a", Decimals: ptr(-1)},
		{Path: "a", ExpectedEvery: -1},
		{Path: "a", Limits: Limits{AlarmLow: ptr(5.0), AlarmHigh: ptr(4.0)}},
	} {
		assert.ErrorIs(t, d.Validate(), ErrInvalid)
	}
}

func TestJudge(t *testing.T) {
	l := Limits{AlarmLow: ptr(0.0), WarnLow: ptr(5.0), WarnHigh: ptr(20.0), AlarmHigh: ptr(30.0)}
	for v, want := range map[float64]Level{-1: LevelAlarm, 0: LevelAlarm, 5: LevelWarning, 6: LevelNormal, 20: LevelWarning, 30: LevelAlarm} {
		level, limit, high := l.Judge(v)
		assert.Equal(t, want, level, "%v", v)
		assert.Equal(t, want != LevelNormal, limit != nil)
		assert.Equal(t, v >= 20, high)
	}
	level, _, _ := l.Judge("text")
	assert.Equal(t, LevelNormal, level)
}

func TestDefinitionsSurviveARestartValuesDoNot(t *testing.T) {
	data, err := state.OpenDataDir(t.TempDir())
	require.NoError(t, err)
	m, err := Open(data)
	require.NoError(t, err)
	require.NoError(t, m.Create(Definition{Path: "a/b", Unit: "°C"}))
	assert.ErrorIs(t, m.Create(Definition{Path: "a/b"}), ErrExists)
	require.NoError(t, m.WritePoint("a/b", 4.0, src))
	require.NoError(t, m.WritePoint("undefined", 4.0, src))

	m, err = Open(data)
	require.NoError(t, err)
	list := m.List()
	require.Len(t, list, 1)
	assert.Equal(t, "°C", list[0].Unit)
	assert.Nil(t, list[0].Value)

	require.NoError(t, m.Delete("a/b"))
	assert.ErrorIs(t, m.Delete("a/b"), ErrNotFound)
	m, err = Open(data)
	require.NoError(t, err)
	assert.Empty(t, m.List())
}

func TestDamagedFileGoesToQuarantine(t *testing.T) {
	data, err := state.OpenDataDir(t.TempDir())
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(data.Points(), []byte(`{"schemaVersion":99}`), 0o644))
	m, err := Open(data)
	require.NoError(t, err)
	assert.Empty(t, m.List())
	kept, err := filepath.Glob(filepath.Join(data.Quarantine(), "points.*.json"))
	require.NoError(t, err)
	assert.Len(t, kept, 1)
}

func TestWritersAndKindChange(t *testing.T) {
	m := NewManager()
	detach := m.AttachPoint("p", src)
	p, ok := m.Get("p")
	require.True(t, ok)
	assert.True(t, p.Active)
	assert.Equal(t, "f", p.Source.FlowID)

	// A redeploy may start the new node before the old one has stopped.
	detach2 := m.AttachPoint("p", src)
	detach()
	detach()
	p, _ = m.Get("p")
	assert.True(t, p.Active)
	detach2()
	_, ok = m.Get("p")
	assert.False(t, ok, "no definition, writer or value")

	require.NoError(t, m.WritePoint("p", "warm", src))
	require.NoError(t, m.Put(Definition{Path: "p", Kind: KindNumber}))
	p, _ = m.Get("p")
	assert.Nil(t, p.Value, "a text is no number")
	assert.Error(t, m.WritePoint("p", "warm", src))
	assert.ErrorIs(t, m.WritePoint("../p", 1.0, src), ErrPath)
}

func TestSubscriptionKeepsOnlyTheNewestValue(t *testing.T) {
	m := NewManager()
	s := m.Subscribe()
	s.Watch([]string{"a", "b"})
	for i := range 1000 {
		require.NoError(t, m.WritePoint("a", i, src))
	}
	require.NoError(t, m.WritePoint("other", 1, src))
	<-s.C()
	got := s.Take()
	require.Len(t, got, 1)
	assert.Equal(t, 999.0, got[0].Value)
	assert.Empty(t, s.Take())

	s.Watch([]string{"b"})
	require.NoError(t, m.WritePoint("a", 1, src))
	assert.Empty(t, s.Take())
	s.Close()
	require.NoError(t, m.WritePoint("b", 1, src))
	assert.Empty(t, s.Take())
}

func TestConcurrentUse(t *testing.T) {
	m := NewManager()
	var wg sync.WaitGroup
	stop := make(chan struct{})
	for range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; ; i++ {
				select {
				case <-stop:
					return
				default:
				}
				if err := m.WritePoint("p", i, src); err != nil && !errors.Is(err, ErrPath) {
					t.Error(err)
				}
				m.AttachPoint("p", src)()
			}
		}()
	}
	s := m.Subscribe()
	for range 50 {
		s.Watch([]string{"p"})
		s.Take()
		_ = m.Put(Definition{Path: "p"})
		m.List()
		_ = m.Delete("p")
		time.Sleep(time.Millisecond)
	}
	s.Close()
	close(stop)
	wg.Wait()
}

func BenchmarkWritePoint(b *testing.B) {
	m := NewManager()
	s := m.Subscribe()
	s.Watch([]string{"p"})
	for i := range b.N {
		_ = m.WritePoint("p", float64(i), src)
	}
}

func TestImportNeverChangesAPoint(t *testing.T) {
	m := NewManager()
	require.NoError(t, m.Put(Definition{Path: "a", Name: "Mine"}))
	require.NoError(t, m.Put(Definition{Path: "same", Unit: "W"}))
	require.NoError(t, m.WritePoint("new", "5", src))
	created, kept, err := m.Import([]Definition{{Path: "a", Name: "Theirs"}, {Path: "same", Unit: "W"}, {Path: "new", Kind: KindNumber, Range: &Range{Max: 10}}})
	require.NoError(t, err)
	assert.Equal(t, []string{"new"}, created)
	assert.Equal(t, []string{"a"}, kept)
	a, _ := m.Get("a")
	assert.Equal(t, "Mine", a.Name)
	assert.Len(t, m.Definitions([]string{"a", "new"}), 2)
	assert.Empty(t, m.Definitions([]string{}))
	assert.Len(t, m.Definitions(nil), 3)

	_, _, err = m.Import([]Definition{{Path: "ok"}, {Path: "bad", Range: &Range{Min: 1, Max: 1}}})
	assert.ErrorIs(t, err, ErrInvalid)
	_, ok := m.Get("ok")
	assert.False(t, ok, "all or nothing")
}

func TestReplaceDefinitions(t *testing.T) {
	data, err := state.OpenDataDir(t.TempDir())
	require.NoError(t, err)
	m, err := Open(data)
	require.NoError(t, err)
	a, b := Definition{Path: "a", Kind: KindNumber, Unit: "C"}, Definition{Path: "b", Kind: KindAuto}
	require.NoError(t, m.Replace([]Definition{a, b}))
	require.NoError(t, m.WritePoint("a", 5, registry.PointSource{}))
	assert.Error(t, m.Replace([]Definition{b, b}))
	assert.Len(t, m.Definitions(nil), 2)

	require.NoError(t, m.Replace([]Definition{b}))
	assert.Len(t, m.Definitions(nil), 1)
	p, ok := m.Get("a")
	require.True(t, ok, "the value stays")
	assert.False(t, p.Defined)
	require.NoError(t, m.Replace([]Definition{a, b}))
	reopened, err := Open(data)
	require.NoError(t, err)
	assert.Equal(t, m.Definitions(nil), reopened.Definitions(nil))
}
