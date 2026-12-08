package engine

import (
	"errors"
	"fmt"
	"log/slog"
	"sort"
	"time"

	"github.com/google/uuid"
)

// Subflow definitions are global and live next to the flows in the engine
// (e.subflows, under e.mu). Running flows never read them: deploy copies
// the subflows a flow uses into its snapshot (collectSubflowsLocked).

// SetSubflowStore sets where subflow definitions are persisted. Without
// one the engine keeps subflows in memory only.
func (e *FlowEngine) SetSubflowStore(store SubflowStore) {
	e.subflowStore = store
}

// GetSubflow returns a copy of a subflow definition.
func (e *FlowEngine) GetSubflow(id string) (*Subflow, error) {
	e.mu.RLock()
	defer e.mu.RUnlock()
	sf, ok := e.subflows[id]
	if !ok {
		return nil, fmt.Errorf("%w: %s", ErrSubflowNotFound, id)
	}
	return e.maskedSubflow(sf), nil
}

// maskedSubflow is what the engine hands out for a subflow: a copy with
// secrets masked (secrets.go).
func (e *FlowEngine) maskedSubflow(sf *Subflow) *Subflow {
	c := sf.Clone()
	e.maskNodes(c.Nodes)
	return c
}

// GetAllSubflows returns copies of every subflow, sorted by name and ID.
func (e *FlowEngine) GetAllSubflows() []*Subflow {
	e.mu.RLock()
	defer e.mu.RUnlock()
	out := make([]*Subflow, 0, len(e.subflows))
	for _, sf := range e.subflows {
		out = append(out, e.maskedSubflow(sf))
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Name != out[j].Name {
			return out[i].Name < out[j].Name
		}
		return out[i].ID < out[j].ID
	})
	return out
}

// CreateSubflow validates, persists and registers a new subflow. An empty
// ID gets a generated one; missing timestamps, nodes and connections are
// filled in. The engine takes ownership of sf. Returns a copy.
func (e *FlowEngine) CreateSubflow(sf *Subflow) (*Subflow, error) {
	if sf == nil {
		return nil, errors.New("subflow is nil")
	}
	if sf.ID == "" {
		sf.ID = "sf-" + uuid.New().String()
	}
	if err := ValidateFlowID(sf.ID); err != nil {
		return nil, err
	}
	if sf.Nodes == nil {
		sf.Nodes = map[string]*Node{}
	}
	if sf.Connections == nil {
		sf.Connections = []NodeConnection{}
	}
	// A placeholder has no value to keep (an import of a masked copy).
	e.restoreNodes(sf.Nodes, nil)
	now := time.Now().UTC()
	if sf.CreatedAt.IsZero() {
		sf.CreatedAt = now
	}
	sf.UpdatedAt = now

	e.mu.Lock()
	defer e.mu.Unlock()
	if _, exists := e.subflows[sf.ID]; exists {
		return nil, fmt.Errorf("%w: %s", ErrSubflowExists, sf.ID)
	}
	if err := e.checkSubflowLocked(sf); err != nil {
		return nil, err
	}
	if err := e.persistSubflowLocked(sf); err != nil {
		return nil, err
	}
	e.subflows[sf.ID] = sf
	slog.Info("subflow created", "subflow", sf.ID, "name", sf.Name)
	return e.maskedSubflow(sf), nil
}

// UpdateSubflow applies mutate to a copy of the subflow, validates the
// result (including that it does not end up containing itself), persists
// it and returns a copy. Flows that use the subflow, directly or through
// other subflows, get a new UpdatedAt: they have undeployed changes now.
// Running flows keep the subflow as it was when they were deployed.
func (e *FlowEngine) UpdateSubflow(id string, mutate func(*Subflow) error) (*Subflow, error) {
	e.mu.Lock()
	defer e.mu.Unlock()

	cur, ok := e.subflows[id]
	if !ok {
		return nil, fmt.Errorf("%w: %s", ErrSubflowNotFound, id)
	}
	next := cur.Clone()
	if err := mutate(next); err != nil {
		return nil, err
	}
	next.ID, next.CreatedAt = id, cur.CreatedAt
	if next.Nodes == nil {
		next.Nodes = map[string]*Node{}
	}
	// The editor sends back the masked copy it read: placeholders keep
	// the stored secret.
	e.restoreNodes(next.Nodes, e.nodeSecrets(cur.Nodes))
	if next.Connections == nil {
		next.Connections = []NodeConnection{}
	}
	next.UpdatedAt = time.Now().UTC()
	if err := e.checkSubflowLocked(next); err != nil {
		return nil, err
	}
	if err := e.persistSubflowLocked(next); err != nil {
		return nil, err
	}
	e.subflows[id] = next

	for _, def := range e.flows {
		if e.usesSubflowLocked(def.Nodes, id) {
			def.UpdatedAt = next.UpdatedAt
			e.persistLocked(def)
		}
	}
	return e.maskedSubflow(next), nil
}

// DeleteSubflow removes a subflow that no flow and no other subflow
// places; otherwise it returns ErrSubflowInUse.
func (e *FlowEngine) DeleteSubflow(id string) error {
	e.mu.Lock()
	defer e.mu.Unlock()

	if _, ok := e.subflows[id]; !ok {
		return fmt.Errorf("%w: %s", ErrSubflowNotFound, id)
	}
	for _, def := range e.flows {
		if placesSubflow(def.Nodes, id) {
			return fmt.Errorf("%w: %s is used by flow %s", ErrSubflowInUse, id, def.ID)
		}
	}
	for otherID, other := range e.subflows {
		if otherID != id && placesSubflow(other.Nodes, id) {
			return fmt.Errorf("%w: %s is used by subflow %s", ErrSubflowInUse, id, otherID)
		}
	}
	if e.subflowStore != nil {
		if err := e.subflowStore.DeleteSubflow(id); err != nil && !errors.Is(err, ErrSubflowNotFound) {
			slog.Error("failed to delete persisted subflow", "subflow", id, "err", err)
			return fmt.Errorf("%w: %v", ErrPersist, err)
		}
	}
	delete(e.subflows, id)
	slog.Info("subflow deleted", "subflow", id)
	return nil
}

// LoadAllSubflows loads every persisted subflow into the engine. Subflows
// with an invalid ID are skipped and logged.
func (e *FlowEngine) LoadAllSubflows() error {
	if e.subflowStore == nil {
		return errors.New("no subflow store configured")
	}
	subflows, err := e.subflowStore.LoadAllSubflows()
	if err != nil {
		return fmt.Errorf("failed to load subflows: %w", err)
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	for _, sf := range subflows {
		if err := ValidateFlowID(sf.ID); err != nil {
			slog.Warn("skipping persisted subflow with invalid ID", "subflow", sf.ID, "err", err)
			continue
		}
		e.subflows[sf.ID] = sf
	}
	slog.Info("subflows loaded", "known", len(e.subflows))
	return nil
}

// checkSubflowLocked validates sf and makes sure that, with sf in place of
// the stored version, no subflow contains itself.
func (e *FlowEngine) checkSubflowLocked(sf *Subflow) error {
	if err := sf.Validate(); err != nil {
		return fmt.Errorf("%w: %v", ErrInvalidSubflow, err)
	}
	lookup := func(id string) *Subflow {
		if id == sf.ID {
			return sf
		}
		return e.subflows[id]
	}
	var visit func(id string, path []string) error
	visit = func(id string, path []string) error {
		for _, p := range path {
			if p == id {
				return fmt.Errorf("%w: %s contains itself", ErrInvalidSubflow, sf.ID)
			}
		}
		next := lookup(id)
		if next == nil {
			return nil
		}
		for _, used := range usedSubflows(next.Nodes) {
			if err := visit(used, append(path, id)); err != nil {
				return err
			}
		}
		return nil
	}
	return visit(sf.ID, nil)
}

// usesSubflowLocked reports whether nodes place subflow id, directly or
// through other subflows. Must be called with e.mu held.
func (e *FlowEngine) usesSubflowLocked(nodes map[string]*Node, id string) bool {
	_, ok := e.collectSubflowsLocked(nodes)[id]
	return ok
}

// placesSubflow reports whether nodes contain an instance of subflow id.
func placesSubflow(nodes map[string]*Node, id string) bool {
	for _, n := range nodes {
		if sfID, ok := SubflowID(n.Type); ok && sfID == id {
			return true
		}
	}
	return false
}

func (e *FlowEngine) persistSubflowLocked(sf *Subflow) error {
	if e.subflowStore == nil {
		return nil
	}
	if err := e.subflowStore.SaveSubflow(sf); err != nil {
		slog.Error("failed to persist subflow", "subflow", sf.ID, "err", err)
		return fmt.Errorf("%w: %v", ErrPersist, err)
	}
	return nil
}

// SubflowsUsedBy returns copies of every subflow the nodes place, directly
// or through other subflows, sorted by ID, without secrets (exports).
// Unknown IDs are left out.
func (e *FlowEngine) SubflowsUsedBy(nodes map[string]*Node) []*Subflow {
	e.mu.RLock()
	defer e.mu.RUnlock()
	used := e.collectSubflowsLocked(nodes)
	out := make([]*Subflow, 0, len(used))
	for _, sf := range used {
		c := sf.Clone()
		e.stripNodes(c.Nodes)
		out = append(out, c)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}
