// Package dashboard stores the dashboards: which data points
// (internal/points) are shown, in which sections and tiles. A dashboard is
// one file <dataDir>/dashboards/<id>.json.
package dashboard

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/GrimbiXcode/Go-RED/internal/points"
	"github.com/GrimbiXcode/Go-RED/internal/state"
)

// HomeID is the dashboard every server has, empty until a tile is added.
const HomeID = "home"

// SchemaVersion of a dashboard file and of an exported dashboard.
//
//	1: tiles without view and first
//	2: Tile.View, Tile.First; version 1 files are valid as they are, the
//	   number keeps an older build from dropping them
//	3: Tile.Custom, likewise
const SchemaVersion = 3

const (
	maxTiles    = 500
	maxName     = 120
	maxSections = 100
	maxBoards   = 200
	maxHTML     = 200 << 10
	// maxCustomPoints is how many points a custom tile may read.
	maxCustomPoints = 30
)

// Size is how much room a tile takes.
type Size string

// The sizes.
const (
	SizeSmall Size = "small"
	SizeWide  Size = "wide"
	SizeLarge Size = "large"
)

// Sizes are all sizes, for the generated wire types.
var Sizes = []string{string(SizeSmall), string(SizeWide), string(SizeLarge)}

// View is how a tile shows its point.
type View string

// The views. What does not fit the point is shown like ViewAuto.
const (
	// ViewAuto is the control of a point that has one, else its value.
	ViewAuto View = ""
	// ViewValue is the value alone, also for a point with a control.
	ViewValue View = "value"
	// ViewBar is a number on the scale of its range.
	ViewBar View = "bar"
)

// Views are all views, for the generated wire types.
var Views = []string{string(ViewAuto), string(ViewValue), string(ViewBar)}

// Custom is a tile with content of its own. The page runs it in a sandbox
// that sees nothing but the values of Points (web/src/dashboard/CustomTile.tsx).
// A Custom is never changed once it is part of a Dashboard.
type Custom struct {
	Name   string   `json:"name,omitempty"`
	HTML   string   `json:"html"`
	Points []string `json:"points"`
}

func (c *Custom) valid() bool {
	return utf8.RuneCountInString(c.Name) <= maxName && len(c.HTML) <= maxHTML && utf8.ValidString(c.HTML) && len(c.Points) <= maxCustomPoints &&
		!slices.ContainsFunc(c.Points, func(p string) bool { return points.ValidPath(p) != nil })
}

// Tile shows one point, or its Custom content.
type Tile struct {
	ID string `json:"id"`
	// Point is empty for a tile with Custom.
	Point string `json:"point"`
	Size  Size   `json:"size"`
	View  View   `json:"view,omitempty"`
	// First moves the tile to the top on a small screen.
	First  bool    `json:"first,omitempty"`
	Custom *Custom `json:"custom,omitempty"`
}

// Section is a titled group of tiles.
type Section struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Tiles []Tile `json:"tiles"`
}

// Dashboard is a page of sections. Revision counts its changes.
type Dashboard struct {
	ID       string    `json:"id"`
	Name     string    `json:"name"`
	Revision int       `json:"revision"`
	Sections []Section `json:"sections"`
}

// Points returns the paths of the points shown, each once.
func (d *Dashboard) Points() []string {
	seen := map[string]bool{}
	var out []string
	for _, s := range d.Sections {
		for _, t := range s.Tiles {
			paths := []string{t.Point}
			if t.Custom != nil {
				paths = t.Custom.Points
			}
			for _, p := range paths {
				if !seen[p] {
					seen[p] = true
					out = append(out, p)
				}
			}
		}
	}
	return out
}

// Errors of this package.
var (
	ErrNotFound = errors.New("dashboard not found")
	ErrTile     = errors.New("tile not found")
	ErrInvalid  = errors.New("invalid dashboard")
	ErrConflict = errors.New("the dashboard was changed meanwhile")
	ErrHome     = errors.New("the start dashboard cannot be deleted")
	ErrFull     = fmt.Errorf("a dashboard holds at most %d tiles", maxTiles)
)

var validID = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,127}$`)

// validPartID checks the ID of a section or tile, which the browser chooses.
func validPartID(id string) bool { return len(id) <= 64 && validID.MatchString(id) }

type file struct {
	SchemaVersion int `json:"schemaVersion"`
	Dashboard
}

// Store keeps the dashboards.
type Store struct {
	data state.DataDir

	mu       sync.Mutex
	boards   map[string]*Dashboard
	watchers map[string]map[chan struct{}]struct{}
}

// Open reads the dashboards of a data directory. A file that cannot be
// read is moved to the quarantine.
func Open(data state.DataDir) (*Store, error) {
	s := &Store{data: data, boards: map[string]*Dashboard{}, watchers: map[string]map[chan struct{}]struct{}{}}
	entries, err := os.ReadDir(data.Dashboards())
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("read dashboards: %w", err)
	}
	for _, e := range entries {
		id, ok := strings.CutSuffix(e.Name(), ".json")
		if !ok || !e.Type().IsRegular() || !validID.MatchString(id) {
			continue
		}
		path := filepath.Join(data.Dashboards(), e.Name())
		raw, err := os.ReadFile(path)
		if err != nil {
			return nil, fmt.Errorf("read dashboard: %w", err)
		}
		d, err := parse(id, raw)
		if err != nil {
			to, qerr := data.QuarantineFile(path, "dashboard-"+id)
			if qerr != nil {
				return nil, qerr
			}
			slog.Error("dashboard file is damaged, moved to quarantine", "file", to, "err", err)
			continue
		}
		s.boards[id] = d
	}
	return s, nil
}

func parse(id string, raw []byte) (*Dashboard, error) {
	var f file
	if err := json.Unmarshal(raw, &f); err != nil {
		return nil, err
	}
	if f.SchemaVersion < 1 || f.SchemaVersion > SchemaVersion {
		return nil, fmt.Errorf("schema version %d is not supported", f.SchemaVersion)
	}
	if f.ID != id {
		return nil, fmt.Errorf("the file holds dashboard %q", f.ID)
	}
	d := f.Dashboard
	return &d, d.validate()
}

func (d *Dashboard) validate() error {
	if utf8.RuneCountInString(d.Name) > maxName {
		return fmt.Errorf("%w: a name may have at most %d characters", ErrInvalid, maxName)
	}
	if len(d.Sections) > maxSections {
		return fmt.Errorf("%w: at most %d sections", ErrInvalid, maxSections)
	}
	tiles, ids := 0, map[string]bool{}
	for i := range d.Sections {
		sec := &d.Sections[i]
		if !validPartID(sec.ID) || ids[sec.ID] || utf8.RuneCountInString(sec.Name) > maxName {
			return fmt.Errorf("%w: section %d", ErrInvalid, i)
		}
		ids[sec.ID] = true
		if sec.Tiles == nil {
			sec.Tiles = []Tile{}
		}
		for _, t := range sec.Tiles {
			if !validPartID(t.ID) || ids[t.ID] || t.Custom == nil && points.ValidPath(t.Point) != nil ||
				t.Custom != nil && (t.Point != "" || !t.Custom.valid()) ||
				!slices.Contains(Sizes, string(t.Size)) || !slices.Contains(Views, string(t.View)) {
				return fmt.Errorf("%w: tile %q", ErrInvalid, t.ID)
			}
			ids[t.ID] = true
			tiles++
		}
	}
	if tiles > maxTiles {
		return ErrFull
	}
	if d.Sections == nil {
		d.Sections = []Section{}
	}
	return nil
}

// Check reports whether a dashboard with this name and these sections is
// valid.
func Check(name string, sections []Section) error {
	d := (&Dashboard{Name: name, Sections: sections}).clone()
	return d.validate()
}

func (d *Dashboard) clone() Dashboard {
	c := *d
	c.Sections = make([]Section, len(d.Sections))
	for i, s := range d.Sections {
		s.Tiles = append([]Tile{}, s.Tiles...)
		c.Sections[i] = s
	}
	return c
}

// get returns a copy; the caller holds s.mu.
func (s *Store) get(id string) (Dashboard, error) {
	if d := s.boards[id]; d != nil {
		return d.clone(), nil
	}
	if id == HomeID {
		return Dashboard{ID: HomeID, Sections: []Section{}}, nil
	}
	return Dashboard{}, ErrNotFound
}

// Get returns a dashboard.
func (s *Store) Get(id string) (Dashboard, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.get(id)
}

// List returns every dashboard by ID; the home dashboard is always there.
func (s *Store) List() []Dashboard {
	s.mu.Lock()
	defer s.mu.Unlock()
	home, _ := s.get(HomeID)
	out := []Dashboard{home}
	for id, d := range s.boards {
		if id != HomeID {
			out = append(out, d.clone())
		}
	}
	slices.SortFunc(out, func(a, b Dashboard) int { return strings.Compare(a.ID, b.ID) })
	return out
}

// AddTile puts a point into the section with this name, which is created
// at the end if there is none. A point the dashboard shows already gets no
// second tile.
func (s *Store) AddTile(id, section, point string, size Size) (Dashboard, error) {
	if err := points.ValidPath(point); err != nil {
		return Dashboard{}, err
	}
	if size == "" {
		size = SizeSmall
	}
	return s.change(id, func(d *Dashboard) error {
		if slices.Contains(d.Points(), point) {
			return errUnchanged
		}
		i := slices.IndexFunc(d.Sections, func(sec Section) bool { return sec.Name == section })
		if i < 0 {
			d.Sections = append(d.Sections, Section{ID: uuid.NewString(), Name: section})
			i = len(d.Sections) - 1
		}
		d.Sections[i].Tiles = append(d.Sections[i].Tiles, Tile{ID: uuid.NewString(), Point: point, Size: size})
		return nil
	})
}

// RemoveTile takes a tile off a dashboard, and its section with the last
// tile.
func (s *Store) RemoveTile(id, tile string) (Dashboard, error) {
	return s.change(id, func(d *Dashboard) error {
		for i := range d.Sections {
			sec := &d.Sections[i]
			j := slices.IndexFunc(sec.Tiles, func(t Tile) bool { return t.ID == tile })
			if j < 0 {
				continue
			}
			sec.Tiles = slices.Delete(sec.Tiles, j, j+1)
			if len(sec.Tiles) == 0 {
				d.Sections = slices.Delete(d.Sections, i, i+1)
			}
			return nil
		}
		return ErrTile
	})
}

// Create stores a new dashboard. Its ID comes from the name, so the address
// can be read, or is the wanted one if that is free.
func (s *Store) Create(wanted, name string, sections []Section) (Dashboard, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.boards) >= maxBoards {
		return Dashboard{}, fmt.Errorf("%w: at most %d dashboards", ErrInvalid, maxBoards)
	}
	base := wanted
	if !validID.MatchString(base) || len(base) > 100 {
		base = slug(name)
	}
	id := base
	for n := 2; s.taken(id); n++ {
		id = fmt.Sprintf("%s-%d", base, n)
	}
	return s.store(Dashboard{ID: id, Name: name, Revision: 1, Sections: sections})
}

// taken compares without case: some file systems do.
func (s *Store) taken(id string) bool {
	if strings.EqualFold(id, HomeID) {
		return true
	}
	for other := range s.boards {
		if strings.EqualFold(id, other) {
			return true
		}
	}
	return false
}

var umlauts = strings.NewReplacer("ä", "ae", "ö", "oe", "ü", "ue", "ß", "ss")

func slug(name string) string {
	var b strings.Builder
	for _, r := range umlauts.Replace(strings.ToLower(name)) {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9':
			b.WriteRune(r)
		case b.Len() > 0 && !strings.HasSuffix(b.String(), "-"):
			b.WriteByte('-')
		}
		if b.Len() >= 60 {
			break
		}
	}
	if id := strings.Trim(b.String(), "-"); id != "" {
		return id
	}
	return "dashboard"
}

// Publish replaces the name and the sections. revision is the one the
// changes are based on; ErrConflict when somebody else was faster.
func (s *Store) Publish(id string, revision int, name string, sections []Section) (Dashboard, error) {
	return s.change(id, func(d *Dashboard) error {
		if d.Revision != revision {
			return ErrConflict
		}
		d.Name, d.Sections = name, sections
		return nil
	})
}

// Restore brings back a dashboard as it was, whatever is there now.
func (s *Store) Restore(old Dashboard) (Dashboard, error) {
	if !validID.MatchString(old.ID) {
		return Dashboard{}, ErrNotFound
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	d, err := s.get(old.ID)
	if err != nil {
		d = Dashboard{ID: old.ID}
	}
	d.Name, d.Sections = old.Name, old.Sections
	d.Revision++
	return s.store(d)
}

// Delete removes a dashboard; open pages are told that it is gone.
func (s *Store) Delete(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if id == HomeID {
		return ErrHome
	}
	return s.remove(id)
}

// Reset is Delete that also works on the home dashboard, which is empty
// afterwards.
func (s *Store) Reset(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.remove(id)
}

func (s *Store) remove(id string) error {
	if s.boards[id] == nil {
		return ErrNotFound
	}
	if err := os.Remove(filepath.Join(s.data.Dashboards(), id+".json")); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("delete dashboard: %w", err)
	}
	delete(s.boards, id)
	s.wake(id)
	return nil
}

var errUnchanged = errors.New("unchanged")

func (s *Store) change(id string, f func(*Dashboard) error) (Dashboard, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	d, err := s.get(id)
	if err != nil {
		return Dashboard{}, err
	}
	if err := f(&d); errors.Is(err, errUnchanged) {
		return d, nil
	} else if err != nil {
		return Dashboard{}, err
	}
	d.Revision++
	return s.store(d)
}

// store validates and saves d and tells the watchers. The caller holds s.mu.
func (s *Store) store(d Dashboard) (Dashboard, error) {
	d = d.clone()
	if err := d.validate(); err != nil {
		return Dashboard{}, err
	}
	raw, err := json.MarshalIndent(file{SchemaVersion: SchemaVersion, Dashboard: d}, "", "  ")
	if err != nil {
		return Dashboard{}, err
	}
	if err := os.MkdirAll(s.data.Dashboards(), 0o755); err != nil {
		return Dashboard{}, fmt.Errorf("save dashboard: %w", err)
	}
	if err := state.WriteFileAtomic(filepath.Join(s.data.Dashboards(), d.ID+".json"), raw, 0o644); err != nil {
		return Dashboard{}, fmt.Errorf("save dashboard: %w", err)
	}
	stored := d.clone()
	s.boards[d.ID] = &stored
	s.wake(d.ID)
	return d, nil
}

// wake tells the watchers. The caller holds s.mu.
func (s *Store) wake(id string) {
	for c := range s.watchers[id] {
		select {
		case c <- struct{}{}:
		default:
		}
	}
}

// Watch returns a channel that receives after a dashboard changed, until
// stop is called.
func (s *Store) Watch(id string) (changed <-chan struct{}, stop func()) {
	c := make(chan struct{}, 1)
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.watchers[id] == nil {
		s.watchers[id] = map[chan struct{}]struct{}{}
	}
	s.watchers[id][c] = struct{}{}
	return c, func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		delete(s.watchers[id], c)
		if len(s.watchers[id]) == 0 {
			delete(s.watchers, id)
		}
	}
}
