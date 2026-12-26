package state

import (
	"os"
	"time"

	"github.com/GrimbiXcode/Go-RED/internal/engine"
)

// SubflowStore persists one JSON file per subflow definition in the
// subflows directory of a DataDir, with backups and quarantine under
// backups/subflows and quarantine/subflows. Files carry the same
// schemaVersion and run the same migrations as flow files: a subflow has
// the same nodes and connections. It implements engine.SubflowStore.
type SubflowStore struct {
	docStore[engine.Subflow]
}

// subflowFile is the on-disk shape of a subflow.
type subflowFile struct {
	SchemaVersion int `json:"schemaVersion"`
	*engine.Subflow
}

// NewSubflowStore opens the subflow store in the data directory basePath.
func NewSubflowStore(basePath string, opts Options) (*SubflowStore, error) {
	dir, err := OpenDataDir(basePath)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(dir.Subflows(), 0o755); err != nil {
		return nil, err
	}
	return &SubflowStore{docStore[engine.Subflow]{
		kind:          "subflow",
		live:          dir.Subflows(),
		backups:       dir.SubflowBackups(),
		quarantineDir: dir.SubflowQuarantine(),
		notFound:      engine.ErrSubflowNotFound,
		wrap: func(version int, sf *engine.Subflow) any {
			return subflowFile{SchemaVersion: version, Subflow: sf}
		},
		id:   func(sf *engine.Subflow) string { return sf.ID },
		fill: fillSubflow,
		opts: normalizeOptions(opts),
		now:  time.Now,
	}}, nil
}

// fillSubflow sets a missing ID and nil collections after decoding.
func fillSubflow(sf *engine.Subflow, id string) {
	if sf.ID == "" {
		sf.ID = id
	}
	if sf.Nodes == nil {
		sf.Nodes = map[string]*engine.Node{}
	}
	if sf.Connections == nil {
		sf.Connections = []engine.NodeConnection{}
	}
}

// SaveSubflow writes the subflow atomically, backing up the version it
// replaces.
func (s *SubflowStore) SaveSubflow(sf *engine.Subflow) error { return s.save(sf) }

// LoadAllSubflows reads every subflow file; bad files are quarantined or
// skipped as for flows.
func (s *SubflowStore) LoadAllSubflows() ([]*engine.Subflow, error) { return s.loadAll() }

// DeleteSubflow removes a subflow file; a missing one yields
// engine.ErrSubflowNotFound.
func (s *SubflowStore) DeleteSubflow(id string) error { return s.remove(id) }

var _ engine.SubflowStore = (*SubflowStore)(nil)
