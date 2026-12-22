package state

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/GrimbiXcode/Go-RED/internal/engine"
)

// docStore keeps one JSON document per ID in a directory, with the
// guarantees every store of this package gives: atomic writes, rotating
// backups of the version a save replaces, a quarantine for files that do
// not parse, and schema migrations on load (migrate.go). FlowStore and
// SubflowStore are thin wrappers that fix T and the directories.
type docStore[T any] struct {
	// kind names the documents in errors and logs ("flow", "subflow").
	kind string
	// live, backups and quarantine are the directories of the current
	// files, of earlier versions and of files that did not parse.
	live, backups, quarantineDir string
	// notFound is the error a missing document is reported with.
	notFound error

	// wrap returns what is marshalled for doc: the document plus the
	// top-level schemaVersion key.
	wrap func(version int, doc *T) any
	// id reads a document's ID; fill sets a missing ID and nil maps after
	// decoding.
	id   func(*T) string
	fill func(doc *T, id string)

	opts Options
	// now supplies the timestamps in backup and quarantine file names; tests
	// inject a clock here instead of sleeping.
	now func() time.Time
	mu  sync.RWMutex
}

// path returns the file for id, refusing any ID that could escape the
// directory (see engine.ValidateFlowID).
func (s *docStore[T]) path(id string) (string, error) {
	if err := engine.ValidateFlowID(id); err != nil {
		return "", err
	}
	return filepath.Join(s.live, id+".json"), nil
}

// backupsDir is where save keeps earlier versions.
func (s *docStore[T]) backupsDir() string { return s.backups }

// save writes doc atomically. When the document already has a file, its
// current content is first copied to the backups directory, rate-limited
// and pruned as Options describes. A failed backup is logged and does not
// stop the save: losing a safety copy is better than losing the edit.
func (s *docStore[T]) save(doc *T) error { return s.write(doc, true) }

// write is save with the backup optional: rewriting a file only to take
// secrets out of it must not copy the secrets into a backup.
func (s *docStore[T]) write(doc *T, backup bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	id := s.id(doc)
	path, err := s.path(id)
	if err != nil {
		return err
	}
	data, err := json.MarshalIndent(s.wrap(currentSchemaVersion, doc), "", "  ")
	if err != nil {
		return fmt.Errorf("failed to marshal %s: %w", s.kind, err)
	}
	if backup {
		if err := s.backupLocked(id, path); err != nil {
			slog.Error(s.kind+" backup failed, saving anyway", "id", id, "file", path, "err", err)
		}
	}
	return WriteFileAtomic(path, data, 0o644)
}

// load reads one document. A missing file yields notFound, an unparseable
// one ErrCorruptFlowFile (the file stays where it is) and one from a newer
// Go-RED ErrSchemaVersionTooNew. Older schema versions are migrated in
// memory; the file is rewritten on the next save.
func (s *docStore[T]) load(id string) (*T, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.loadLocked(id)
}

func (s *docStore[T]) loadLocked(id string) (*T, error) {
	path, err := s.path(id)
	if err != nil {
		return nil, err
	}
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, fmt.Errorf("%w: %s", s.notFound, id)
		}
		return nil, fmt.Errorf("failed to read %s file: %w", s.kind, err)
	}
	return s.decode(data, id)
}

// decode turns the bytes of a file into a document: it decodes the raw
// JSON object, runs the schema migrations it needs, and only then decodes
// into T.
func (s *docStore[T]) decode(data []byte, id string) (*T, error) {
	raw, err := decodeRawObject(data)
	if err != nil {
		return nil, err
	}
	if _, err := migrate(raw); err != nil {
		return nil, err
	}
	migrated, err := json.Marshal(raw)
	if err != nil {
		return nil, fmt.Errorf("failed to re-encode migrated %s: %w", s.kind, err)
	}
	var doc T
	if err := json.Unmarshal(migrated, &doc); err != nil {
		return nil, fmt.Errorf("failed to unmarshal %s: %w", s.kind, err)
	}
	s.fill(&doc, id)
	return &doc, nil
}

// decodeRawObject decodes data as a JSON object, keeping numbers as
// json.Number so a later re-encode reproduces them exactly. Anything that is
// not a JSON object is reported as ErrCorruptFlowFile.
func decodeRawObject(data []byte) (map[string]any, error) {
	if !json.Valid(data) {
		return nil, fmt.Errorf("%w: invalid JSON", ErrCorruptFlowFile)
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()
	var raw map[string]any
	if err := decoder.Decode(&raw); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrCorruptFlowFile, err)
	}
	if raw == nil {
		return nil, fmt.Errorf("%w: JSON null is not an object", ErrCorruptFlowFile)
	}
	return raw, nil
}

// loadAll reads every *.json file in the directory. One bad file never
// takes the others down with it: a file that is not a JSON object is moved
// to the quarantine directory and logged; a file written by a newer schema
// version is logged and left in place; anything else that fails to load is
// logged and skipped. A missing directory holds no documents.
func (s *docStore[T]) loadAll() ([]*T, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	entries, err := os.ReadDir(s.live)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, fmt.Errorf("failed to read %s directory: %w", s.kind, err)
	}

	var docs []*T
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || filepath.Ext(name) != ".json" || strings.HasPrefix(name, ".") {
			continue
		}
		id := strings.TrimSuffix(name, ".json")
		path := filepath.Join(s.live, name)
		doc, err := s.loadLocked(id)
		switch {
		case err == nil:
			docs = append(docs, doc)
		case errors.Is(err, ErrCorruptFlowFile):
			quarantined, moveErr := s.quarantine(id, path)
			if moveErr != nil {
				slog.Error("corrupt "+s.kind+" file could not be quarantined", "file", path, "err", err, "quarantineErr", moveErr)
				continue
			}
			slog.Error("corrupt "+s.kind+" file moved to quarantine", "file", path, "quarantined", quarantined, "err", err)
		case errors.Is(err, ErrSchemaVersionTooNew):
			slog.Error("skipping "+s.kind+" file with unsupported schema version", "file", path, "err", err)
		default:
			slog.Warn("skipping unreadable "+s.kind+" file", "file", path, "err", err)
		}
	}
	return docs, nil
}

// quarantine moves the file at path to the quarantine directory as
// <id>.<UTC stamp>.json and returns that path.
func (s *docStore[T]) quarantine(id, path string) (string, error) {
	if err := os.MkdirAll(s.quarantineDir, 0o755); err != nil {
		return "", fmt.Errorf("failed to create quarantine directory: %w", err)
	}
	target := filepath.Join(s.quarantineDir, id+"."+s.now().UTC().Format(fileTimeLayout)+".json")
	if err := os.Rename(path, target); err != nil {
		return "", fmt.Errorf("failed to move %s file to quarantine: %w", s.kind, err)
	}
	return target, nil
}

// remove deletes a document's file. A missing file yields notFound.
// Backups are kept, so a deletion can still be undone by hand.
func (s *docStore[T]) remove(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	path, err := s.path(id)
	if err != nil {
		return err
	}
	if err := os.Remove(path); err != nil {
		if os.IsNotExist(err) {
			return fmt.Errorf("%w: %s", s.notFound, id)
		}
		return fmt.Errorf("failed to delete %s file: %w", s.kind, err)
	}
	return nil
}

// backupList returns the paths of id's backup files, oldest first.
func (s *docStore[T]) backupList(id string) ([]string, error) {
	if err := engine.ValidateFlowID(id); err != nil {
		return nil, err
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.listBackupsLocked(id)
}

// listBackupsLocked lists id's backups sorted oldest first. The stamps are
// fixed width, so sorting by name is sorting by time. A missing backups
// directory yields an empty list.
func (s *docStore[T]) listBackupsLocked(id string) ([]string, error) {
	entries, err := os.ReadDir(s.backups)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, fmt.Errorf("failed to read backups directory: %w", err)
	}
	var paths []string
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		if _, ok := parseBackupName(entry.Name(), id); !ok {
			continue
		}
		paths = append(paths, filepath.Join(s.backups, entry.Name()))
	}
	sort.Strings(paths)
	return paths, nil
}

// backupLocked copies the file at path (the version about to be
// overwritten) to the backups directory, unless there is nothing to back up
// yet, backups are disabled, or the newest backup is younger than
// Options.BackupMinInterval. Afterwards it prunes the oldest backups so at
// most Options.BackupKeep remain. The caller holds the write lock.
func (s *docStore[T]) backupLocked(id, path string) error {
	if s.opts.BackupKeep <= 0 {
		return nil
	}
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil // first save: nothing to preserve
		}
		return fmt.Errorf("failed to read %s file for backup: %w", s.kind, err)
	}

	existing, err := s.listBackupsLocked(id)
	if err != nil {
		return err
	}
	// Compare at the resolution of the file name, so two saves within the
	// same second can never produce the same name.
	stamp := s.now().UTC().Truncate(time.Second)
	if len(existing) > 0 {
		newest, _ := parseBackupName(filepath.Base(existing[len(existing)-1]), id)
		if stamp.Sub(newest) <= s.opts.BackupMinInterval {
			return nil
		}
	}

	if err := os.MkdirAll(s.backups, 0o755); err != nil {
		return fmt.Errorf("failed to create backups directory: %w", err)
	}
	target := filepath.Join(s.backups, backupName(id, stamp))
	if err := WriteFileAtomic(target, data, 0o644); err != nil {
		return fmt.Errorf("failed to write backup: %w", err)
	}

	backups, err := s.listBackupsLocked(id)
	if err != nil {
		return err
	}
	for len(backups) > s.opts.BackupKeep {
		oldest := backups[0]
		backups = backups[1:]
		if err := os.Remove(oldest); err != nil && !os.IsNotExist(err) {
			slog.Warn("failed to prune old "+s.kind+" backup", "id", id, "file", oldest, "err", err)
		}
	}
	return nil
}

// backupName builds <id>.<UTC stamp>.json.
func backupName(id string, at time.Time) string {
	return id + "." + at.UTC().Format(fileTimeLayout) + ".json"
}

// parseBackupName extracts the timestamp from a backup file name of id.
// IDs never contain a dot (engine.ValidateFlowID), so "<id>." is an
// unambiguous prefix and "a" does not claim the backups of "a-2".
func parseBackupName(name, id string) (time.Time, bool) {
	prefix := id + "."
	if !strings.HasPrefix(name, prefix) || !strings.HasSuffix(name, ".json") {
		return time.Time{}, false
	}
	stamp := strings.TrimSuffix(strings.TrimPrefix(name, prefix), ".json")
	at, err := time.Parse(fileTimeLayout, stamp)
	if err != nil {
		return time.Time{}, false
	}
	return at, true
}
