// Package state provides persistence for flows and configurations.
package state

import (
	"errors"
	"os"
	"time"

	"github.com/GrimbiXcode/Go-RED/internal/engine"
)

var (
	// ErrCorruptFlowFile means a flow file is not valid JSON or not a JSON
	// object. LoadFlow reports it and leaves the file alone; LoadAllFlows
	// moves the file to the quarantine directory so the next start does not
	// trip over it again.
	ErrCorruptFlowFile = errors.New("corrupt flow file")

	// ErrSchemaVersionTooNew means a flow file was written by a newer Go-RED
	// whose schema this build cannot read. The file is skipped and never
	// modified, so downgrading and upgrading again loses nothing.
	ErrSchemaVersionTooNew = errors.New("flow file schema version too new")
)

// fileTimeLayout formats the UTC timestamp embedded in backup and quarantine
// file names. It is fixed width, so names sort chronologically.
const fileTimeLayout = "20060102T150405Z"

// Options tunes the FlowStore's backup rotation.
type Options struct {
	// BackupKeep is how many backups SaveFlow keeps per flow; beyond that the
	// oldest are pruned. 0 disables backups.
	BackupKeep int

	// BackupMinInterval is how old the newest backup of a flow must be before
	// SaveFlow makes another one. SaveFlow runs on every autosave, several
	// times a second while someone edits, so without the interval a burst of
	// keystrokes would rotate every useful backup out. 0 backs up on every
	// overwrite.
	BackupMinInterval time.Duration
}

// DefaultOptions returns the options NewFlowStore uses: five backups
// per flow, at most one every ten minutes.
func DefaultOptions() Options {
	return Options{
		BackupKeep:        5,
		BackupMinInterval: 10 * time.Minute,
	}
}

// FlowStore persists one JSON file per flow in the flows, backups and
// quarantine directories of a DataDir. It implements engine.FlowStore.
//
// Every file is the flow's own JSON object plus a top-level "schemaVersion"
// key (see migrate.go), so the engine's representation is untouched and old
// files can be upgraded on load.
type FlowStore struct {
	docStore[engine.Flow]
	dir DataDir
}

// NewFlowStore opens the flow store in the data directory basePath with
// DefaultOptions for backups.
func NewFlowStore(basePath string) (*FlowStore, error) {
	return NewFlowStoreWithOptions(basePath, DefaultOptions())
}

// NewFlowStoreWithOptions creates the data and flows directories if needed.
// Negative option values count as 0.
func NewFlowStoreWithOptions(basePath string, opts Options) (*FlowStore, error) {
	dir, err := OpenDataDir(basePath)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(dir.Flows(), 0o755); err != nil {
		return nil, err
	}
	return &FlowStore{
		dir: dir,
		docStore: docStore[engine.Flow]{
			kind:          "flow",
			live:          dir.Flows(),
			backups:       dir.Backups(),
			quarantineDir: dir.Quarantine(),
			notFound:      engine.ErrFlowNotFound,
			wrap: func(version int, flow *engine.Flow) any {
				return flowFile{SchemaVersion: version, Flow: flow}
			},
			id:   func(flow *engine.Flow) string { return flow.ID },
			fill: fillFlow,
			opts: normalizeOptions(opts),
			now:  time.Now,
		},
	}, nil
}

// fillFlow sets a missing ID and a nil node map after decoding.
func fillFlow(flow *engine.Flow, id string) {
	if flow.ID == "" {
		flow.ID = id
	}
	if flow.Nodes == nil {
		flow.Nodes = make(map[string]*engine.Node)
	}
}

func normalizeOptions(opts Options) Options {
	if opts.BackupKeep < 0 {
		opts.BackupKeep = 0
	}
	if opts.BackupMinInterval < 0 {
		opts.BackupMinInterval = 0
	}
	return opts
}

// flowFile is the on-disk shape of a flow: the flow's own fields, flattened
// into the same object, plus the schema version they were written under.
type flowFile struct {
	SchemaVersion int `json:"schemaVersion"`
	*engine.Flow
}

// SaveFlow writes the flow atomically: the JSON goes to a temporary file in
// the same directory, is fsynced, and is then renamed over the target, so a
// crash mid-write never leaves a truncated flow file behind. The version it
// replaces goes to the backups directory, rate-limited and pruned as
// Options describes.
func (sm *FlowStore) SaveFlow(flow *engine.Flow) error { return sm.save(flow) }

// saveFlow is SaveFlow with the backup optional: rewriting a file only to
// take secrets out of it must not copy the secrets into a backup.
func (sm *FlowStore) saveFlow(flow *engine.Flow, backup bool) error { return sm.write(flow, backup) }

// LoadFlow reads a single flow. A missing file yields engine.ErrFlowNotFound,
// an unparseable one ErrCorruptFlowFile (the file stays where it is) and one
// from a newer Go-RED ErrSchemaVersionTooNew. Files from older schema
// versions are migrated in memory; the file itself is rewritten on the next
// SaveFlow.
func (sm *FlowStore) LoadFlow(flowID string) (*engine.Flow, error) { return sm.load(flowID) }

// LoadAllFlows reads every flow file; see docStore.loadAll for how bad
// files are handled.
func (sm *FlowStore) LoadAllFlows() ([]*engine.Flow, error) { return sm.loadAll() }

// DeleteFlow removes a flow file. A missing file yields engine.ErrFlowNotFound.
// Backups of the flow are kept, so a deletion can still be undone by hand.
func (sm *FlowStore) DeleteFlow(flowID string) error { return sm.remove(flowID) }

// Backups returns the paths of the flow's backup files, oldest first. A flow
// without backups yields an empty list, not an error.
func (sm *FlowStore) Backups(flowID string) ([]string, error) { return sm.backupList(flowID) }

// decodeFlowFile turns the bytes of a flow file into a Flow (tests and
// restore tooling).
func decodeFlowFile(data []byte, flowID string) (*engine.Flow, error) {
	store := FlowStore{docStore: docStore[engine.Flow]{kind: "flow", fill: fillFlow}}
	return store.decode(data, flowID)
}

var _ engine.FlowStore = (*FlowStore)(nil)
