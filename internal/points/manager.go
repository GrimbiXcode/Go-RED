package points

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/GrimbiXcode/Go-RED/internal/registry"
	"github.com/GrimbiXcode/Go-RED/internal/state"
	"github.com/GrimbiXcode/Go-RED/internal/timeline"
)

// schemaVersion of points.json. A change of the shape needs a migration.
//
//	1: definitions without controls
//	2: Definition.Control; version 1 files are valid as they are, the number
//	   keeps an older build from dropping the controls
//	3: Definition.Range, likewise
//	4: Definition.History, likewise
//	5: KindTable, KindImage, Definition.Columns and ControlForm, likewise
const schemaVersion = 5

type file struct {
	SchemaVersion int          `json:"schemaVersion"`
	Points        []Definition `json:"points"`
}

// Point is a point as it stands: definition, value and source.
type Point struct {
	Definition
	// Defined is false for a point a node writes to without a definition.
	Defined bool
	// Shows is the kind of the current value; for KindAuto it follows the
	// values, otherwise it is Kind.
	Shows Kind
	// Value is a float64, bool, string, Table or *Image, nil while there is none.
	Value     any
	UpdatedAt time.Time
	// Source is who wrote the value last, or will write it.
	Source registry.PointSource
	// Active says a running node writes to the point, or takes the commands
	// of a point without feedback, which then set its value.
	Active bool
	// Listening says a running node takes commands.
	Listening bool
	// Command is the last command since the server started, nil if none.
	Command *Command
}

// entry is a point in the manager. Its lock is never held while taking
// Manager.mu.
type entry struct {
	m       *Manager
	mu      sync.Mutex
	def     Definition
	defined bool
	value   any
	shows   Kind
	updated time.Time
	source  registry.PointSource
	writers int
	subs    map[*Subscription]struct{}
	// past records the values, nil without a history.
	past *timeline.Series

	listeners []*listener
	// cmd is the last command. before is the value the point had then: a
	// button is confirmed by a change.
	cmd    *Command
	before any
	timer  *time.Timer
}

// listener is a node that takes the commands of a point.
type listener struct {
	src  registry.PointSource
	take func(registry.PointCommand) bool
}

// Manager keeps the points. Writing a value takes only the lock of that
// point (and a read lock to find it), so flows do not wait for each other,
// nor for a slow dashboard.
type Manager struct {
	file string // "" keeps definitions in memory (tests)
	now  func() time.Time

	// history is set before the first flow runs; nil keeps none.
	history *timeline.Store

	mu     sync.RWMutex
	points map[string]*entry

	lastCommand atomic.Uint64

	// defMu serializes changes of the definitions with writing the file.
	defMu sync.Mutex
}

var _ registry.PointSink = (*Manager)(nil)

// NewManager returns a manager without a file.
func NewManager() *Manager {
	return &Manager{now: time.Now, points: map[string]*entry{}}
}

// Open reads the definitions of a data directory. A file that cannot be
// read is moved to the quarantine, so flows still start.
func Open(data state.DataDir) (*Manager, error) {
	m := NewManager()
	m.file = data.Points()
	raw, err := os.ReadFile(m.file)
	if errors.Is(err, fs.ErrNotExist) {
		return m, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read points: %w", err)
	}
	defs, err := parse(raw)
	if err != nil {
		to, qerr := data.QuarantineFile(m.file, "points")
		if qerr != nil {
			return nil, qerr
		}
		slog.Error("points file is damaged, moved to quarantine; starting without definitions", "file", to, "err", err)
		return m, nil
	}
	for _, d := range defs {
		m.points[d.Path] = &entry{m: m, def: d, defined: true}
	}
	return m, nil
}

// SetHistory starts to record the points that ask for it. It must be called
// before flows run.
func (m *Manager) SetHistory(h *timeline.Store) {
	m.history = h
	for _, d := range m.Definitions(nil) {
		past := m.track(d)
		e := m.find(d.Path, true)
		e.mu.Lock()
		e.past = past
		e.mu.Unlock()
	}
}

// track returns the series of a point, nil if it has none. It may wait for
// the disk, so no entry may be locked.
func (m *Manager) track(d Definition) *timeline.Series {
	if m.history == nil || d.History == 0 {
		return nil
	}
	past, err := m.history.Track(d.Path, d.History)
	if err != nil {
		slog.Error("history is not recorded", "point", d.Path, "err", err)
	}
	return past
}

func parse(raw []byte) ([]Definition, error) {
	var f file
	if err := json.Unmarshal(raw, &f); err != nil {
		return nil, err
	}
	if f.SchemaVersion < 1 || f.SchemaVersion > schemaVersion {
		return nil, fmt.Errorf("schema version %d is not supported", f.SchemaVersion)
	}
	for i := range f.Points {
		if err := f.Points[i].Validate(); err != nil {
			return nil, fmt.Errorf("point %d: %w", i, err)
		}
	}
	return f.Points, nil
}

// find returns the entry of path, creating it if asked to.
func (m *Manager) find(path string, create bool) *entry {
	m.mu.RLock()
	e := m.points[path]
	m.mu.RUnlock()
	if e != nil || !create {
		return e
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if e = m.points[path]; e == nil {
		e = &entry{m: m, def: Definition{Path: path, Kind: KindAuto}}
		m.points[path] = e
	}
	return e
}

func (e *entry) snapshot() Point {
	p := Point{Definition: e.def, Defined: e.defined, Shows: e.shows, Value: e.value, UpdatedAt: e.updated, Source: e.source, Active: e.active()}
	if p.Shows == "" {
		p.Shows = e.def.Kind
	}
	p.Listening = len(e.listeners) > 0
	if p.Active && p.Source.FlowID == "" && p.Listening {
		p.Source = e.listeners[0].src
	}
	if e.cmd != nil {
		c := *e.cmd
		p.Command = &c
	}
	return p
}

// known reports whether the entry is more than a subscriber's wish.
func (e *entry) known() bool {
	return e.defined || e.writers > 0 || e.value != nil || len(e.listeners) > 0
}

// active reports whether somebody sets the value: a node that writes, or for
// a point without feedback one that takes the commands.
func (e *entry) active() bool {
	c := e.def.Control
	return e.writers > 0 || c != nil && c.NoFeedback && len(e.listeners) > 0
}

// record adds the value to the history. The caller holds e.mu.
func (e *entry) record() {
	if e.past != nil {
		e.past.Add(e.value, e.updated)
	}
}

// log records the last command with its status. The caller holds e.mu.
func (e *entry) log() {
	if e.m.history != nil && e.cmd.taken {
		e.m.history.Log(e.cmd.logged(e.def.Path))
	}
}

func (c *Command) logged(path string) timeline.Command {
	return timeline.Command{Path: path, ID: c.ID, At: c.At, User: c.User, Value: c.Value, Status: string(c.Status)}
}

// changed tells the subscribers. The caller holds e.mu.
func (e *entry) changed() {
	if e.past != nil {
		e.past.SetActive(e.active(), e.value)
	}
	for s := range e.subs {
		s.mark(e.def.Path)
	}
}

// AttachPoint implements registry.PointSink: a node that writes to path
// runs from now until detach is called.
func (m *Manager) AttachPoint(path string, src registry.PointSource) (detach func()) {
	if ValidPath(path) != nil {
		return func() {}
	}
	e := m.find(path, true)
	e.mu.Lock()
	e.writers++
	if e.value == nil {
		e.source = src
	}
	e.changed()
	e.mu.Unlock()
	return sync.OnceFunc(func() {
		e.mu.Lock()
		defer e.mu.Unlock()
		e.writers--
		e.changed()
	})
}

// WritePoint implements registry.PointSink: it sets the value of a point.
// An undefined point follows the kind of its values.
func (m *Manager) WritePoint(path string, value any, src registry.PointSource) error {
	if err := ValidPath(path); err != nil {
		return err
	}
	e := m.find(path, true)
	e.mu.Lock()
	defer e.mu.Unlock()
	v, shows, err := normalize(e.def.Kind, value)
	if err != nil {
		return err
	}
	e.value, e.shows, e.updated, e.source = v, shows, m.now().UTC(), src
	e.record()
	e.confirm()
	e.changed()
	return nil
}

// Get returns a point; ok is false when it has neither definition, writer
// nor value.
func (m *Manager) Get(path string) (Point, bool) {
	e := m.find(path, false)
	if e == nil {
		return Point{Definition: Definition{Path: path, Kind: KindAuto}, Shows: KindAuto}, false
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.snapshot(), e.known()
}

// List returns every point, by path.
func (m *Manager) List() []Point {
	m.mu.RLock()
	entries := make([]*entry, 0, len(m.points))
	for _, e := range m.points {
		entries = append(entries, e)
	}
	m.mu.RUnlock()
	out := make([]Point, 0, len(entries))
	for _, e := range entries {
		e.mu.Lock()
		if e.known() {
			out = append(out, e.snapshot())
		}
		e.mu.Unlock()
	}
	slices.SortFunc(out, func(a, b Point) int { return strings.Compare(a.Path, b.Path) })
	return out
}

// Create defines a new point; ErrExists when it is defined already.
func (m *Manager) Create(d Definition) error { return m.define(d, false) }

// Put defines a point or replaces its definition.
func (m *Manager) Put(d Definition) error { return m.define(d, true) }

// Import defines the points that are not defined yet, all at once. kept are
// those that exist with another definition; an import never changes them.
func (m *Manager) Import(defs []Definition) (created, kept []string, err error) {
	created, kept = []string{}, []string{}
	for i := range defs {
		if err := defs[i].Validate(); err != nil {
			return nil, nil, err
		}
	}
	m.defMu.Lock()
	defer m.defMu.Unlock()
	all := m.definitions()
	var added []Definition
	for _, d := range defs {
		if i := slices.IndexFunc(all, func(o Definition) bool { return o.Path == d.Path }); i < 0 {
			all, added, created = append(all, d), append(added, d), append(created, d.Path)
		} else if !reflect.DeepEqual(all[i], d) {
			kept = append(kept, d.Path)
		}
	}
	if len(added) == 0 {
		return created, kept, nil
	}
	if err := m.save(all); err != nil {
		return nil, nil, err
	}
	for _, d := range added {
		m.apply(d)
	}
	return created, kept, nil
}

// Replace makes defs all the definitions there are. Points that lose theirs
// keep their value and, on disk, their history, so both are there when the
// definition comes back.
func (m *Manager) Replace(defs []Definition) error {
	keep := map[string]bool{}
	for i := range defs {
		if err := defs[i].Validate(); err != nil {
			return err
		}
		if keep[defs[i].Path] {
			return fmt.Errorf("%w: %s is defined twice", ErrInvalid, defs[i].Path)
		}
		keep[defs[i].Path] = true
	}
	m.defMu.Lock()
	defer m.defMu.Unlock()
	old := map[string]Definition{}
	for _, d := range m.definitions() {
		old[d.Path] = d
	}
	if err := m.save(slices.Clone(defs)); err != nil {
		return err
	}
	for _, d := range defs {
		if was, ok := old[d.Path]; !ok || !reflect.DeepEqual(was, d) {
			m.apply(d)
		}
	}
	for path := range old {
		if !keep[path] {
			m.apply(Definition{Path: path, Kind: KindAuto})
			e := m.find(path, true)
			e.mu.Lock()
			e.defined = false
			e.changed()
			e.mu.Unlock()
		}
	}
	return nil
}

// Definitions returns the definitions of these points, by path; of all
// points when paths is nil.
func (m *Manager) Definitions(paths []string) []Definition {
	m.defMu.Lock()
	defer m.defMu.Unlock()
	return slices.DeleteFunc(m.definitions(), func(d Definition) bool { return paths != nil && !slices.Contains(paths, d.Path) })
}

func (m *Manager) define(d Definition, replace bool) error {
	if err := d.Validate(); err != nil {
		return err
	}
	m.defMu.Lock()
	defer m.defMu.Unlock()
	defs := m.definitions()
	i := slices.IndexFunc(defs, func(o Definition) bool { return o.Path == d.Path })
	switch {
	case i < 0:
		defs = append(defs, d)
	case !replace:
		return ErrExists
	default:
		defs[i] = d
	}
	if err := m.save(defs); err != nil {
		return err
	}
	m.apply(d)
	return nil
}

// apply puts a saved definition to use.
func (m *Manager) apply(d Definition) {
	past := m.track(d)
	e := m.find(d.Path, true)
	e.mu.Lock()
	defer e.mu.Unlock()
	if past == nil && e.past != nil {
		e.past.SetActive(false, nil)
	}
	e.past = past
	if !reflect.DeepEqual(e.def.Control, d.Control) {
		e.dropCommand(CommandUnconfirmed)
	}
	e.def, e.defined = d, true
	if e.value != nil {
		// A value that does not fit the new kind is not shown any more.
		if v, shows, err := normalize(d.Kind, e.value); err == nil {
			e.value, e.shows = v, shows
		} else {
			e.value, e.shows, e.updated = nil, "", time.Time{}
		}
	}
	e.changed()
}

// Delete removes a definition, the last value and the history. A node that still writes
// to the path brings the point back, without a definition.
func (m *Manager) Delete(path string) error {
	m.defMu.Lock()
	defer m.defMu.Unlock()
	if _, ok := m.Get(path); !ok {
		return ErrNotFound
	}
	defs := m.definitions()
	kept := slices.DeleteFunc(slices.Clone(defs), func(d Definition) bool { return d.Path == path })
	if len(kept) != len(defs) {
		if err := m.save(kept); err != nil {
			return err
		}
	}
	// The entry stays: writers and subscribers hold on to it.
	e := m.find(path, true)
	e.mu.Lock()
	e.past = nil
	e.def, e.defined = Definition{Path: path, Kind: KindAuto}, false
	e.value, e.shows, e.updated = nil, "", time.Time{}
	e.dropCommand(CommandUnconfirmed)
	e.changed()
	e.mu.Unlock() // removing the history may wait for the disk
	if m.history != nil {
		if err := m.history.Drop(path); err != nil {
			slog.Error("history could not be removed", "point", path, "err", err)
		}
	}
	return nil
}

func (m *Manager) definitions() []Definition {
	var defs []Definition
	for _, p := range m.List() {
		if p.Defined {
			defs = append(defs, p.Definition)
		}
	}
	return defs
}

func (m *Manager) save(defs []Definition) error {
	if m.file == "" {
		return nil
	}
	slices.SortFunc(defs, func(a, b Definition) int { return strings.Compare(a.Path, b.Path) })
	if defs == nil {
		defs = []Definition{}
	}
	data, err := json.MarshalIndent(file{SchemaVersion: schemaVersion, Points: defs}, "", "  ")
	if err != nil {
		return err
	}
	if err := state.WriteFileAtomic(m.file, data, 0o644); err != nil {
		return fmt.Errorf("save points: %w", err)
	}
	return nil
}

// Subscription collects which of its points changed since the last Take.
// It never holds up a writer: a point that changes many times in between
// is in the set once, and the reader gets its newest value.
type Subscription struct {
	m     *Manager
	c     chan struct{}
	mu    sync.Mutex
	dirty map[string]struct{}
	// paths is only touched by Watch and Close.
	paths map[string]*entry
}

// Subscribe returns a subscription without points; see Watch.
func (m *Manager) Subscribe() *Subscription {
	return &Subscription{m: m, c: make(chan struct{}, 1), dirty: map[string]struct{}{}, paths: map[string]*entry{}}
}

// C receives when there is something to Take.
func (s *Subscription) C() <-chan struct{} { return s.c }

// Watch sets the points of the subscription. Watch and Close must not be
// called concurrently.
func (s *Subscription) Watch(paths []string) {
	want := make(map[string]struct{}, len(paths))
	for _, p := range paths {
		if ValidPath(p) == nil {
			want[p] = struct{}{}
		}
	}
	for path, e := range s.paths {
		if _, ok := want[path]; !ok {
			e.mu.Lock()
			delete(e.subs, s)
			e.mu.Unlock()
			delete(s.paths, path)
		}
	}
	for path := range want {
		if _, ok := s.paths[path]; ok {
			continue
		}
		e := s.m.find(path, true)
		e.mu.Lock()
		if e.subs == nil {
			e.subs = map[*Subscription]struct{}{}
		}
		e.subs[s] = struct{}{}
		e.mu.Unlock()
		s.paths[path] = e
	}
}

// Take returns the points that changed since the last call, as they are
// now, by path.
func (s *Subscription) Take() []Point {
	s.mu.Lock()
	dirty := s.dirty
	s.dirty = map[string]struct{}{}
	s.mu.Unlock()
	out := make([]Point, 0, len(dirty))
	for path := range dirty {
		if e := s.paths[path]; e != nil {
			e.mu.Lock()
			out = append(out, e.snapshot())
			e.mu.Unlock()
		}
	}
	slices.SortFunc(out, func(a, b Point) int { return strings.Compare(a.Path, b.Path) })
	return out
}

// Close ends the subscription.
func (s *Subscription) Close() { s.Watch(nil) }

func (s *Subscription) mark(path string) {
	s.mu.Lock()
	s.dirty[path] = struct{}{}
	s.mu.Unlock()
	select {
	case s.c <- struct{}{}:
	default:
	}
}
