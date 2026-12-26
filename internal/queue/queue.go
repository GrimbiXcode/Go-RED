// Package queue keeps the messages of queue nodes in <dataDir>/queues.db, a
// SQLite file, until they are handled.
//
// One goroutine writes for all queues. It puts everything that waits into one
// transaction and one sync of the disk, so a slow disk limits how many
// transactions there are, not how many messages. An entry counts as stored
// when the disk has it: it survives a crash and a power failure. Entries that
// are done are deleted with the next transaction, within removeDelay; after a
// crash the last ones are there once more. So a message is delivered at least
// once.
package queue

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"

	"modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"

	"github.com/GrimbiXcode/Go-RED/internal/registry"
	"github.com/GrimbiXcode/Go-RED/internal/state"
)

const (
	schemaVersion = 1
	schema        = `
CREATE TABLE IF NOT EXISTS queues (id INTEGER PRIMARY KEY, name TEXT NOT NULL UNIQUE, gone INTEGER);
CREATE TABLE IF NOT EXISTS entries (id INTEGER PRIMARY KEY AUTOINCREMENT, queue INTEGER NOT NULL, at INTEGER NOT NULL, attempts INTEGER NOT NULL DEFAULT 0, data BLOB NOT NULL);
CREATE INDEX IF NOT EXISTS entries_queue ON entries (queue, id);
`
	// keepGone is how long the entries of a deleted node stay.
	keepGone   = 7 * 24 * time.Hour
	pruneEvery = time.Hour
	// removeDelay is how long deletions wait for something else to write.
	removeDelay = time.Second
	// maxBatch and maxBatchBytes bound a transaction, maxWaiting what is on
	// its way to the disk.
	maxBatch      = 1000
	maxBatchBytes = 8 << 20
	maxWaiting    = 1000
	// maxPageBytes bounds what Next reads at once, except for one entry.
	maxPageBytes = 4 << 20
)

// ErrClosed is returned when the server stops.
var ErrClosed = errors.New("the queues are closed")

var errVersion = errors.New("the file has an unknown schema version")

// Store holds the queues of all flows. It implements registry.QueueStorage.
type Store struct {
	db  *sql.DB
	now func() time.Time

	ops  chan op
	stop chan struct{}
	done chan struct{}
	once sync.Once
}

type kind int

const (
	opPut kind = iota
	opFailed
	opRemove
	opClear
	// opSync writes nothing; it is told when everything before it is written.
	opSync
)

// op is something to write.
type op struct {
	kind     kind
	queue    int64
	id       int64
	at       time.Time
	attempts int
	data     []byte
	done     func(error)
}

// urgent ops do not wait for removeDelay.
func (o op) urgent() bool { return o.kind != opRemove && o.kind != opFailed }

// Open opens the queues of a data directory. A damaged file is moved to the
// quarantine.
func Open(data state.DataDir) (*Store, error) {
	file := data.Queues()
	s, err := open(file, time.Now)
	var serr *sqlite.Error
	if errors.Is(err, errVersion) || errors.As(err, &serr) && (serr.Code()&0xff == sqlite3.SQLITE_NOTADB || serr.Code()&0xff == sqlite3.SQLITE_CORRUPT) {
		to, qerr := data.QuarantineDatabase(file)
		if qerr != nil {
			return nil, qerr
		}
		slog.Error("queue file cannot be read, moved to quarantine; starting with empty queues", "file", to, "err", err)
		s, err = open(file, time.Now)
	}
	if err != nil {
		return nil, fmt.Errorf("open queues: %w", err)
	}
	return s, nil
}

func open(file string, now func() time.Time) (*Store, error) {
	// Messages can hold anything; SQLite gives its other files the same mode.
	f, err := os.OpenFile(file, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	if err := f.Close(); err != nil {
		return nil, err
	}
	db, err := sql.Open("sqlite", "file:"+(&url.URL{Path: file}).EscapedPath()+
		"?_pragma=busy_timeout(5000)&_pragma=auto_vacuum(INCREMENTAL)&_pragma=journal_mode(WAL)&_pragma=synchronous(FULL)&_txlock=immediate")
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(4)
	s := &Store{db: db, now: now, ops: make(chan op, maxWaiting), stop: make(chan struct{}), done: make(chan struct{})}
	var version int
	err = db.QueryRow("PRAGMA user_version").Scan(&version)
	if err == nil && (version < 0 || version > schemaVersion) {
		err = errVersion
	}
	if err == nil {
		_, err = db.Exec(schema + fmt.Sprintf("PRAGMA user_version = %d;", schemaVersion))
	}
	if err == nil {
		err = s.prune()
	}
	if err != nil {
		db.Close()
		return nil, err
	}
	go s.write()
	return s, nil
}

// Close writes what is on its way and closes the file. Call it after the
// flows have stopped.
func (s *Store) Close() error {
	s.once.Do(func() { close(s.stop) })
	<-s.done
	return s.db.Close()
}

// submit hands o to the writer. ctx only ends the wait for a place: what a
// flow has in hand when it stops is still written.
func (s *Store) submit(ctx context.Context, o op) error {
	select {
	case <-s.stop:
		return ErrClosed
	default:
	}
	select {
	case s.ops <- o:
		return nil
	default:
	}
	select {
	case s.ops <- o:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	case <-s.stop:
		return ErrClosed
	}
}

// sync waits until everything submitted so far is written.
func (s *Store) sync() error {
	got := make(chan error, 1)
	if err := s.submit(context.Background(), op{kind: opSync, done: func(err error) { got <- err }}); err != nil {
		return err
	}
	select {
	case err := <-got:
		return err
	case <-s.done:
		return ErrClosed
	}
}

func (s *Store) write() {
	defer close(s.done)
	prune := time.NewTicker(pruneEvery)
	defer prune.Stop()
	var backlog []op // deletions a failed transaction left
	for {
		batch := backlog
		var wait <-chan time.Time
		if len(batch) > 0 {
			wait = time.After(removeDelay)
		}
		stopped, urgent, size := false, false, 0
	collect:
		for !urgent && !stopped {
			select {
			case o := <-s.ops:
				if len(batch) == 0 {
					wait = time.After(removeDelay)
				}
				batch, urgent, size = append(batch, o), o.urgent(), size+len(o.data)
				if len(batch) >= maxBatch {
					break collect
				}
			case <-wait:
				break collect
			case <-prune.C:
				if err := s.prune(); err != nil {
					slog.Warn("old queues could not be removed", "err", err)
				}
			case <-s.stop:
				stopped = true
			}
		}
	more:
		for len(batch) < maxBatch && size < maxBatchBytes || stopped {
			select {
			case o := <-s.ops:
				batch, size = append(batch, o), size+len(o.data)
			default:
				break more
			}
		}
		backlog = nil
		err := s.commit(batch)
		if err != nil {
			slog.Error("queued messages could not be written", "err", err)
			for _, o := range batch {
				if !o.urgent() {
					backlog = append(backlog, o)
				}
			}
		}
		for _, o := range batch {
			if o.done != nil {
				o.done(err)
			}
		}
		if stopped {
			return
		}
	}
}

func (s *Store) commit(batch []op) error {
	writes := false
	for _, o := range batch {
		writes = writes || o.kind != opSync
	}
	if !writes {
		return nil
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	statements := map[kind]*sql.Stmt{}
	run := func(k kind, query string, args ...any) error {
		stmt := statements[k]
		if stmt == nil {
			var err error
			if stmt, err = tx.Prepare(query); err != nil {
				return err
			}
			statements[k] = stmt
		}
		_, err := stmt.Exec(args...)
		return err
	}
	for _, o := range batch {
		switch o.kind {
		case opPut:
			err = run(o.kind, "INSERT INTO entries (queue, at, data) VALUES (?, ?, ?)", o.queue, o.at.UnixMilli(), o.data)
		case opFailed:
			err = run(o.kind, "UPDATE entries SET attempts = ? WHERE id = ?", o.attempts, o.id)
		case opRemove:
			err = run(o.kind, "DELETE FROM entries WHERE id = ?", o.id)
		case opClear:
			err = run(o.kind, "DELETE FROM entries WHERE queue = ?", o.queue)
		}
		if err != nil {
			return err
		}
	}
	return tx.Commit()
}

// prune removes the entries of nodes that are gone for long, and gives the
// room of deleted entries back to the file system.
func (s *Store) prune() error {
	before := s.now().Add(-keepGone).UnixMilli()
	if _, err := s.db.Exec("DELETE FROM entries WHERE queue IN (SELECT id FROM queues WHERE gone < ?)", before); err != nil {
		return err
	}
	if _, err := s.db.Exec("DELETE FROM queues WHERE gone < ?", before); err != nil {
		return err
	}
	// Each row the statement returns is a page given back.
	rows, err := s.db.Query("PRAGMA incremental_vacuum")
	if err != nil {
		return err
	}
	for rows.Next() {
	}
	return errors.Join(rows.Err(), rows.Close())
}

// OpenQueue implements registry.QueueStorage.
func (s *Store) OpenQueue(name string) (registry.Queue, error) {
	if err := s.sync(); err != nil { // the node's predecessor may have ended just now
		return nil, err
	}
	q := &Queue{store: s}
	if err := s.db.QueryRow("INSERT INTO queues (name) VALUES (?) ON CONFLICT (name) DO UPDATE SET gone = NULL RETURNING id", name).Scan(&q.id); err != nil {
		return nil, fmt.Errorf("open queue: %w", err)
	}
	return q, nil
}

// CleanQueues implements registry.QueueStorage.
func (s *Store) CleanQueues(flowID string, keep func(id string) bool) {
	if err := s.clean(flowID, keep); err != nil && !errors.Is(err, ErrClosed) {
		slog.Error("the queues of deleted nodes could not be given up", "flow", flowID, "err", err)
	}
}

func (s *Store) clean(flowID string, keep func(id string) bool) error {
	if err := s.sync(); err != nil {
		return err
	}
	rows, err := s.db.Query("SELECT id, name, (SELECT count(*) FROM entries WHERE queue = queues.id) FROM queues WHERE gone IS NULL")
	if err != nil {
		return err
	}
	type lost struct {
		id, entries int64
		name        string
	}
	var gone []lost
	for rows.Next() {
		var l lost
		if err := rows.Scan(&l.id, &l.name, &l.entries); err != nil {
			rows.Close()
			return err
		}
		if strings.HasPrefix(l.name, flowID+"/") && !keep(l.name) {
			gone = append(gone, l)
		}
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return err
	}
	for _, l := range gone {
		if l.entries == 0 {
			_, err = s.db.Exec("DELETE FROM queues WHERE id = ?", l.id)
		} else {
			slog.Warn("a queue node with messages was deleted; they are kept in case it comes back", "node", l.name, "messages", l.entries, "for", keepGone)
			_, err = s.db.Exec("UPDATE queues SET gone = ? WHERE id = ?", s.now().UnixMilli(), l.id)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// Queue is the queue of one node. It implements registry.Queue.
type Queue struct {
	store *Store
	id    int64
}

// Put implements registry.Queue.
func (q *Queue) Put(ctx context.Context, data []byte, stored func(error)) error {
	return q.store.submit(ctx, op{kind: opPut, queue: q.id, at: q.store.now(), data: data, done: stored})
}

// Failed implements registry.Queue.
func (q *Queue) Failed(id int64, attempts int) {
	_ = q.store.submit(context.Background(), op{kind: opFailed, id: id, attempts: attempts})
}

// Remove implements registry.Queue.
func (q *Queue) Remove(id int64) {
	_ = q.store.submit(context.Background(), op{kind: opRemove, id: id})
}

// Clear implements registry.Queue.
func (q *Queue) Clear(ctx context.Context, cleared func(error)) error {
	return q.store.submit(ctx, op{kind: opClear, queue: q.id, done: cleared})
}

// Next implements registry.Queue.
func (q *Queue) Next(after int64, n int) ([]registry.QueueEntry, error) {
	return q.read("id > ? ORDER BY id", after, n)
}

// Last implements registry.Queue.
func (q *Queue) Last(before int64, n int) ([]registry.QueueEntry, error) {
	if before <= 0 {
		before = math.MaxInt64
	}
	return q.read("id < ? ORDER BY id DESC", before, n)
}

// Sync implements registry.Queue.
func (q *Queue) Sync() error { return q.store.sync() }

func (q *Queue) read(where string, id int64, n int) ([]registry.QueueEntry, error) {
	rows, err := q.store.db.Query("SELECT id, at, attempts, data FROM entries WHERE queue = ? AND "+where+" LIMIT ?", q.id, id, n)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []registry.QueueEntry
	for size := 0; size < maxPageBytes && rows.Next(); {
		var e registry.QueueEntry
		var at int64
		if err := rows.Scan(&e.ID, &at, &e.Attempts, &e.Data); err != nil {
			return nil, err
		}
		e.At = time.UnixMilli(at)
		out, size = append(out, e), size+len(e.Data)
	}
	return out, rows.Err()
}

// Size implements registry.Queue.
func (q *Queue) Size() (entries int, bytes int64, err error) {
	err = q.store.db.QueryRow("SELECT count(*), coalesce(sum(length(data)), 0) FROM entries WHERE queue = ?", q.id).Scan(&entries, &bytes)
	return entries, bytes, err
}
