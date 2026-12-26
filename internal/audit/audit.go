// Package audit keeps a log of what people did with the server: who changed,
// deployed, operated or sent what, and when. Entries are only ever added.
// Nothing here changes one or removes a single one; they end when they are
// older than the server keeps them.
//
// The file is not protected against somebody who can write to the data
// directory. Whoever needs that sends the entries to another computer
// (Options.Echo writes them to the server's log).
package audit

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"

	"modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"

	"github.com/GrimbiXcode/Go-RED/internal/state"
)

const (
	schemaVersion = 1
	pruneEvery    = time.Hour
	// maxDetails caps the details of an entry.
	maxDetails = 16 << 10
	// MaxPage is the most entries that List returns.
	MaxPage = 500
)

const schema = `
CREATE TABLE IF NOT EXISTS entries (
	id INTEGER PRIMARY KEY AUTOINCREMENT, t INTEGER NOT NULL,
	user TEXT NOT NULL, via TEXT NOT NULL, address TEXT NOT NULL,
	action TEXT NOT NULL, target TEXT NOT NULL, name TEXT NOT NULL,
	result TEXT NOT NULL, details TEXT NOT NULL);
CREATE INDEX IF NOT EXISTS entries_t ON entries (t);
CREATE INDEX IF NOT EXISTS entries_target ON entries (target, id);
`

// Via is how somebody proved who they are.
type Via string

const (
	ViaLogin     Via = "login"     // a user
	ViaDevice    Via = "device"    // a paired device; User is its name
	ViaToken     Via = "token"     // the server's own token
	ViaAnonymous Via = "anonymous" // allowed without a login
	ViaOpen      Via = "open"      // the server asks nobody for a login
	ViaServer    Via = "server"    // the server itself, or its command line
)

// Result is what became of an action.
type Result string

const (
	OK     Result = "ok"
	Failed Result = "failed"
	Denied Result = "denied"
)

// Entry is one thing that somebody did.
type Entry struct {
	ID int64
	At time.Time
	// User is empty if nobody had to say who they are.
	User    string
	Via     Via
	Address string
	// Action is what was done, as "<kind>.<verb>", e.g. "flow.deploy".
	Action string
	// Target is the ID of what it was done to, Name how it was called then.
	Target, Name string
	Result       Result
	// Details depend on the action. They never hold secrets.
	Details map[string]any
}

// Options say how the log is kept.
type Options struct {
	// Days is how long entries are kept; 0 keeps them for good.
	Days int
	// Echo writes every entry to the server's log too.
	Echo bool
}

// Log is the file with the entries. A nil Log takes entries and forgets
// them.
type Log struct {
	db   *sql.DB
	opts Options
	now  func() time.Time

	stop chan struct{}
	done chan struct{}
	once sync.Once
}

var errVersion = errors.New("the file has an unknown schema version")

// Open opens the log of a data directory. A damaged file is moved to the
// quarantine, and the new log says so.
func Open(data state.DataDir, opts Options) (*Log, error) {
	file := data.Audit()
	l, err := open(file, opts, time.Now)
	var serr *sqlite.Error
	if errors.Is(err, errVersion) || errors.As(err, &serr) && (serr.Code()&0xff == sqlite3.SQLITE_NOTADB || serr.Code()&0xff == sqlite3.SQLITE_CORRUPT) {
		to, qerr := data.QuarantineDatabase(file)
		if qerr != nil {
			return nil, qerr
		}
		slog.Error("audit log cannot be read, moved to quarantine; starting a new one", "file", to, "err", err)
		if l, err = open(file, opts, time.Now); err == nil {
			l.Add(Entry{Via: ViaServer, Action: "audit.restart", Result: OK, Details: map[string]any{"error": "the log before could not be read"}})
		}
	}
	if err != nil {
		return nil, fmt.Errorf("open audit log: %w", err)
	}
	go l.run()
	return l, nil
}

func open(file string, opts Options, now func() time.Time) (*Log, error) {
	// SQLite gives its other files the same mode.
	f, err := os.OpenFile(file, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	if err := f.Close(); err != nil {
		return nil, err
	}
	db, err := sql.Open("sqlite", "file:"+(&url.URL{Path: file}).EscapedPath()+
		"?_pragma=busy_timeout(5000)&_pragma=auto_vacuum(INCREMENTAL)&_pragma=journal_mode(WAL)&_pragma=synchronous(FULL)")
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(4)
	l := &Log{db: db, opts: opts, now: now, stop: make(chan struct{}), done: make(chan struct{})}
	var version int
	err = db.QueryRow("PRAGMA user_version").Scan(&version)
	if err == nil && (version < 0 || version > schemaVersion) {
		err = errVersion
	}
	if err == nil {
		_, err = db.Exec(schema + fmt.Sprintf("PRAGMA user_version = %d;", schemaVersion))
	}
	if err == nil {
		err = l.prune()
	}
	if err != nil {
		db.Close()
		return nil, err
	}
	return l, nil
}

func (l *Log) run() {
	defer close(l.done)
	tick := time.NewTicker(pruneEvery)
	defer tick.Stop()
	for {
		select {
		case <-l.stop:
			return
		case <-tick.C:
			if err := l.prune(); err != nil {
				slog.Warn("old audit entries could not be removed", "err", err)
			}
		}
	}
}

func (l *Log) prune() error {
	if l.opts.Days <= 0 {
		return nil
	}
	if _, err := l.db.Exec("DELETE FROM entries WHERE t < ?", l.now().AddDate(0, 0, -l.opts.Days).UnixMilli()); err != nil {
		return err
	}
	_, err := l.db.Exec("PRAGMA incremental_vacuum")
	return err
}

// Close closes the file.
func (l *Log) Close() error {
	if l == nil {
		return nil
	}
	var err error
	l.once.Do(func() {
		close(l.stop)
		<-l.done
		err = l.db.Close()
	})
	return err
}

// Add writes an entry, at the current time unless it has one, and returns
// when it is on disk. If that fails, the entry goes to the server's log.
func (l *Log) Add(e Entry) {
	if l == nil {
		return
	}
	if e.At.IsZero() {
		e.At = l.now()
	}
	details, err := encodeDetails(e.Details)
	if err == nil {
		_, err = l.db.Exec("INSERT INTO entries (t, user, via, address, action, target, name, result, details) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)",
			e.At.UnixMilli(), e.User, string(e.Via), e.Address, e.Action, e.Target, e.Name, string(e.Result), details)
	}
	if err != nil {
		slog.Error("audit entry could not be stored", append(e.attrs(details), "err", err)...)
	} else if l.opts.Echo {
		slog.Info("audit", e.attrs(details)...)
	}
}

func encodeDetails(details map[string]any) (string, error) {
	if len(details) == 0 {
		return "", nil
	}
	data, err := json.Marshal(details)
	if err != nil {
		return "", err
	}
	if len(data) > maxDetails {
		return `{"tooLong":true}`, nil
	}
	return string(data), nil
}

func (e Entry) attrs(details string) []any {
	return []any{"action", e.Action, "result", string(e.Result), "user", e.User, "via", string(e.Via), "address", e.Address, "target", e.Target, "name", e.Name, "details", details}
}

// Filter chooses entries; what is empty does not count.
type Filter struct {
	User string
	// Kind is the part of the action before the dot.
	Kind   string
	Target string
	Result Result
	From   time.Time
	To     time.Time
	// Before is the ID of the oldest entry that is known already.
	Before int64
}

func (f Filter) where() (string, []any) {
	var parts []string
	var args []any
	add := func(sql string, arg any) {
		parts = append(parts, sql)
		args = append(args, arg)
	}
	if f.User != "" {
		add("user = ?", f.User)
	}
	if f.Kind != "" {
		add("substr(action, 1, instr(action, '.') - 1) = ?", f.Kind)
	}
	if f.Target != "" {
		add("target = ?", f.Target)
	}
	if f.Result != "" {
		add("result = ?", string(f.Result))
	}
	if !f.From.IsZero() {
		add("t >= ?", f.From.UnixMilli())
	}
	if !f.To.IsZero() {
		add("t < ?", f.To.UnixMilli())
	}
	if f.Before > 0 {
		add("id < ?", f.Before)
	}
	if len(parts) == 0 {
		return "", nil
	}
	return " WHERE " + strings.Join(parts, " AND "), args
}

// List returns the newest entries first, at most limit.
func (l *Log) List(ctx context.Context, f Filter, limit int) ([]Entry, error) {
	out := []Entry{}
	err := l.each(ctx, f, " ORDER BY id DESC", min(max(limit, 1), MaxPage), func(e Entry) error {
		out = append(out, e)
		return nil
	})
	return out, err
}

// Each calls yield with every entry, the oldest first.
func (l *Log) Each(ctx context.Context, f Filter, yield func(Entry) error) error {
	return l.each(ctx, f, " ORDER BY id", -1, yield)
}

func (l *Log) each(ctx context.Context, f Filter, order string, limit int, yield func(Entry) error) error {
	if l == nil {
		return nil
	}
	where, args := f.where()
	rows, err := l.db.QueryContext(ctx, "SELECT id, t, user, via, address, action, target, name, result, details FROM entries"+where+order+" LIMIT ?", append(args, limit)...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var e Entry
		var t int64
		var via, result, details string
		if err := rows.Scan(&e.ID, &t, &e.User, &via, &e.Address, &e.Action, &e.Target, &e.Name, &result, &details); err != nil {
			return err
		}
		e.At, e.Via, e.Result = time.UnixMilli(t).UTC(), Via(via), Result(result)
		if details != "" {
			if err := json.Unmarshal([]byte(details), &e.Details); err != nil {
				return fmt.Errorf("audit entry %d: %w", e.ID, err)
			}
		}
		if err := yield(e); err != nil {
			return err
		}
	}
	return rows.Err()
}

// Users returns everybody who is in the log.
func (l *Log) Users(ctx context.Context) ([]string, error) {
	out := []string{}
	if l == nil {
		return out, nil
	}
	rows, err := l.db.QueryContext(ctx, "SELECT DISTINCT user FROM entries WHERE user <> '' ORDER BY user LIMIT 1000")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var u string
		if err := rows.Scan(&u); err != nil {
			return nil, err
		}
		out = append(out, u)
	}
	return out, rows.Err()
}
