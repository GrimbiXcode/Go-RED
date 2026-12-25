package state

import (
	"encoding/hex"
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
	"github.com/GrimbiXcode/Go-RED/internal/msgcodec"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

// DefaultContextFlushInterval is how often a FileContextStorage writes
// changed context when no interval is configured (Node-RED's
// localfilesystem default).
const DefaultContextFlushInterval = 30 * time.Second

// FileContextStorage is the "localfilesystem" context store: every scope
// instance is a JSON object in its own file under
//
//	context/<store>/global.json
//	context/<store>/flow/<flowID>.json
//	context/<store>/node/<flowID>/<nodeID>.json
//
// Reads and writes work on an in-memory copy (loaded on the first Open of a
// scope instance); changed instances are written every flush interval, on
// Flush and on Close, through WriteFileAtomic with mode 0600. Values are
// deep-copied on Set and Get, so nothing outside the store can change a
// value while it is being written. Buffers and times survive a restart as what
// they are (msgcodec). A value JSON cannot encode is kept in
// memory and left out of the file, with a warning.
type FileContextStorage struct {
	dir string

	mu     sync.Mutex
	stores map[string]*fileContext
	closed bool

	stop chan struct{}
	wg   sync.WaitGroup
}

// fileContext is one scope instance of a FileContextStorage.
type fileContext struct {
	path string

	// writeMu serializes flushes, so an older snapshot can never be
	// written after a newer one.
	writeMu sync.Mutex

	mu    sync.RWMutex
	data  map[string]any
	dirty bool
}

// NewFileContextStorage opens the store name (a flow-ID-shaped name) under
// data's context directory and starts writing changes every interval
// (DefaultContextFlushInterval when interval <= 0).
func NewFileContextStorage(data DataDir, name string, interval time.Duration) (*FileContextStorage, error) {
	if err := engine.ValidateFlowID(name); err != nil {
		return nil, fmt.Errorf("context store name: %w", err)
	}
	dir := filepath.Join(data.Context(), name)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("context store %s: %w", name, err)
	}
	if interval <= 0 {
		interval = DefaultContextFlushInterval
	}
	s := &FileContextStorage{dir: dir, stores: make(map[string]*fileContext), stop: make(chan struct{})}
	s.wg.Add(1)
	go s.flushLoop(interval)
	return s, nil
}

func (s *FileContextStorage) flushLoop(interval time.Duration) {
	defer s.wg.Done()
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-s.stop:
			return
		case <-ticker.C:
			if err := s.Flush(); err != nil {
				slog.Error("failed to write context", "err", err)
			}
		}
	}
}

// fileName maps an ID to a file name: IDs of the flow ID alphabet as they
// are, anything else (Node-RED node IDs contain dots) hex-encoded behind a
// "~", which that alphabet does not contain, so names never collide or
// escape the directory.
func fileName(id string) string {
	if engine.ValidateFlowID(id) == nil {
		return id
	}
	return "~" + hex.EncodeToString([]byte(id))
}

// idOfFileName is the inverse of fileName; ok is false for names
// fileName cannot produce.
func idOfFileName(name string) (string, bool) {
	if !strings.HasPrefix(name, "~") {
		return name, engine.ValidateFlowID(name) == nil
	}
	raw, err := hex.DecodeString(name[1:])
	if err != nil {
		return "", false
	}
	return string(raw), true
}

// path is the file of one scope instance.
func (s *FileContextStorage) path(scope registry.ContextScope, id string) string {
	switch scope {
	case registry.ContextScopeGlobal:
		return filepath.Join(s.dir, "global.json")
	case registry.ContextScopeFlow:
		return filepath.Join(s.dir, "flow", fileName(id)+".json")
	default:
		flowID, nodeID, _ := strings.Cut(id, "/")
		return filepath.Join(s.dir, "node", fileName(flowID), fileName(nodeID)+".json")
	}
}

// Open implements registry.ContextStorage.
func (s *FileContextStorage) Open(scope registry.ContextScope, id string) registry.ContextStore {
	key := string(scope) + "/" + id
	s.mu.Lock()
	defer s.mu.Unlock()
	if c, ok := s.stores[key]; ok {
		return c
	}
	c := &fileContext{path: s.path(scope, id), data: map[string]any{}}
	c.load()
	s.stores[key] = c
	return c
}

// load reads the file of c, if there is one. A broken file is logged and
// kept until the store writes a new one.
func (c *fileContext) load() {
	raw, err := os.ReadFile(c.path)
	if errors.Is(err, os.ErrNotExist) {
		return
	}
	if err == nil {
		err = c.decode(raw)
	}
	if err != nil {
		slog.Error("failed to read context file, starting empty", "file", c.path, "err", err)
		c.data = map[string]any{}
	}
	if c.data == nil {
		c.data = map[string]any{}
	}
}

func (c *fileContext) decode(raw []byte) error {
	var values map[string]json.RawMessage
	if err := json.Unmarshal(raw, &values); err != nil {
		return err
	}
	for k, data := range values {
		v, err := msgcodec.DecodeValue(data)
		if err != nil {
			// Files from before buffers were stored may hold an object that
			// only looks like one.
			if err := json.Unmarshal(data, &v); err != nil {
				return err
			}
		}
		c.data[k] = v
	}
	return nil
}

// Delete implements registry.ContextStorage: the values and the file go.
func (s *FileContextStorage) Delete(scope registry.ContextScope, id string) {
	key := string(scope) + "/" + id
	s.mu.Lock()
	c, ok := s.stores[key]
	delete(s.stores, key)
	s.mu.Unlock()
	path := s.path(scope, id)
	if ok {
		c.mu.Lock()
		c.data, c.dirty = map[string]any{}, false
		c.mu.Unlock()
	}
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		slog.Warn("failed to remove context file", "file", path, "err", err)
	}
	if scope == registry.ContextScopeNode {
		// Drop the flow's node directory once it is empty.
		_ = os.Remove(filepath.Dir(path))
	}
}

// Clean implements registry.ContextStorage. Besides the opened scope
// instances it looks at the files of the flow on disk, so context left by
// nodes removed while the server was down goes too.
func (s *FileContextStorage) Clean(flowID string, keep func(scope registry.ContextScope, id string) bool) {
	type scoped struct {
		scope registry.ContextScope
		id    string
	}
	found := map[scoped]bool{}
	s.mu.Lock()
	for key := range s.stores {
		scope, id, _ := strings.Cut(key, "/")
		found[scoped{registry.ContextScope(scope), id}] = true
	}
	s.mu.Unlock()
	for _, name := range jsonFiles(filepath.Join(s.dir, "node", fileName(flowID))) {
		if nodeID, ok := idOfFileName(name); ok {
			found[scoped{registry.ContextScopeNode, flowID + "/" + nodeID}] = true
		}
	}
	for _, name := range jsonFiles(filepath.Join(s.dir, "flow")) {
		if id, ok := idOfFileName(name); ok {
			found[scoped{registry.ContextScopeFlow, id}] = true
		}
	}
	for c := range found {
		if registry.CleanCandidate(c.scope, c.id, flowID) && !keep(c.scope, c.id) {
			s.Delete(c.scope, c.id)
		}
	}
}

// jsonFiles lists the names, without ".json", of the JSON files in dir.
func jsonFiles(dir string) []string {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var names []string
	for _, e := range entries {
		if name, ok := strings.CutSuffix(e.Name(), ".json"); ok && e.Type().IsRegular() {
			names = append(names, name)
		}
	}
	return names
}

// Flush implements registry.ContextStorage: every changed scope instance
// is written now.
func (s *FileContextStorage) Flush() error {
	s.mu.Lock()
	stores := make([]*fileContext, 0, len(s.stores))
	for _, c := range s.stores {
		stores = append(stores, c)
	}
	s.mu.Unlock()
	var errs []error
	for _, c := range stores {
		if err := c.flush(); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// Close implements registry.ContextStorage: stops the background writer
// and flushes. Idempotent.
func (s *FileContextStorage) Close() error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil
	}
	s.closed = true
	s.mu.Unlock()
	close(s.stop)
	s.wg.Wait()
	return s.Flush()
}

// flush writes c if it changed. Values in data are never mutated in place
// (Set replaces them with private copies), so encoding a shallow snapshot
// outside the lock is safe.
func (c *fileContext) flush() error {
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	c.mu.Lock()
	if !c.dirty {
		c.mu.Unlock()
		return nil
	}
	snapshot := make(map[string]any, len(c.data))
	for k, v := range c.data {
		snapshot[k] = v
	}
	c.dirty = false
	c.mu.Unlock()

	if len(snapshot) == 0 {
		if err := os.Remove(c.path); err != nil && !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("remove context file: %w", err)
		}
		return nil
	}
	encoded := make(map[string]json.RawMessage, len(snapshot))
	for k, v := range snapshot {
		raw, err := msgcodec.EncodeValue(v)
		if err != nil {
			raw, err = json.Marshal(v) // e.g. a struct, which becomes an object
		}
		if err != nil {
			slog.Warn("context value cannot be stored in a file, kept in memory only", "file", c.path, "key", k, "err", err)
			continue
		}
		encoded[k] = raw
	}
	data, err := json.MarshalIndent(encoded, "", "  ")
	if err != nil {
		return fmt.Errorf("encode context: %w", err)
	}
	if err := os.MkdirAll(filepath.Dir(c.path), 0o700); err != nil {
		return fmt.Errorf("context directory: %w", err)
	}
	if err := WriteFileAtomic(c.path, data, 0o600); err != nil {
		c.mu.Lock()
		c.dirty = true
		c.mu.Unlock()
		return err
	}
	return nil
}

// Get implements registry.ContextStore.
func (c *fileContext) Get(key string) (any, bool) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	v, ok := c.data[key]
	if !ok {
		return nil, false
	}
	return registry.CloneValue(v), true
}

// Set implements registry.ContextStore.
func (c *fileContext) Set(key string, value any) {
	value = registry.CloneValue(value)
	c.mu.Lock()
	defer c.mu.Unlock()
	c.data[key] = value
	c.dirty = true
}

// Delete implements registry.ContextStore.
func (c *fileContext) Delete(key string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if _, ok := c.data[key]; ok {
		delete(c.data, key)
		c.dirty = true
	}
}

// Keys implements registry.ContextStore.
func (c *fileContext) Keys() []string {
	c.mu.RLock()
	defer c.mu.RUnlock()
	keys := make([]string, 0, len(c.data))
	for k := range c.data {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

var _ registry.ContextStorage = (*FileContextStorage)(nil)
