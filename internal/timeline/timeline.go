// Package timeline keeps the history of data points in a SQLite file.
//
// It is made for a small machine with a memory card, not as a time series
// database. Numbers are condensed while they arrive: a row holds minimum,
// maximum and mean of 10 s (kept for two days) and of 5 min (kept as long as
// the point asks for), so neither the file nor a query grows with the number
// of messages. Booleans are kept as changes. Rows are written in batches; a
// crash loses at most the last one.
//
// A mark without a value says that nobody wrote the point from then on. It
// keeps a chart from drawing a line over the time in which nothing is known.
package timeline

import (
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net/url"
	"os"
	"path/filepath"
	"sync"
	"time"

	"modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"

	"github.com/GrimbiXcode/Go-RED/internal/state"
)

const (
	// schemaVersion is the user_version of the file.
	schemaVersion = 2

	// MaxDays is the longest time a point can be kept.
	MaxDays = 366

	fineStep   = int64(10 * time.Second / time.Millisecond)
	coarseStep = int64(5 * time.Minute / time.Millisecond)
	// fineKeep is how long 10 s rows are kept; fineSpan is the longest
	// query they answer.
	fineKeep = 49 * time.Hour
	fineSpan = 48 * time.Hour

	flushEvery = 30 * time.Second
	pruneEvery = time.Hour
	// grace is how long a point may be without a writer before that is a
	// gap: a deploy restarts nodes.
	grace = time.Minute
	// maxChanges caps the changes of one point.
	maxChanges = 100_000
	// maxBacklog caps the rows kept in memory while the file cannot be
	// written.
	maxBacklog = 50_000
)

const schema = `
CREATE TABLE IF NOT EXISTS series (id INTEGER PRIMARY KEY, path TEXT NOT NULL UNIQUE, days INTEGER NOT NULL);
CREATE TABLE IF NOT EXISTS fine (series INTEGER, t INTEGER, min REAL, max REAL, sum REAL, n INTEGER, PRIMARY KEY (series, t)) WITHOUT ROWID;
CREATE TABLE IF NOT EXISTS coarse (series INTEGER, t INTEGER, min REAL, max REAL, sum REAL, n INTEGER, PRIMARY KEY (series, t)) WITHOUT ROWID;
CREATE TABLE IF NOT EXISTS changes (series INTEGER, t INTEGER, v INTEGER, PRIMARY KEY (series, t)) WITHOUT ROWID;
CREATE TABLE IF NOT EXISTS commands (path TEXT NOT NULL, t INTEGER NOT NULL, id INTEGER NOT NULL, user TEXT NOT NULL, value TEXT NOT NULL, status TEXT NOT NULL, UNIQUE (path, t, id));
CREATE TABLE IF NOT EXISTS alive (id INTEGER PRIMARY KEY CHECK (id = 1), t INTEGER NOT NULL);
`

// row is what one bucket of 10 s holds.
type row struct {
	series, t     int64
	min, max, sum float64
	n             int64
}

// change is a new state of a boolean; without a value it is a mark.
type change struct {
	series, t int64
	v         sql.NullBool
}

type batch struct {
	rows     []row
	changes  []change
	commands []Command
}

// Store is the history file.
type Store struct {
	db  *sql.DB
	now func() time.Time

	mu     sync.Mutex
	series map[string]*Series
	// commands are not written yet.
	commands []Command

	// writeMu serializes flushing, pruning and dropping.
	writeMu sync.Mutex
	backlog batch
	failing bool

	stop chan struct{}
	done chan struct{}
}

// Open opens the history of a data directory. A damaged file is moved to the
// quarantine, so the server starts with an empty history.
func Open(data state.DataDir) (*Store, error) {
	file := data.History()
	s, err := open(file, time.Now)
	var serr *sqlite.Error
	damaged := errors.Is(err, errVersion) || errors.As(err, &serr) && (serr.Code()&0xff == sqlite3.SQLITE_NOTADB || serr.Code()&0xff == sqlite3.SQLITE_CORRUPT)
	if damaged {
		to := filepath.Join(data.Quarantine(), "history."+time.Now().UTC().Format("20060102T150405.000")+".db")
		if err := os.MkdirAll(data.Quarantine(), 0o755); err != nil {
			return nil, fmt.Errorf("quarantine: %w", err)
		}
		for _, suffix := range []string{"-wal", "-shm", ""} {
			if err := os.Rename(file+suffix, to+suffix); err != nil && !errors.Is(err, fs.ErrNotExist) {
				return nil, fmt.Errorf("quarantine: %w", err)
			}
		}
		slog.Error("history file cannot be read, moved to quarantine; starting with an empty history", "file", to, "err", err)
		s, err = open(file, time.Now)
	}
	if err != nil {
		return nil, fmt.Errorf("open history: %w", err)
	}
	go s.run()
	return s, nil
}

var errVersion = errors.New("the file has an unknown schema version")

func open(file string, now func() time.Time) (*Store, error) {
	db, err := sql.Open("sqlite", "file:"+(&url.URL{Path: file}).EscapedPath()+"?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_pragma=synchronous(NORMAL)")
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	s := &Store{db: db, now: now, series: map[string]*Series{}, stop: make(chan struct{}), done: make(chan struct{})}
	if err := s.prepare(); err != nil {
		db.Close()
		return nil, err
	}
	return s, nil
}

func (s *Store) prepare() error {
	var version int
	if err := s.db.QueryRow("PRAGMA user_version").Scan(&version); err != nil {
		return err
	}
	if version < 0 || version > schemaVersion {
		return errVersion
	}
	if _, err := s.db.Exec(schema + fmt.Sprintf("PRAGMA user_version = %d;", schemaVersion)); err != nil {
		return err
	}
	// Nobody waits for these reports any more.
	if _, err := s.db.Exec("UPDATE commands SET status = 'unconfirmed' WHERE status = 'pending'"); err != nil {
		return err
	}
	// Nothing is known from the last sign of life until now.
	if _, err := s.db.Exec("INSERT OR IGNORE INTO changes (series, t, v) SELECT series.id, alive.t + 1, NULL FROM series, alive"); err != nil {
		return err
	}
	return s.prune()
}

func (s *Store) run() {
	defer close(s.done)
	flush, prune := time.NewTicker(flushEvery), time.NewTicker(pruneEvery)
	defer flush.Stop()
	defer prune.Stop()
	for {
		select {
		case <-s.stop:
			return
		case <-flush.C:
			s.flush()
		case <-prune.C:
			if err := s.prune(); err != nil {
				slog.Warn("old history could not be removed", "err", err)
			}
		}
	}
}

// Close writes what is left and closes the file. Call it after the flows
// have stopped.
func (s *Store) Close() error {
	close(s.stop)
	<-s.done
	s.mu.Lock()
	for _, x := range s.series {
		x.SetActive(false, nil)
		x.mu.Lock()
		x.end()
		x.mu.Unlock()
	}
	s.mu.Unlock()
	s.flush()
	return s.db.Close()
}

// Track returns the series of a point that is kept for this many days.
func (s *Store) Track(path string, days int) (*Series, error) {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	var id int64
	if err := s.db.QueryRow("INSERT INTO series (path, days) VALUES (?, ?) ON CONFLICT (path) DO UPDATE SET days = excluded.days RETURNING id", path, days).Scan(&id); err != nil {
		return nil, fmt.Errorf("history of %s: %w", path, err)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	x := s.series[path]
	if x == nil {
		x = &Series{id: id, now: s.now}
		s.series[path] = x
	}
	return x, nil
}

// Drop removes the history of a point.
func (s *Store) Drop(path string) error {
	s.flush()
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	s.mu.Lock()
	delete(s.series, path)
	s.mu.Unlock()
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	for _, q := range []string{
		"DELETE FROM fine WHERE series = (SELECT id FROM series WHERE path = ?)",
		"DELETE FROM coarse WHERE series = (SELECT id FROM series WHERE path = ?)",
		"DELETE FROM changes WHERE series = (SELECT id FROM series WHERE path = ?)",
		"DELETE FROM series WHERE path = ?",
		"DELETE FROM commands WHERE path = ?",
	} {
		if _, err := tx.Exec(q, path); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// flush writes what the series collected. What cannot be written is tried
// again with the next batch.
func (s *Store) flush() {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	s.mu.Lock()
	for _, x := range s.series {
		x.take(&s.backlog)
	}
	s.backlog.commands = append(s.backlog.commands, s.commands...)
	s.commands = nil
	s.mu.Unlock()
	if len(s.backlog.rows)+len(s.backlog.changes)+len(s.backlog.commands) == 0 {
		return
	}
	if err := s.write(s.backlog); err != nil {
		if !s.failing {
			slog.Error("history could not be written, trying again", "err", err)
		}
		s.failing = true
		s.backlog.rows = s.backlog.rows[max(0, len(s.backlog.rows)-maxBacklog):]
		s.backlog.changes = s.backlog.changes[max(0, len(s.backlog.changes)-maxBacklog):]
		s.backlog.commands = s.backlog.commands[max(0, len(s.backlog.commands)-maxBacklog):]
		return
	}
	s.failing = false
	s.backlog = batch{}
}

func (s *Store) write(b batch) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	for table, step := range map[string]int64{"fine": fineStep, "coarse": coarseStep} {
		if len(b.rows) == 0 {
			break
		}
		insert, err := tx.Prepare("INSERT INTO " + table + ` (series, t, min, max, sum, n) VALUES (?, ?, ?, ?, ?, ?) ON CONFLICT DO UPDATE SET
			min = min(min, excluded.min), max = max(max, excluded.max), sum = sum + excluded.sum, n = n + excluded.n`)
		if err != nil {
			return err
		}
		defer insert.Close()
		for _, r := range b.rows {
			if _, err := insert.Exec(r.series, r.t-r.t%step, r.min, r.max, r.sum, r.n); err != nil {
				return err
			}
		}
	}
	for _, c := range b.changes {
		if _, err := tx.Exec("INSERT INTO changes (series, t, v) VALUES (?, ?, ?) ON CONFLICT DO UPDATE SET v = excluded.v", c.series, c.t, c.v); err != nil {
			return err
		}
	}
	for _, c := range b.commands {
		if err := c.write(tx); err != nil {
			return err
		}
	}
	if _, err := tx.Exec("INSERT INTO alive (id, t) VALUES (1, ?) ON CONFLICT DO UPDATE SET t = excluded.t", s.now().UnixMilli()); err != nil {
		return err
	}
	return tx.Commit()
}

// prune removes what is older than its point asks for.
func (s *Store) prune() error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	now := s.now()
	if err := s.pruneCommands(now); err != nil {
		return err
	}
	rows, err := s.db.Query("SELECT id, days FROM series")
	if err != nil {
		return err
	}
	days := map[int64]int{}
	for rows.Next() {
		var id int64
		var d int
		if err := rows.Scan(&id, &d); err != nil {
			rows.Close()
			return err
		}
		days[id] = d
	}
	if err := rows.Err(); err != nil {
		return err
	}
	for id, d := range days {
		oldest := now.AddDate(0, 0, -d).UnixMilli()
		if _, err := s.db.Exec("DELETE FROM fine WHERE series = ? AND t < ?", id, max(oldest, now.Add(-fineKeep).UnixMilli())); err != nil {
			return err
		}
		if _, err := s.db.Exec("DELETE FROM coarse WHERE series = ? AND t < ?", id, oldest); err != nil {
			return err
		}
		// The last change before the limit says what was the case then.
		if _, err := s.db.Exec(`DELETE FROM changes WHERE series = ?1 AND t < max(
			ifnull((SELECT max(t) FROM changes WHERE series = ?1 AND t <= ?2), 0),
			ifnull((SELECT t FROM changes WHERE series = ?1 ORDER BY t DESC LIMIT 1 OFFSET ?3), 0))`, id, oldest, maxChanges); err != nil {
			return err
		}
	}
	return nil
}

// Series collects the values of one point. Its methods only touch memory.
type Series struct {
	id  int64
	now func() time.Time

	mu      sync.Mutex
	current row
	rows    []row
	changes []change
	// state is the last recorded boolean.
	state sql.NullBool
	// open says that there are values since the last mark, ended when the
	// last writer went.
	open  bool
	ended time.Time
}

// Add records a value; only numbers and booleans have a history.
func (x *Series) Add(value any, at time.Time) {
	x.mu.Lock()
	defer x.mu.Unlock()
	switch v := value.(type) {
	case float64:
		x.resume(at)
		t := at.UnixMilli()
		t -= t % fineStep
		if x.current.n > 0 && x.current.t != t {
			x.rows = append(x.rows, x.current)
			x.current.n = 0
		}
		if x.current.n == 0 {
			x.current = row{series: x.id, t: t, min: v, max: v}
		}
		x.current.min, x.current.max = min(x.current.min, v), max(x.current.max, v)
		x.current.sum += v
		x.current.n++
	case bool:
		x.resume(at)
		x.addState(v, at)
	}
}

func (x *Series) addState(v bool, at time.Time) {
	if x.state.Valid && x.state.Bool == v {
		return
	}
	x.state = sql.NullBool{Bool: v, Valid: true}
	c := change{series: x.id, t: at.UnixMilli(), v: x.state}
	// At most one change a second, the last one: that is what holds.
	if last := len(x.changes) - 1; last >= 0 && x.changes[last].v.Valid && c.t-x.changes[last].t < 1000 {
		x.changes[last].v = c.v
		return
	}
	x.changes = append(x.changes, c)
}

// SetActive says whether somebody writes the point. value is the one the
// point has, which holds again when a writer comes back.
func (x *Series) SetActive(active bool, value any) {
	x.mu.Lock()
	defer x.mu.Unlock()
	if !active {
		if x.open && x.ended.IsZero() {
			x.ended = x.now()
		}
		return
	}
	now := x.now()
	if !x.ended.IsZero() {
		x.resume(now)
	}
	if v, ok := value.(bool); ok && !x.state.Valid {
		x.open = true
		x.addState(v, now)
	}
}

// resume marks a gap that was long enough.
func (x *Series) resume(at time.Time) {
	if !x.ended.IsZero() && at.Sub(x.ended) > grace {
		x.end()
	}
	x.ended, x.open = time.Time{}, true
}

// end writes the mark that nothing is known from ended on.
func (x *Series) end() {
	if x.ended.IsZero() {
		return
	}
	x.changes = append(x.changes, change{series: x.id, t: x.ended.UnixMilli()})
	x.state, x.ended, x.open = sql.NullBool{}, time.Time{}, false
}

func (x *Series) take(b *batch) {
	x.mu.Lock()
	defer x.mu.Unlock()
	if !x.ended.IsZero() && x.now().Sub(x.ended) > grace {
		x.end()
	}
	b.rows = append(b.rows, x.rows...)
	if x.current.n > 0 {
		b.rows = append(b.rows, x.current)
	}
	b.changes = append(b.changes, x.changes...)
	x.rows, x.changes, x.current.n = nil, nil, 0
}
