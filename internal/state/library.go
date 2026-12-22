package state

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

// Library keeps reusable pieces outside of flows, Node-RED's library:
// parts of flows, function code and templates. An entry is a file
// library/<kind>/<path>.json; its content is up to the caller.
type Library struct {
	base string
	mu   sync.RWMutex
}

// LibraryKinds are the libraries there are.
var LibraryKinds = []string{"flows", "functions", "templates"}

// Library errors.
var (
	ErrLibraryKind     = errors.New("unknown library")
	ErrLibraryPath     = errors.New("invalid library path: use letters, digits, spaces and . _ - ( ), and / for folders")
	ErrLibraryNotFound = errors.New("library entry not found")
)

const (
	libraryMaxDepth   = 6
	libraryMaxSegment = 80
)

// librarySegment is one part of a path: it starts with a letter or digit,
// so it can be neither "..", nor hidden, and holds nothing that is special
// in a file name on any system.
var librarySegment = regexp.MustCompile(`^[\p{L}\p{N}][\p{L}\p{M}\p{N} ._()-]*$`)

// windowsDevice matches names Windows reserves, whatever their extension.
var windowsDevice = regexp.MustCompile(`(?i)^(con|prn|aux|nul|com[0-9]|lpt[0-9])(\.|$)`)

// LibraryEntry names an entry and when it was saved.
type LibraryEntry struct {
	Path      string
	UpdatedAt time.Time
}

// NewLibrary opens the library of a data directory; directories are
// created when something is saved.
func NewLibrary(data DataDir) *Library { return &Library{base: data.Library()} }

func (l *Library) kindDir(kind string) (string, error) {
	if !slices.Contains(LibraryKinds, kind) {
		return "", ErrLibraryKind
	}
	return filepath.Join(l.base, kind), nil
}

func (l *Library) file(kind, path string) (string, error) {
	dir, err := l.kindDir(kind)
	if err != nil {
		return "", err
	}
	parts := strings.Split(path, "/")
	if len(parts) > libraryMaxDepth {
		return "", ErrLibraryPath
	}
	for _, p := range parts {
		if utf8.RuneCountInString(p) > libraryMaxSegment || !librarySegment.MatchString(p) || windowsDevice.MatchString(p) ||
			strings.HasSuffix(p, " ") || strings.HasSuffix(p, ".") || strings.HasSuffix(strings.ToLower(p), ".json") {
			return "", ErrLibraryPath
		}
	}
	return filepath.Join(dir, filepath.Join(parts...)+".json"), nil
}

// List returns the entries of a kind, sorted by path.
func (l *Library) List(kind string) ([]LibraryEntry, error) {
	dir, err := l.kindDir(kind)
	if err != nil {
		return nil, err
	}
	l.mu.RLock()
	defer l.mu.RUnlock()
	entries := []LibraryEntry{}
	err = filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				return nil
			}
			return err
		}
		if !d.Type().IsRegular() || strings.HasPrefix(d.Name(), ".") || filepath.Ext(path) != ".json" {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return nil
		}
		rel, err := filepath.Rel(dir, path)
		if err != nil {
			return err
		}
		name := strings.TrimSuffix(filepath.ToSlash(rel), ".json")
		if _, err := l.file(kind, name); err != nil {
			return nil // not a name the library could open
		}
		entries = append(entries, LibraryEntry{Path: name, UpdatedAt: info.ModTime().UTC()})
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("list library: %w", err)
	}
	slices.SortFunc(entries, func(a, b LibraryEntry) int { return strings.Compare(a.Path, b.Path) })
	return entries, nil
}

// Get reads an entry.
func (l *Library) Get(kind, path string) ([]byte, error) {
	file, err := l.file(kind, path)
	if err != nil {
		return nil, err
	}
	l.mu.RLock()
	defer l.mu.RUnlock()
	data, err := os.ReadFile(file)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, ErrLibraryNotFound
	}
	return data, err
}

// Put saves an entry, replacing one with the same path.
func (l *Library) Put(kind, path string, data []byte) error {
	file, err := l.file(kind, path)
	if err != nil {
		return err
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		return fmt.Errorf("create library folder: %w", err)
	}
	return WriteFileAtomic(file, data, 0o644)
}

// Delete removes an entry and the folders it leaves empty.
func (l *Library) Delete(kind, path string) error {
	file, err := l.file(kind, path)
	if err != nil {
		return err
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if err := os.Remove(file); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return ErrLibraryNotFound
		}
		return err
	}
	top := filepath.Join(l.base, kind)
	for dir := filepath.Dir(file); dir != top; dir = filepath.Dir(dir) {
		if os.Remove(dir) != nil { // not empty
			break
		}
	}
	return nil
}
