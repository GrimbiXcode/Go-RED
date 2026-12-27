// Package deploys keeps what each deploy made run: the flow, the subflows and
// the shared config nodes it uses, who deployed it and when. A flow can go
// back to such a state, and after a restart the server runs the last one
// rather than edits that nobody deployed (engine.DeployLog).
//
// The states are in deploys.db without secrets. The last known secrets of
// their nodes are in the encrypted credential store, so that a node that was
// deleted comes back with its password.
package deploys

import (
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"net/url"
	"os"
	"slices"
	"time"

	"modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"

	"github.com/GrimbiXcode/Go-RED/internal/engine"
	"github.com/GrimbiXcode/Go-RED/internal/state"
)

const (
	schemaVersion = 1
	// Keep is how many states of a flow are kept.
	Keep = 50
	// maxState bounds what is unpacked into memory.
	maxState = 256 << 20
)

const schema = `
CREATE TABLE IF NOT EXISTS deploys (
	id INTEGER PRIMARY KEY AUTOINCREMENT, flow TEXT NOT NULL, t INTEGER NOT NULL,
	user TEXT NOT NULL, kind TEXT NOT NULL, source INTEGER NOT NULL,
	version INTEGER NOT NULL, hash TEXT NOT NULL, secrets TEXT NOT NULL, state BLOB NOT NULL);
CREATE INDEX IF NOT EXISTS deploys_flow ON deploys (flow, id);
CREATE TABLE IF NOT EXISTS running (flow TEXT PRIMARY KEY, deploy INTEGER NOT NULL, t INTEGER NOT NULL);
`

// ErrNotFound means that there is no such state (any more).
var ErrNotFound = errors.New("this deploy is not kept (any more)")

var errVersion = errors.New("the file has an unknown schema version")

// Options say where secrets go.
type Options struct {
	Credentials  *state.CredentialStore
	SecretFields state.SecretFields
	// Learn is as in state.CredentialFlowStore.
	Learn func(nodeType string, properties ...string)
}

// Store is the file with the states. It implements engine.DeployLog.
type Store struct {
	db   *sql.DB
	opts Options
}

var _ engine.DeployLog = (*Store)(nil)

// Open opens the states of a data directory. A damaged file is moved to the
// quarantine; then there is nothing to go back to until the next deploys.
func Open(data state.DataDir, opts Options) (*Store, error) {
	file := data.Deploys()
	s, err := open(file, opts)
	var serr *sqlite.Error
	if errors.Is(err, errVersion) || errors.As(err, &serr) && (serr.Code()&0xff == sqlite3.SQLITE_NOTADB || serr.Code()&0xff == sqlite3.SQLITE_CORRUPT) {
		to, qerr := data.QuarantineDatabase(file)
		if qerr != nil {
			return nil, qerr
		}
		slog.Error("the deployed states cannot be read, moved to quarantine; starting anew", "file", to, "err", err)
		s, err = open(file, opts)
	}
	if err != nil {
		return nil, fmt.Errorf("open deployed states: %w", err)
	}
	return s, nil
}

func open(file string, opts Options) (*Store, error) {
	// SQLite gives its other files the same mode.
	f, err := os.OpenFile(file, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	if err := f.Close(); err != nil {
		return nil, err
	}
	db, err := sql.Open("sqlite", "file:"+(&url.URL{Path: file}).EscapedPath()+
		"?_txlock=immediate&_pragma=busy_timeout(5000)&_pragma=auto_vacuum(INCREMENTAL)&_pragma=journal_mode(WAL)&_pragma=synchronous(FULL)")
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(4)
	var version int
	err = db.QueryRow("PRAGMA user_version").Scan(&version)
	if err == nil && (version < 0 || version > schemaVersion) {
		err = errVersion
	}
	if err == nil {
		_, err = db.Exec(schema + fmt.Sprintf("PRAGMA user_version = %d;", schemaVersion))
	}
	if err != nil {
		db.Close()
		return nil, err
	}
	return &Store{db: db, opts: opts}, nil
}

// Close closes the file.
func (s *Store) Close() error { return s.db.Close() }

// Save implements engine.DeployLog.
func (s *Store) Save(entry engine.DeployEntry, st engine.DeployState) error {
	_, err := s.Keep(entry, st)
	return err
}

// Keep is Save that returns the ID of the entry with this state, which can be
// an older one.
func (s *Store) Keep(entry engine.DeployEntry, st engine.DeployState) (id int64, err error) {
	content, secrets, err := state.EncodeDeploy(st, s.opts.SecretFields)
	if err != nil {
		return 0, err
	}
	names, err := json.Marshal(secrets.Names())
	if err != nil {
		return 0, err
	}
	// A secret that came or went makes another state, another value does not.
	sum := sha256.New()
	sum.Write(content)
	sum.Write(names)
	hash := hex.EncodeToString(sum.Sum(nil))

	tx, err := s.db.Begin()
	if err != nil {
		return 0, err
	}
	defer tx.Rollback() //nolint:errcheck // after Commit it does nothing

	// The same content again is the same state: a restart of every node must
	// not push out what one may want to go back to.
	draft := entry.Kind == engine.KindDraft
	if draft {
		err = tx.QueryRow("SELECT id FROM deploys WHERE flow = ? AND hash = ? LIMIT 1", entry.FlowID, hash).Scan(&id)
	} else {
		var last string
		err = tx.QueryRow("SELECT id, hash FROM deploys WHERE flow = ? AND kind != ? ORDER BY id DESC LIMIT 1", entry.FlowID, string(engine.KindDraft)).Scan(&id, &last)
		if err == nil && last != hash {
			id = 0
		}
	}
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return 0, err
	}
	if draft && id != 0 {
		return id, nil
	}
	if id == 0 {
		var packed []byte
		if packed, err = pack(content); err != nil {
			return 0, err
		}
		var res sql.Result
		res, err = tx.Exec("INSERT INTO deploys (flow, t, user, kind, source, version, hash, secrets, state) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)",
			entry.FlowID, entry.At.UnixNano(), entry.By, string(entry.Kind), entry.From, state.CurrentSchemaVersion(), hash, string(names), packed)
		if err == nil {
			id, err = res.LastInsertId()
		}
	}
	if err != nil {
		return 0, err
	}
	if !draft {
		if _, err = tx.Exec("INSERT INTO running (flow, deploy, t) VALUES (?, ?, ?) ON CONFLICT (flow) DO UPDATE SET deploy = excluded.deploy, t = excluded.t",
			entry.FlowID, id, entry.At.UnixNano()); err != nil {
			return 0, err
		}
	}
	if _, err = tx.Exec(`DELETE FROM deploys WHERE flow = ?1 AND id NOT IN (SELECT id FROM deploys WHERE flow = ?1 ORDER BY id DESC LIMIT ?2)
		AND id NOT IN (SELECT deploy FROM running WHERE flow = ?1)`, entry.FlowID, Keep); err != nil {
		return 0, err
	}
	if err = s.saveSecrets(tx, entry.FlowID, secrets, draft); err != nil {
		return 0, err
	}
	return id, tx.Commit()
}

// saveSecrets adds the secrets of a new state to those known and drops those
// that no kept state has.
func (s *Store) saveSecrets(tx *sql.Tx, flowID string, secrets state.DeploySecrets, draft bool) error {
	rows, err := tx.Query("SELECT secrets FROM deploys WHERE flow = ?", flowID)
	if err != nil {
		return err
	}
	defer rows.Close()
	needed := map[string]map[string]bool{}
	for rows.Next() {
		var text string
		if err := rows.Scan(&text); err != nil {
			return err
		}
		var names state.SecretNames
		if err := json.Unmarshal([]byte(text), &names); err != nil {
			return err
		}
		for key, fields := range names {
			if needed[key] == nil {
				needed[key] = map[string]bool{}
			}
			for _, field := range fields {
				needed[key][field] = true
			}
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	names := state.SecretNames{}
	for key, fields := range needed {
		names[key] = slices.Sorted(maps.Keys(fields))
	}
	older, newer := s.opts.Credentials.DeployedSecrets(flowID), secrets
	if draft { // what never ran must not replace what runs
		older, newer = newer, older
	}
	known := state.DeploySecrets{}
	known.Add(older)
	known.Add(newer)
	return s.opts.Credentials.SetDeployedSecrets(flowID, known.Only(names))
}

// Running implements engine.DeployLog.
func (s *Store) Running(flowID string) (*engine.DeployState, time.Time, error) {
	var id, at int64
	err := s.db.QueryRow("SELECT deploy, t FROM running WHERE flow = ?", flowID).Scan(&id, &at)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, time.Time{}, nil
	}
	if err != nil {
		return nil, time.Time{}, err
	}
	_, st, err := s.Get(flowID, id)
	if err != nil {
		return nil, time.Time{}, err
	}
	return st, time.Unix(0, at).UTC(), nil
}

// Forget implements engine.DeployLog.
func (s *Store) Forget(flowID string) error {
	_, err := s.db.Exec("DELETE FROM running WHERE flow = ?", flowID)
	return err
}

// Delete implements engine.DeployLog.
func (s *Store) Delete(flowID string) error {
	_, err := s.db.Exec("DELETE FROM running WHERE flow = ?1; DELETE FROM deploys WHERE flow = ?1; PRAGMA incremental_vacuum;", flowID)
	return errors.Join(err, s.opts.Credentials.SetDeployedSecrets(flowID, nil))
}

// List returns the kept states of a flow, newest first, and which one it ran
// with last (0 if that is not known).
func (s *Store) List(flowID string) (entries []engine.DeployEntry, running int64, err error) {
	rows, err := s.db.Query("SELECT id, t, user, kind, source FROM deploys WHERE flow = ? ORDER BY id DESC", flowID)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	for rows.Next() {
		e := engine.DeployEntry{FlowID: flowID}
		var at int64
		if err := rows.Scan(&e.ID, &at, &e.By, &e.Kind, &e.From); err != nil {
			return nil, 0, err
		}
		e.At = time.Unix(0, at).UTC()
		entries = append(entries, e)
	}
	if err := rows.Err(); err != nil {
		return nil, 0, err
	}
	err = s.db.QueryRow("SELECT deploy FROM running WHERE flow = ?", flowID).Scan(&running)
	if errors.Is(err, sql.ErrNoRows) {
		err = nil
	}
	return entries, running, err
}

// Get returns a state of a flow with the secrets that are known.
func (s *Store) Get(flowID string, id int64) (engine.DeployEntry, *engine.DeployState, error) {
	e := engine.DeployEntry{ID: id, FlowID: flowID}
	var at int64
	var version int
	var packed []byte
	var fields string
	err := s.db.QueryRow("SELECT t, user, kind, source, version, secrets, state FROM deploys WHERE flow = ? AND id = ?", flowID, id).
		Scan(&at, &e.By, &e.Kind, &e.From, &version, &fields, &packed)
	if errors.Is(err, sql.ErrNoRows) {
		return e, nil, ErrNotFound
	}
	if err != nil {
		return e, nil, err
	}
	e.At = time.Unix(0, at).UTC()
	content, err := unpack(packed)
	if err != nil {
		return e, nil, err
	}
	st, err := state.DecodeDeploy(content, version)
	if err != nil {
		return e, nil, err
	}
	var names state.SecretNames
	if err := json.Unmarshal([]byte(fields), &names); err != nil {
		return e, nil, err
	}
	s.opts.Credentials.DeployedSecrets(flowID).Only(names).Fill(st, s.opts.Learn)
	return e, &st, nil
}

func pack(data []byte) ([]byte, error) {
	var buf bytes.Buffer
	w := gzip.NewWriter(&buf)
	if _, err := w.Write(data); err != nil {
		return nil, err
	}
	err := w.Close()
	return buf.Bytes(), err
}

func unpack(data []byte) ([]byte, error) {
	r, err := gzip.NewReader(bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	out, err := io.ReadAll(io.LimitReader(r, maxState+1))
	if err == nil && len(out) > maxState {
		err = errors.New("the state is too large")
	}
	return out, err
}
