package engine

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"time"

	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

// What each deploy made run is kept (DeployLog). It serves two purposes: a
// flow can go back to what it was (RollBack), and a server that starts runs
// what ran before, not the edits nobody has deployed yet.

// DeployKind says how a state came about.
type DeployKind string

const (
	// KindDeploy is a deploy of the draft.
	KindDeploy DeployKind = "deploy"
	// KindRollback is a state from before that runs again.
	KindRollback DeployKind = "rollback"
	// KindStart is what a flow ran with when the server began to keep this.
	KindStart DeployKind = "start"
	// KindRollout came from the hub of this server.
	KindRollout DeployKind = "rollout"
	// KindDraft never ran: edits that a rollback replaced.
	KindDraft DeployKind = "draft"
)

// DeployState is what a flow runs with.
type DeployState struct {
	Flow *Flow
	// Subflows are those it places, directly or inside others.
	Subflows []*Subflow
	// Shared are the shared config nodes it refers to. Those of the server run
	// from the state of SharedFlowID; these are kept for a rollback.
	Shared []*Node
}

// DeployEntry describes a kept state.
type DeployEntry struct {
	ID     int64
	FlowID string
	At     time.Time
	// By is who did it, empty if unknown.
	By   string
	Kind DeployKind
	// From is the entry a rollback went back to.
	From int64
}

// DeployLog keeps the states (internal/deploys). The states handed to it have
// their secrets; those it returns do, too, as far as they are known.
type DeployLog interface {
	// Save keeps state. Unless it is a KindDraft, it is what the flow runs
	// with from now on. A state that is the same as the one before gets no
	// entry of its own.
	Save(entry DeployEntry, state DeployState) error
	// Running returns what the flow ran with last and since when, or nil.
	Running(flowID string) (*DeployState, time.Time, error)
	// Forget drops what the flow runs with; the entries stay.
	Forget(flowID string) error
	// Delete drops everything about a flow.
	Delete(flowID string) error
}

// SetDeployLog sets where deployed states are kept. Without one nothing is.
func (e *FlowEngine) SetDeployLog(log DeployLog) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.deploys = log
}

// deployCause says who deploys, and why.
type deployCause struct {
	by   string
	kind DeployKind
	from int64
	// only limits a deploy of several flows; nil means all of them.
	only func(flowID string) bool
	// revision is what the flow has to be at, if set.
	revision string
}

// DeployOption adds to a deploy.
type DeployOption func(*deployCause)

// DeployedBy names who deploys.
func DeployedBy(name string) DeployOption { return func(c *deployCause) { c.by = name } }

// OnlyFlows leaves out flows that a deploy of several ones would reach; the
// shared config nodes are asked for as SharedFlowID.
func OnlyFlows(may func(flowID string) bool) DeployOption {
	return func(c *deployCause) { c.only = may }
}

// AtRevision refuses to deploy a flow (ErrConflict) that is not what whoever
// deploys has seen. An empty revision refuses nothing.
func AtRevision(revision string) DeployOption {
	return func(c *deployCause) { c.revision = revision }
}

func causeOf(opts []DeployOption) deployCause {
	c := deployCause{kind: KindDeploy}
	for _, opt := range opts {
		opt(&c)
	}
	return c
}

// stateLocked is a copy of def with what it uses. subflows are those it
// places, shared the config nodes it may refer to.
func (e *FlowEngine) stateLocked(def *Flow, subflows map[string]*Subflow, shared map[string]*Node) DeployState {
	state := DeployState{Flow: def.Clone()}
	for _, id := range slices.Sorted(maps.Keys(subflows)) {
		state.Subflows = append(state.Subflows, subflows[id].Clone())
	}
	if def.ID != SharedFlowID {
		state.Shared = usedShared(def, state.Subflows, shared)
	}
	return state
}

// DraftState is a copy of the draft of a flow with what it uses, with secrets.
func (e *FlowEngine) DraftState(flowID string) (DeployState, error) {
	e.mu.RLock()
	defer e.mu.RUnlock()
	def, ok := e.flows[flowID]
	if !ok {
		return DeployState{}, fmt.Errorf("%w: %s", ErrFlowNotFound, flowID)
	}
	return e.stateLocked(def, e.collectSubflowsLocked(def.Nodes), e.flows[SharedFlowID].Nodes), nil
}

// NewDeployState puts a flow together with those of subflows and shared
// config nodes that it uses, for one that does not come from this server.
func NewDeployState(flow *Flow, subflows map[string]*Subflow, shared map[string]*Node) DeployState {
	state := DeployState{Flow: flow}
	used := collectSubflows(flow.Nodes, subflows)
	for _, id := range slices.Sorted(maps.Keys(used)) {
		state.Subflows = append(state.Subflows, used[id])
	}
	state.Shared = usedShared(flow, state.Subflows, shared)
	return state
}

// usedShared returns copies of the shared config nodes that def and the
// subflows it places refer to, directly or through others, sorted by ID.
func usedShared(def *Flow, subflows []*Subflow, shared map[string]*Node) []*Node {
	refs, used := stateRefs(def, subflows), map[string]*Node{}
	for grew := true; grew; {
		grew = false
		for id, n := range shared {
			if refs[id] && used[id] == nil && def.Nodes[id] == nil {
				used[id], grew = n, true
				collectStrings(n.Config, refs)
			}
		}
	}
	used = cloneNodes(used)
	out := make([]*Node, 0, len(used))
	for _, id := range slices.Sorted(maps.Keys(used)) {
		out = append(out, used[id])
	}
	return out
}

// stateRefs are all strings a flow could refer to a config node with.
func stateRefs(def *Flow, subflows []*Subflow) map[string]bool {
	refs := map[string]bool{}
	from := func(nodes map[string]*Node, groups map[string]*Group) {
		for _, n := range nodes {
			collectStrings(n.Config, refs)
		}
		for _, g := range groups {
			for _, v := range g.Env {
				collectStrings(v.Value, refs)
			}
		}
	}
	from(def.Nodes, def.Groups)
	for _, v := range def.Config.Environment {
		refs[v] = true
	}
	for _, sf := range subflows {
		from(sf.Nodes, sf.Groups)
		for _, v := range sf.Env {
			collectStrings(v.Value, refs)
		}
	}
	return refs
}

// recordLocked keeps what fr runs with since at. It comes before the flow is
// persisted as deployed: LoadAllFlows trusts the newer of the two.
func (e *FlowEngine) recordLocked(fr *flowRuntime, at time.Time, cause deployCause) {
	if e.deploys == nil {
		return
	}
	var shared map[string]*Node
	if s := e.active[SharedFlowID]; s != nil {
		shared = s.def.Nodes
	}
	entry := DeployEntry{FlowID: fr.id, At: at, By: cause.by, Kind: cause.kind, From: cause.from}
	if err := e.deploys.Save(entry, e.stateLocked(fr.def, fr.subflows, shared)); err != nil {
		slog.Error("the deployed state is not kept: no rollback to it, and a restart runs the draft", "flow", fr.id, "err", err)
	}
}

func (e *FlowEngine) forgetRunningLocked(flowID string) {
	if e.deploys == nil {
		return
	}
	if err := e.deploys.Forget(flowID); err != nil {
		slog.Error("the state of a flow could not be dropped", "flow", flowID, "err", err)
	}
}

// keptLocked returns what def ran with before the server stopped, if its
// draft has edits since then. A draft without any is what ran, also when the
// file was replaced while the server was down.
func (e *FlowEngine) keptLocked(def *Flow) *DeployState {
	if e.deploys == nil || !def.UpdatedAt.After(def.DeployedAt) {
		return nil
	}
	state, since, err := e.deploys.Running(def.ID)
	if err != nil {
		slog.Error("what a flow ran with cannot be read, its draft runs", "flow", def.ID, "err", err)
		return nil
	}
	if state == nil || def.DeployedAt.After(since) {
		return nil
	}
	state.Flow.ID, state.Flow.Order, state.Flow.CreatedAt = def.ID, def.Order, def.CreatedAt
	state.Flow.UpdatedAt, state.Flow.DeployedAt = since, since
	return state
}

// startLocked runs a loaded flow again as it ran before the server stopped.
// Edits since then stay in the draft.
func (e *FlowEngine) startLocked(def *Flow) error {
	if e.deploys == nil {
		return e.deployLocked(def, deployCause{kind: KindStart})
	}
	state := e.keptLocked(def)
	since := def.DeployedAt
	var snapshot *Flow
	var subflows map[string]*Subflow
	switch {
	case state != nil:
		snapshot, subflows, since = state.Flow, map[string]*Subflow{}, state.Flow.DeployedAt
		for _, sf := range state.Subflows {
			subflows[sf.ID] = sf
		}
		slog.Info("the flow has edits that are not deployed; it runs as before them", "flow", def.ID)
	case def.UpdatedAt.After(def.DeployedAt): // nothing is known about what ran
		return e.deployLocked(def, deployCause{kind: KindStart})
	default:
		if err := def.Validate(); err != nil {
			return fmt.Errorf("%w: %v", ErrInvalidFlow, err)
		}
		snapshot = def.Clone()
		subflows = e.collectSubflowsLocked(def.Nodes)
	}
	fr, err := e.launchLocked(def, snapshot, subflows)
	if err != nil {
		return err
	}
	if state == nil {
		e.recordLocked(fr, since, deployCause{kind: KindStart})
	}
	e.markDeployedLocked(def, fr, since)
	return nil
}

// markDeployedLocked notes that fr runs what def was at that time.
func (e *FlowEngine) markDeployedLocked(def *Flow, fr *flowRuntime, at time.Time) {
	def.Status, def.DeployedAt = FlowStatusActive, at
	fr.def.Status, fr.def.DeployedAt = FlowStatusActive, at
	e.persistLocked(def)
	e.publishFlowStatus(def, "")
}

// Dependency is a subflow or a shared config node that a kept state has in
// another version than there is now. Other flows may use it as well.
type Dependency struct {
	Subflow  bool // otherwise it is a shared config node
	ID, Name string
	// Missing means that it is gone; a rollback always brings it back.
	Missing bool
	// UsedBy are the other flows that use it.
	UsedBy []string
}

// Key identifies d in RollbackOptions.Restore.
func (d Dependency) Key() string {
	if d.Subflow {
		return "subflow:" + d.ID
	}
	return "node:" + d.ID
}

func sameJSON(a, b any) bool {
	x, errA := json.Marshal(a)
	y, errB := json.Marshal(b)
	return errA == nil && errB == nil && string(x) == string(y)
}

// sameContent compares two versions of a subflow apart from their times.
func sameContent(a, b *Subflow) bool {
	x, y := *a, *b
	x.CreatedAt, x.UpdatedAt = y.CreatedAt, y.UpdatedAt
	return sameJSON(x, y)
}

// sameSubflow and sameSharedNode do not look at secrets: a rollback keeps the
// current ones.
func (e *FlowEngine) sameSubflow(a, b *Subflow) bool {
	x, y := a.Clone(), b.Clone()
	e.stripNodes(x.Nodes)
	e.stripNodes(y.Nodes)
	return sameContent(x, y)
}

func (e *FlowEngine) sameSharedNode(a, b *Node) bool {
	pair := cloneNodes(map[string]*Node{"a": a, "b": b})
	e.stripNodes(pair)
	return sameJSON(pair["a"], pair["b"])
}

// Dependencies compares what a kept state uses with what there is now.
func (e *FlowEngine) Dependencies(flowID string, state DeployState) []Dependency {
	e.mu.RLock()
	defer e.mu.RUnlock()
	return e.dependenciesLocked(flowID, state)
}

func (e *FlowEngine) dependenciesLocked(flowID string, state DeployState) []Dependency {
	out := []Dependency{}
	others := func(uses func(*Flow) bool) []string {
		names := []string{}
		for id, f := range e.flows {
			if id != flowID && id != SharedFlowID && uses(f) {
				names = append(names, f.Name)
			}
		}
		slices.Sort(names)
		return names
	}
	for _, sf := range state.Subflows {
		now := e.subflows[sf.ID]
		if now != nil && e.sameSubflow(now, sf) {
			continue
		}
		out = append(out, Dependency{Subflow: true, ID: sf.ID, Name: sf.Name, Missing: now == nil,
			UsedBy: others(func(f *Flow) bool { return e.usesSubflowLocked(f.Nodes, sf.ID) })})
	}
	drafts := e.flows[SharedFlowID].Nodes
	for _, n := range state.Shared {
		now := drafts[n.ID]
		if now != nil && e.sameSharedNode(now, n) {
			continue
		}
		out = append(out, Dependency{ID: n.ID, Name: n.Name, Missing: now == nil,
			UsedBy: others(func(f *Flow) bool {
				return slices.ContainsFunc(e.stateLocked(f, e.collectSubflowsLocked(f.Nodes), drafts).Shared, func(s *Node) bool { return s.ID == n.ID })
			})})
	}
	return out
}

// RollbackOptions say how a flow goes back.
type RollbackOptions struct {
	Mode DeployMode
	By   string
	// From is the entry of the state.
	From int64
	// Restore are the dependencies (Dependency.Key) to put back as well.
	// Missing ones always are.
	Restore []string
	// DraftOnly replaces the draft and deploys nothing.
	DraftOnly bool
	// Kind is KindRollback if it is empty.
	Kind DeployKind
}

// RollBack makes the draft of a flow what it was in a kept state and deploys
// it. Edits of the draft that were not deployed are kept as an entry of their
// own. Nodes that are there now keep the secrets they have. If the deploy
// fails, everything is as before, also what runs.
func (e *FlowEngine) RollBack(flowID string, state DeployState, opts RollbackOptions) error {
	if err := notShared(flowID); err != nil {
		return err
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	def, ok := e.flows[flowID]
	if !ok {
		return fmt.Errorf("%w: %s", ErrFlowNotFound, flowID)
	}

	restore := map[string]bool{}
	for _, d := range e.dependenciesLocked(flowID, state) {
		if d.Missing || slices.Contains(opts.Restore, d.Key()) {
			restore[d.Key()] = true
		}
	}
	now := time.Now().UTC()
	next := state.Flow.Clone()
	next.ID, next.Order, next.CreatedAt, next.UpdatedAt = def.ID, def.Order, def.CreatedAt, now
	next.Status, next.DeployedAt = def.Status, def.DeployedAt
	e.currentSecrets(def.Nodes, next.Nodes)
	if err := next.Validate(); err != nil {
		return fmt.Errorf("%w: %v", ErrInvalidFlow, err)
	}
	if e.deploys != nil && e.hasEditsLocked(def, restore) {
		draft := e.stateLocked(def, e.collectSubflowsLocked(def.Nodes), e.flows[SharedFlowID].Nodes)
		if err := e.deploys.Save(DeployEntry{FlowID: flowID, At: now, By: opts.By, Kind: KindDraft}, draft); err != nil {
			return fmt.Errorf("%w: the draft could not be kept: %v", ErrPersist, err)
		}
	}

	before := e.draftsLocked(flowID)
	if err := e.replaceDraftsLocked(next, state, restore, now); err != nil {
		return errors.Join(err, before.restore())
	}
	if opts.DraftOnly {
		e.publishFlowStatus(next, "")
		return nil
	}
	was, shared := e.active[flowID], e.active[SharedFlowID].def
	err := e.deployModeLocked(next, opts.Mode, deployCause{by: opts.By, kind: cmp.Or(opts.Kind, KindRollback), from: opts.From})
	if err == nil {
		return nil
	}
	if undo := before.restore(); undo != nil {
		return errors.Join(err, undo)
	}
	e.resumeLocked(def, was, shared)
	return err
}

// hasEditsLocked reports whether replacing the draft of def and what is in
// restore loses edits that never ran.
func (e *FlowEngine) hasEditsLocked(def *Flow, restore map[string]bool) bool {
	if def.UpdatedAt.After(def.DeployedAt) {
		return true
	}
	for id := range e.changedSharedLocked() {
		if restore["node:"+id] && e.flows[SharedFlowID].Nodes[id] != nil {
			return true
		}
	}
	return false
}

// resumeLocked runs a flow again as it ran before a deploy that failed.
func (e *FlowEngine) resumeLocked(def *Flow, was *flowRuntime, shared *Flow) {
	if e.active[SharedFlowID].def != shared {
		sd, err := e.prepareSharedLocked(shared.Clone(), nil, def.ID, deployCause{kind: KindStart})
		if err != nil {
			slog.Error("the shared config nodes do not run as before", "err", err)
		}
		sd.apply()
	}
	if was == nil || e.active[def.ID] == was {
		e.publishFlowStatus(def, "")
		return
	}
	fr, err := e.launchLocked(def, was.def, was.subflows)
	if err != nil {
		slog.Error("the flow does not run as before the rollback that failed", "flow", def.ID, "err", err)
		return
	}
	at := was.def.DeployedAt
	e.recordLocked(fr, at, deployCause{kind: KindStart}) // the same as before, so no new entry
	e.markDeployedLocked(def, fr, at)
}

// drafts are the definitions a rollback replaces.
type drafts struct {
	e        *FlowEngine
	flow     *Flow
	shared   *Flow
	subflows map[string]*Subflow
	updated  map[string]time.Time
	status   FlowStatus
}

func (e *FlowEngine) draftsLocked(flowID string) *drafts {
	d := &drafts{e: e, flow: e.flows[flowID], shared: e.flows[SharedFlowID], subflows: maps.Clone(e.subflows), updated: map[string]time.Time{}}
	d.status = d.flow.Status
	for id, f := range e.flows {
		d.updated[id] = f.UpdatedAt
	}
	return d
}

// restore puts the definitions back.
func (d *drafts) restore() error {
	e := d.e
	d.flow.Status = d.status
	var errs []error
	for id, sf := range e.subflows {
		if old := d.subflows[id]; old == nil {
			if e.subflowStore != nil {
				errs = append(errs, e.subflowStore.DeleteSubflow(id))
			}
		} else if old != sf {
			errs = append(errs, e.persistSubflowLocked(old))
		}
	}
	e.subflows = d.subflows
	if e.flows[SharedFlowID] != d.shared {
		e.flows[SharedFlowID] = d.shared
		errs = append(errs, e.persistLocked(d.shared))
	}
	e.flows[d.flow.ID] = d.flow
	for id, at := range d.updated {
		if f := e.flows[id]; id == d.flow.ID || !f.UpdatedAt.Equal(at) {
			f.UpdatedAt = at
			errs = append(errs, e.persistLocked(f))
		}
	}
	return errors.Join(errs...)
}

// replaceDraftsLocked stores next and the dependencies of state in restore.
func (e *FlowEngine) replaceDraftsLocked(next *Flow, state DeployState, restore map[string]bool, now time.Time) error {
	subflows := maps.Clone(e.subflows)
	var changed []*Subflow
	for _, sf := range state.Subflows {
		if !restore["subflow:"+sf.ID] {
			continue
		}
		c := sf.Clone()
		c.CreatedAt, c.UpdatedAt = now, now
		if old := e.subflows[sf.ID]; old != nil {
			c.CreatedAt = old.CreatedAt
			e.currentSecrets(old.Nodes, c.Nodes)
		}
		subflows[c.ID] = c
		changed = append(changed, c)
	}
	e.subflows = subflows
	for _, sf := range changed {
		if err := e.checkSubflowLocked(sf); err != nil {
			return err
		}
		if err := e.persistSubflowLocked(sf); err != nil {
			return err
		}
	}
	shared := e.flows[SharedFlowID].Clone()
	replaced := false
	for _, n := range state.Shared {
		if restore["node:"+n.ID] {
			nodes := cloneNodes(map[string]*Node{n.ID: n})
			e.currentSecrets(shared.Nodes, nodes)
			shared.Nodes[n.ID], replaced = nodes[n.ID], true
		}
	}
	if replaced {
		if err := e.checkShared(shared); err != nil {
			return err
		}
		if err := e.replaceLocked(shared); err != nil {
			return err
		}
	}
	if err := e.persistLocked(next); err != nil {
		return err
	}
	e.flows[next.ID] = next
	for id, f := range e.flows {
		if id != next.ID && slices.ContainsFunc(changed, func(sf *Subflow) bool { return e.usesSubflowLocked(f.Nodes, sf.ID) }) {
			f.UpdatedAt = now
			if err := e.persistLocked(f); err != nil {
				return err
			}
			e.publishFlowStatus(f, "")
		}
	}
	return nil
}

// currentSecrets gives nodes of a kept state the secrets that the same nodes
// have now. A secret that is gone comes back with its last value, and a
// reference to one (registry.IsReference) belongs to the state.
func (e *FlowEngine) currentSecrets(now, nodes map[string]*Node) {
	for id, n := range nodes {
		cur := now[id]
		if cur == nil || cur.Type != n.Type {
			continue
		}
		for _, field := range e.secretFields(n.Type) {
			if registry.IsReference(n.Config[field]) {
				continue
			}
			if v := cur.Config[field]; isSet(v) && isSet(n.Config[field]) {
				n.Config[field] = v
			}
		}
	}
}

// MaskState hides the secrets of a kept state, for clients.
func (e *FlowEngine) MaskState(state *DeployState) {
	e.maskNodes(state.Flow.Nodes)
	for _, sf := range state.Subflows {
		e.maskNodes(sf.Nodes)
	}
	for _, n := range state.Shared {
		e.maskNodes(map[string]*Node{n.ID: n})
	}
}
