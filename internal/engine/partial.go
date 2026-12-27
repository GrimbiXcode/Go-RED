package engine

import (
	"fmt"
	"log/slog"
	"reflect"
	"slices"
	"sync"
	"time"
)

// DeployMode selects what a deploy of a running flow restarts.
type DeployMode string

const (
	// DeployFull stops the running flow and starts every node anew.
	DeployFull DeployMode = "full"
	// DeployNodes restarts only the nodes that changed since the last
	// deploy (Node-RED's "modified nodes"): new, removed and edited nodes,
	// and nodes whose config refers to one of those. Every other node keeps
	// running with its state; wires are swapped in place.
	DeployNodes DeployMode = "nodes"
)

// ParseDeployMode maps "", "full" and "nodes" to a mode.
func ParseDeployMode(s string) (DeployMode, error) {
	switch DeployMode(s) {
	case "", DeployFull:
		return DeployFull, nil
	case DeployNodes:
		return DeployNodes, nil
	}
	return "", fmt.Errorf("%w: unknown deploy mode %q", ErrInvalidFlow, s)
}

// DeployFlowMode deploys the known flow with the given ID. In DeployNodes
// mode a running flow restarts only its modified nodes, as long as nothing
// that every node sees changed: the flow's name, its config (environment,
// concurrency) and its groups must be the same, and neither version may
// place subflow instances. Nor may a parameter it refers to have another
// value by now. Otherwise, and for a flow that is not running,
// it is a full deploy.
func (e *FlowEngine) DeployFlowMode(flowID string, mode DeployMode, opts ...DeployOption) error {
	e.mu.Lock()
	defer e.mu.Unlock()

	def, ok := e.flows[flowID]
	if !ok {
		return fmt.Errorf("%w: %s", ErrFlowNotFound, flowID)
	}
	cause := causeOf(opts)
	if cause.revision != "" && cause.revision != def.Revision() {
		return ErrConflict
	}
	if flowID == SharedFlowID {
		return e.deploySharedLocked(mode == DeployFull, cause)
	}
	return e.deployModeLocked(def, mode, cause)
}

func (e *FlowEngine) deployModeLocked(def *Flow, mode DeployMode, cause deployCause) error {
	if mode == DeployNodes {
		if fr, running := e.active[def.ID]; running && e.canRedeployNodesLocked(fr, def) {
			return e.redeployNodesLocked(fr, def, cause)
		}
	}
	return e.deployLocked(def, cause)
}

// canRedeployNodesLocked reports whether def can replace what fr runs node
// by node: the root scope (environment, groups, flow name in NR_FLOW_NAME)
// and the flow's limits stay as they are.
func (e *FlowEngine) canRedeployNodesLocked(fr *flowRuntime, def *Flow) bool {
	old := fr.def
	return len(fr.subflows) == 0 &&
		len(e.collectSubflowsLocked(def.Nodes)) == 0 &&
		old.Name == def.Name &&
		reflect.DeepEqual(old.Config, def.Config) &&
		sameGroups(old.Groups, def.Groups) &&
		!e.outdatedLocked(fr, def)
}

// sameGroups compares groups by what nodes see (members, name, env), not
// by their place on the canvas.
func sameGroups(a, b map[string]*Group) bool {
	if len(a) != len(b) {
		return false
	}
	for id, ga := range a {
		gb, ok := b[id]
		if !ok || ga.Name != gb.Name || !slices.Equal(ga.Nodes, gb.Nodes) || !slices.Equal(ga.Env, gb.Env) {
			return false
		}
	}
	return true
}

// redeployNodesLocked replaces the modified nodes of fr with instances
// built from def. Must be called with e.mu held. If a new node cannot be
// created, nothing changes: the flow keeps running as it was and the
// error is returned.
func (e *FlowEngine) redeployNodesLocked(fr *flowRuntime, def *Flow, cause deployCause) error {
	if err := def.Validate(); err != nil {
		return fmt.Errorf("%w: %v", ErrInvalidFlow, err)
	}
	snapshot := def.Clone()
	g, err := e.plan(snapshot, nil)
	if err != nil {
		node, err := errPlan(err)
		return fmt.Errorf("%w %s: %v", ErrNodeInit, node, err)
	}
	shared, err := e.prepareSharedForLocked(def, cause)
	if err != nil {
		return err
	}
	var users map[string]bool
	if shared != nil {
		users = fr.dependents(shared.affected)
	}
	sw, err := fr.prepareSwap(snapshot, g, changedNodes(fr.def, snapshot, g.nodes, fr.nodes(), users))
	if err != nil {
		shared.abandon()
		slog.Warn("deploy of modified nodes failed, flow unchanged", "flow", fr.id, "err", err)
		return err
	}
	sw.retire(e.stopTimeout())
	shared.apply()
	nodes, flows := e.contextIDs(snapshot, nil)
	e.cleanContexts(fr.id, nodes, flows)
	sw.install()
	if shared != nil {
		e.renewOutdatedLocked("")
	}

	at := time.Now().UTC()
	e.recordLocked(fr, at, cause)
	e.markDeployedLocked(def, fr, at)
	return nil
}

// nodeSwap replaces nodes of a running flow while the others go on. It has
// three steps, so that a deploy can take them for several flows together:
// prepareSwap creates the new nodes and may fail without a trace, retire
// ends the old ones, install starts the new ones. Messages that arrive
// between the last two, or wait for a node, are kept for its successor.
type nodeSwap struct {
	fr       *flowRuntime
	snapshot *Flow
	graph    planned
	// next are all nodes after the swap, fresh the new ones among them, gone
	// the old ones that end.
	next, fresh map[string]*nodeInstance
	gone        []*nodeInstance
}

// prepareSwap creates new instances of the nodes in changed. g is the plan of
// snapshot; its scopes are those the flow runs with.
func (fr *flowRuntime) prepareSwap(snapshot *Flow, g planned, changed map[string]bool) (*nodeSwap, error) {
	old := fr.nodes()
	sw := &nodeSwap{fr: fr, snapshot: snapshot, graph: g, next: make(map[string]*nodeInstance, len(g.nodes)), fresh: make(map[string]*nodeInstance, len(changed))}
	for i := range g.nodes {
		spec := &g.nodes[i]
		spec.sc = fr.scopes[spec.sc.prefix]
		if inst, ok := old[spec.id]; ok && !changed[spec.id] {
			sw.next[spec.id] = inst
			continue
		}
		inst, err := fr.newInstance(snapshot, spec)
		if err != nil {
			sw.abandon()
			return nil, &initError{ownerOf(spec.id), err}
		}
		sw.next[spec.id], sw.fresh[spec.id] = inst, inst
	}
	for id, inst := range old {
		if sw.next[id] != inst {
			sw.gone = append(sw.gone, inst)
		}
	}
	return sw, nil
}

// initError is an ErrNodeInit that names the node (its full ID).
type initError struct {
	node string
	err  error
}

func (e *initError) Error() string   { return fmt.Sprintf("%v %s: %v", ErrNodeInit, e.node, e.err) }
func (e *initError) Is(t error) bool { return t == ErrNodeInit }

// abandon drops the prepared instances: the flow stays as it is.
func (sw *nodeSwap) abandon() {
	for _, inst := range sw.fresh {
		inst.cancel()
		closeNode(sw.fr.id, inst)
	}
}

// retire ends the instances that are replaced or gone, all at once and
// before any new one starts: a new one may need what an old one holds (a
// port, a connection).
func (sw *nodeSwap) retire(timeout time.Duration) {
	var wg sync.WaitGroup
	for _, inst := range sw.gone {
		sw.fr.sched.hold(inst)
		wg.Add(1)
		go func() {
			defer wg.Done()
			sw.fr.retire(inst, timeout)
		}()
	}
	wg.Wait()
}

// install puts the new instances in place, starts them and lets them handle
// what waited for their predecessors.
func (sw *nodeSwap) install() {
	fr := sw.fr
	for _, inst := range sw.fresh {
		fr.sched.hold(inst)
	}
	var removed int
	for _, inst := range sw.gone {
		fr.engine.clearNodeStatusOf(fr.id, inst.shown)
		next, kept := sw.next[inst.id]
		if !kept {
			removed++
		}
		if kept && next.input != nil {
			fr.sched.replace(inst, next)
			continue
		}
		fr.discardQueuedFor(inst, "the node was removed before they had their turn")
		fr.sched.release(inst)
	}
	fr.wire(sw.next, sw.graph.nodes, sw.graph.wires)
	fr.nodeSet.Store(&sw.next)
	fr.startNodes(sw.fresh)
	for _, inst := range sw.fresh {
		fr.sched.release(inst)
	}
	fr.def = sw.snapshot
	fr.name.Store(&sw.snapshot.Name)
	slog.Info("flow nodes redeployed", "flow", fr.id, "restarted", len(sw.fresh), "removed", removed, "kept", len(sw.next)-len(sw.fresh))
}

// changedNodes returns the IDs among specs that need a new instance: nodes
// that did not run before, nodes whose type, name or config changed, and
// nodes whose config refers to such a node or to one that is gone (a
// config node such as a broker, a link target), transitively. renew are
// others that have to change, too: they use a shared config node that does,
// or a parameter with a new value.
func changedNodes(old, next *Flow, specs []nodeSpec, running map[string]*nodeInstance, renew map[string]bool) map[string]bool {
	changed := map[string]bool{}
	for i := range specs {
		id := specs[i].id
		o, wasThere := old.Nodes[ownerOf(id)]
		n := next.Nodes[ownerOf(id)]
		if _, ran := running[id]; !ran || !wasThere || renew[id] || o.Type != n.Type || o.Name != n.Name || o.Processing != n.Processing || !reflect.DeepEqual(o.Config, n.Config) {
			changed[id] = true
		}
	}
	affected := map[string]bool{}
	for id := range changed {
		affected[id] = true
	}
	for id := range running {
		if !slices.ContainsFunc(specs, func(s nodeSpec) bool { return s.id == id }) {
			affected[id] = true
		}
	}
	for grew := true; grew; {
		grew = false
		for i := range specs {
			id := specs[i].id
			if !changed[id] && refersTo(next.Nodes[ownerOf(id)].Config, affected) {
				changed[id], affected[id], grew = true, true, true
			}
		}
	}
	return changed
}

// refersTo reports whether any string in v (walking maps and slices) is
// one of ids.
func refersTo(v any, ids map[string]bool) bool {
	switch x := v.(type) {
	case string:
		return ids[x]
	case map[string]any:
		for _, item := range x {
			if refersTo(item, ids) {
				return true
			}
		}
	case []any:
		for _, item := range x {
			if refersTo(item, ids) {
				return true
			}
		}
	case []string:
		for _, item := range x {
			if ids[item] {
				return true
			}
		}
	}
	return false
}

// retire stops one instance while its flow keeps running: it takes no
// more messages, its context ends, and once Start and running Receive calls
// returned (bounded by timeout), and so sent what they had to, it sends
// nothing any more, its event handlers are removed and it is closed.
func (fr *flowRuntime) retire(inst *nodeInstance, timeout time.Duration) {
	inst.mu.Lock()
	inst.retired = true
	inst.idle = make(chan struct{})
	if inst.running == 0 {
		close(inst.idle)
	}
	inst.mu.Unlock()
	inst.cancel()

	deadline := time.NewTimer(timeout)
	defer deadline.Stop()
wait:
	for _, done := range []chan struct{}{inst.started, inst.idle} {
		if done == nil {
			continue
		}
		select {
		case <-done:
		case <-deadline.C:
			// The timer fires only once, so do not wait on it again.
			slog.Warn("replaced node still running", "flow", fr.id, "node", inst.id)
			break wait
		}
	}
	inst.wires.Store(nil) // whatever it had in hand is passed on by now
	inst.rt.Unsubscribe()
	closeNode(fr.id, inst)
}

// DeployResult is the outcome of one flow in DeployFlows.
type DeployResult struct {
	FlowID string
	Err    error
}

// DeployFlows deploys the flows meant to run: those running and those
// whose last deploy failed, in tab order. With changedOnly it takes only
// those with changes since their last deploy (and the failed ones). Each
// flow deploys in mode; a failure does not stop the others. The shared config
// nodes come first, if they changed.
func (e *FlowEngine) DeployFlows(changedOnly bool, mode DeployMode, opts ...DeployOption) []DeployResult {
	var ids []string
	for _, def := range e.GetAllFlows() {
		switch {
		case def.Status == FlowStatusError:
		case def.Status != FlowStatusActive:
			continue
		case changedOnly && !def.UpdatedAt.After(def.DeployedAt):
			continue
		}
		ids = append(ids, def.ID)
	}
	e.mu.RLock()
	def := e.flows[SharedFlowID]
	shared := !changedOnly && len(def.Nodes) > 0 || def.UpdatedAt.After(def.DeployedAt) || len(e.changedSharedLocked()) > 0
	e.mu.RUnlock()
	if shared {
		ids = slices.Insert(ids, 0, SharedFlowID)
	}
	if only := causeOf(opts).only; only != nil {
		ids = slices.DeleteFunc(ids, func(id string) bool { return !only(id) })
	}
	results := make([]DeployResult, 0, len(ids))
	for _, id := range ids {
		results = append(results, DeployResult{FlowID: id, Err: e.DeployFlowMode(id, mode, opts...)})
	}
	return results
}
