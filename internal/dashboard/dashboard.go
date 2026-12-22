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

const (
	schemaVersion = 1
	maxTiles      = 500
	maxName       = 120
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

// Tile shows one point.
type Tile struct {
	ID    string `json:"id"`
	Point string `json:"point"`
	Size  Size   `json:"size"`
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
			if !seen[t.Point] {
				seen[t.Point] = true
				out = append(out, t.Point)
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
	ErrFull     = fmt.Errorf("a dashboard holds at most %d tiles", maxTiles)
)

var validID = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,127}$`)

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
	if f.SchemaVersion != schemaVersion {
		return nil, fmt.Errorf("schema version %d is not supported", f.SchemaVersion)
	}
	if f.ID != id {
		return nil, fmt.Errorf("the file holds dashboard %q", f.ID)
	}
	d := f.Dashboard
	return &d, d.validate()
}

func (d *Dashboard) validate() error {
	tiles, ids := 0, map[string]bool{}
	for i := range d.Sections {
		sec := &d.Sections[i]
		if sec.ID == "" || ids[sec.ID] || utf8.RuneCountInString(sec.Name) > maxName {
			return fmt.Errorf("%w: section %d", ErrInvalid, i)
		}
		ids[sec.ID] = true
		if sec.Tiles == nil {
			sec.Tiles = []Tile{}
		}
		for _, t := range sec.Tiles {
			if t.ID == "" || ids[t.ID] || points.ValidPath(t.Point) != nil || !slices.Contains(Sizes, string(t.Size)) {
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
	if err := d.validate(); err != nil {
		return Dashboard{}, err
	}
	raw, err := json.MarshalIndent(file{SchemaVersion: schemaVersion, Dashboard: d}, "", "  ")
	if err != nil {
		return Dashboard{}, err
	}
	if err := os.MkdirAll(s.data.Dashboards(), 0o755); err != nil {
		return Dashboard{}, fmt.Errorf("save dashboard: %w", err)
	}
	if err := state.WriteFileAtomic(filepath.Join(s.data.Dashboards(), id+".json"), raw, 0o644); err != nil {
		return Dashboard{}, fmt.Errorf("save dashboard: %w", err)
	}
	stored := d.clone()
	s.boards[id] = &stored
	for c := range s.watchers[id] {
		select {
		case c <- struct{}{}:
		default:
		}
	}
	return d, nil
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
