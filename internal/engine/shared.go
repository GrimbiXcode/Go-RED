package engine

import (
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"reflect"
	"slices"
	"sync"
	"time"

	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

// Shared config nodes (a broker, an access profile) belong to no flow; every
// flow can refer to them, so several flows use one connection. They are the
// nodes of a flow of their own, SharedFlowID, which the engine always has and
// always runs. That way they are stored, masked, versioned and edited like
// any other node. The flow has no wires, and no list of flows contains it.
//
// Like every edit, one of a shared node changes nothing that runs until a
// deploy. A deploy of a flow brings along what it needs: the shared nodes it
// refers to that changed (sharedForLocked). The nodes of other running flows
// that use one of these restart as well, but as they were deployed, not as
// they are in the draft. A flow finds its own nodes before shared ones.

// SharedFlowID is the ID of the flow that holds the shared config nodes. No
// other flow can have it: IDs do not begin with an underscore.
const SharedFlowID = "_shared"

var (
	// ErrNodeInUse means a config node cannot move into one flow because
	// others use it.
	ErrNodeInUse = errors.New("config node is used elsewhere")
	// ErrNodeExists means a different config node with this ID is there.
	ErrNodeExists = errors.New("another config node with this ID exists")
)

// initShared creates the flow of the shared config nodes and runs it.
func (e *FlowEngine) initShared() {
	def := NewFlow(SharedFlowID, "")
	def.Status, def.DeployedAt = FlowStatusActive, def.UpdatedAt
	e.flows[SharedFlowID] = def
	fr, _, err := e.newFlowRuntime(def.Clone(), nil)
	if err != nil { // it has no nodes
		panic(err)
	}
	e.active[SharedFlowID] = fr
	e.publishRoutesLocked()
}

// checkShared reports what does not belong among the shared nodes. Types that
// are not registered are kept, like in any flow.
func (e *FlowEngine) checkShared(def *Flow) error {
	if len(def.Connections) > 0 || len(def.Groups) > 0 {
		return fmt.Errorf("%w: shared config nodes have no wires and no groups", ErrInvalidFlow)
	}
	for id, n := range def.Nodes {
		_, isSubflow := SubflowID(n.Type)
		if meta, err := e.registry.GetMetadata(n.Type); isSubflow || err == nil && meta.Category != ConfigCategory {
			return fmt.Errorf("%w: node %s (%s) is no config node and cannot be shared", ErrInvalidFlow, id, n.Type)
		}
	}
	if len(def.Nodes) == 0 {
		return nil
	}
	if err := def.Validate(); err != nil {
		return fmt.Errorf("%w: %v", ErrInvalidFlow, err)
	}
	return nil
}

// notShared refuses an operation that makes no sense for the shared nodes.
func notShared(flowID string) error {
	if flowID == SharedFlowID {
		return fmt.Errorf("%w: the shared config nodes always run and cannot be removed as a whole", ErrInvalidFlow)
	}
	return nil
}

// collectStrings adds every string in v (walking maps and slices) to out.
func collectStrings(v any, out map[string]bool) {
	switch x := v.(type) {
	case string:
		out[x] = true
	case map[string]any:
		for _, item := range x {
			collectStrings(item, out)
		}
	case []any:
		for _, item := range x {
			collectStrings(item, out)
		}
	case []string:
		for _, item := range x {
			out[item] = true
		}
	}
}

// sharedForLocked returns the shared nodes to run for def: as they run now,
// except that those def refers to, directly or through others, are as in the
// draft. refs are the IDs of the latter, among others.
func (e *FlowEngine) sharedForLocked(def *Flow) (next *Flow, refs map[string]bool) {
	draft := e.flows[SharedFlowID]
	next = e.active[SharedFlowID].def.Clone()
	todo := slices.Collect(maps.Keys(stateRefs(def, slices.Collect(maps.Values(e.collectSubflowsLocked(def.Nodes))))))
	done := map[string]bool{}
	for len(todo) > 0 {
		id := todo[len(todo)-1]
		todo = todo[:len(todo)-1]
		if done[id] {
			continue
		}
		done[id] = true
		n, ok := draft.Nodes[id]
		if _, own := def.Nodes[id]; own && ok {
			continue // def uses its own node of that ID
		}
		if !ok {
			delete(next.Nodes, id)
			continue
		}
		c := *n
		c.Config = cloneMap(n.Config)
		next.Nodes[id] = &c
		more := map[string]bool{}
		collectStrings(n.Config, more)
		todo = slices.AppendSeq(todo, maps.Keys(more))
	}
	return next, done
}

// prepareSharedForLocked prepares the shared nodes for a deploy of def. Those
// it refers to also restart if a parameter has another value by now.
func (e *FlowEngine) prepareSharedForLocked(def *Flow, cause deployCause) (*sharedDeploy, error) {
	next, refs := e.sharedForLocked(def)
	renew := e.outdatedSharedLocked()
	maps.DeleteFunc(renew, func(id string, _ bool) bool { return !refs[id] || def.Nodes[id] != nil })
	return e.prepareSharedLocked(next, renew, def.ID, cause)
}

// sharedDeploy is a prepared change of the running shared nodes, together
// with the nodes of other flows that use them. nil means there is nothing to
// do.
type sharedDeploy struct {
	e *FlowEngine
	// affected are the shared nodes that change, begin or end.
	affected map[string]bool
	except   string
	swap     *nodeSwap
	users    []*nodeSwap
	cause    deployCause
}

// prepareSharedLocked prepares running the shared nodes as in next. Those in
// renew restart even if they did not change. The flow except is about to be
// deployed itself. An error leaves everything as it is.
func (e *FlowEngine) prepareSharedLocked(next *Flow, renew map[string]bool, except string, cause deployCause) (*sharedDeploy, error) {
	fr := e.active[SharedFlowID]
	renew = e.heatSharedLocked(next, renew)
	g, err := plan(next, nil)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidFlow, err)
	}
	running := fr.nodes()
	changed := changedNodes(fr.def, next, g.nodes, running, renew)
	affected := maps.Clone(changed)
	for id := range running {
		if n, ok := next.Nodes[id]; !ok || n.Disabled {
			affected[id] = true
		}
	}
	if len(affected) == 0 {
		fr.def = next // a change that running nodes do not see
		fr.name.Store(&next.Name)
		if draft := e.flows[SharedFlowID]; draft.UpdatedAt.After(draft.DeployedAt) {
			e.sharedRunsLocked()
		}
		e.recordSharedLocked(cause)
		return nil, nil
	}
	sd := &sharedDeploy{e: e, affected: affected, except: except, cause: cause}
	if sd.swap, err = fr.prepareSwap(next, g, changed); err != nil {
		return nil, fmt.Errorf("shared config node: %w", err)
	}
	for id, other := range e.active {
		if id == SharedFlowID || id == except {
			continue
		}
		sw, err := other.prepareRestart(other.dependents(affected))
		if err != nil {
			sd.abandon()
			return nil, fmt.Errorf("flow %s uses the changed config node: %w", id, err)
		}
		if sw != nil {
			sd.users = append(sd.users, sw)
		}
	}
	return sd, nil
}

func (sd *sharedDeploy) abandon() {
	if sd == nil {
		return
	}
	sd.swap.abandon()
	for _, sw := range sd.users {
		sw.abandon()
	}
}

// apply makes the change. Nodes that use a shared one end before it does and
// start after its successor; the flow being deployed has to keep to that, too.
func (sd *sharedDeploy) apply() {
	if sd == nil {
		return
	}
	timeout := sd.e.stopTimeout()
	eachSwap(sd.users, func(sw *nodeSwap) { sw.retire(timeout) })
	sd.swap.retire(timeout)
	sd.swap.install()
	eachSwap(sd.users, (*nodeSwap).install)
	sd.e.sharedRunsLocked()
	sd.e.recordSharedLocked(sd.cause)
	sd.e.renewOutdatedLocked(sd.except)
}

// renewOutdatedLocked restarts nodes that hold a replaced shared node: one
// that was just starting may have found it in between.
func (e *FlowEngine) renewOutdatedLocked(except string) {
	timeout := e.stopTimeout()
	for range 3 {
		var late []*nodeSwap
		for id, fr := range e.active {
			if id == SharedFlowID || id == except {
				continue
			}
			if sw, err := fr.prepareRestart(fr.outdated()); err == nil && sw != nil {
				late = append(late, sw)
			}
		}
		if len(late) == 0 {
			return
		}
		eachSwap(late, func(sw *nodeSwap) { sw.retire(timeout); sw.install() })
	}
}

// eachSwap calls do for every swap at once: each belongs to another flow.
func eachSwap(swaps []*nodeSwap, do func(*nodeSwap)) {
	var wg sync.WaitGroup
	for _, sw := range swaps {
		wg.Add(1)
		go func() {
			defer wg.Done()
			do(sw)
		}()
	}
	wg.Wait()
}

// recordSharedLocked keeps what the shared nodes run with. It comes after
// sharedRunsLocked, so that the kept state is never older than the draft.
func (e *FlowEngine) recordSharedLocked(cause deployCause) {
	if cause.kind == "" {
		return
	}
	e.recordLocked(e.active[SharedFlowID], time.Now().UTC(), cause)
}

// sharedRunsLocked marks the draft as deployed if it is what runs.
func (e *FlowEngine) sharedRunsLocked() {
	def, fr := e.flows[SharedFlowID], e.active[SharedFlowID]
	if len(e.changedSharedLocked()) > 0 {
		return
	}
	def.DeployedAt = time.Now().UTC()
	fr.def.DeployedAt = def.DeployedAt
	if len(def.Nodes) > 0 || !def.CreatedAt.Equal(def.UpdatedAt) {
		e.persistLocked(def)
	}
	e.publishFlowStatus(def, "")
}

// changedSharedLocked returns the shared nodes whose draft is not what runs.
func (e *FlowEngine) changedSharedLocked() map[string]bool {
	draft, running := e.flows[SharedFlowID].Nodes, e.active[SharedFlowID].def.Nodes
	out := map[string]bool{}
	for id, n := range draft {
		if r, ok := running[id]; !ok || !sameNode(r, n) {
			out[id] = true
		}
	}
	for id := range running {
		if _, ok := draft[id]; !ok {
			out[id] = true
		}
	}
	return out
}

// ShareNode moves a config node of a flow to the shared ones, together with
// the config nodes of the flow it refers to. It keeps its ID, so whatever
// uses it goes on doing so; nothing that runs changes before a deploy. If the
// same node is shared already, the one in the flow just goes. It returns the
// masked definitions of the flow and of the shared nodes.
func (e *FlowEngine) ShareNode(flowID, nodeID string) (flow, shared *Flow, err error) {
	if err := notShared(flowID); err != nil {
		return nil, nil, err
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	def, ok := e.flows[flowID]
	if !ok {
		return nil, nil, fmt.Errorf("%w: %s", ErrFlowNotFound, flowID)
	}
	if def.Nodes[nodeID] == nil {
		return nil, nil, fmt.Errorf("%w: %s", ErrNodeNotFound, nodeID)
	}
	from, to := def.Clone(), e.flows[SharedFlowID].Clone()
	for todo := []string{nodeID}; len(todo) > 0; {
		id := todo[len(todo)-1]
		todo = todo[:len(todo)-1]
		n := from.Nodes[id]
		if n == nil {
			continue
		}
		if meta, err := e.registry.GetMetadata(n.Type); err != nil || meta.Category != ConfigCategory {
			if id != nodeID {
				continue // an "mqtt in" named like a config value
			}
			return nil, nil, fmt.Errorf("%w: node %s (%s) is no config node and cannot be shared", ErrInvalidFlow, id, n.Type)
		}
		if there := to.Nodes[id]; there == nil {
			to.Nodes[id] = n
		} else if !sameNode(there, n) {
			return nil, nil, fmt.Errorf("%w: %s", ErrNodeExists, id)
		}
		if err := from.RemoveNode(id); err != nil {
			return nil, nil, err
		}
		refs := map[string]bool{}
		collectStrings(n.Config, refs)
		todo = slices.AppendSeq(todo, maps.Keys(refs))
	}
	// First where they go: a failure in between leaves a copy, not a gap.
	if err := e.replaceLocked(to); err != nil {
		return nil, nil, err
	}
	if err := e.replaceLocked(from); err != nil {
		return nil, nil, err
	}
	return e.maskedClone(from), e.maskedClone(to), nil
}

// UnshareNode moves a shared config node into a flow, if nothing else uses
// it. What it refers to itself stays shared.
func (e *FlowEngine) UnshareNode(flowID, nodeID string) (flow, shared *Flow, err error) {
	if err := notShared(flowID); err != nil {
		return nil, nil, err
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	def, ok := e.flows[flowID]
	if !ok {
		return nil, nil, fmt.Errorf("%w: %s", ErrFlowNotFound, flowID)
	}
	to, from := def.Clone(), e.flows[SharedFlowID].Clone()
	n := from.Nodes[nodeID]
	if n == nil {
		return nil, nil, fmt.Errorf("%w: %s", ErrNodeNotFound, nodeID)
	}
	if to.Nodes[nodeID] != nil {
		return nil, nil, fmt.Errorf("%w: %s", ErrNodeExists, nodeID)
	}
	for _, use := range e.sharedUsesLocked(nodeID) {
		if use.Subflow || use.ID != flowID {
			return nil, nil, fmt.Errorf("%w: %s", ErrNodeInUse, nodeID)
		}
	}
	for id, fr := range e.active {
		if id != flowID && id != SharedFlowID && len(fr.dependents(map[string]bool{nodeID: true})) > 0 {
			return nil, nil, fmt.Errorf("%w: %s (flow %s runs with it)", ErrNodeInUse, nodeID, id)
		}
	}
	to.Nodes[nodeID] = n
	if err := from.RemoveNode(nodeID); err != nil {
		return nil, nil, err
	}
	if err := e.replaceLocked(to); err != nil {
		return nil, nil, err
	}
	if err := e.replaceLocked(from); err != nil {
		return nil, nil, err
	}
	return e.maskedClone(to), e.maskedClone(from), nil
}

// replaceLocked stores def as the new draft of its flow.
func (e *FlowEngine) replaceLocked(def *Flow) error {
	def.UpdatedAt = time.Now().UTC()
	if err := e.persistLocked(def); err != nil {
		return err
	}
	e.flows[def.ID] = def
	return nil
}

func sameNode(a, b *Node) bool {
	return a.Type == b.Type && a.Name == b.Name && a.Disabled == b.Disabled && reflect.DeepEqual(a.Config, b.Config)
}

// SharedUsedBy returns the shared config nodes that these nodes refer to,
// directly or through others, without secrets (exports). subflows are those
// the nodes place.
func (e *FlowEngine) SharedUsedBy(def *Flow, subflows []*Subflow) []*Node {
	e.mu.RLock()
	defer e.mu.RUnlock()
	out := usedShared(def, subflows, e.flows[SharedFlowID].Nodes)
	for _, n := range out {
		e.stripNodes(map[string]*Node{n.ID: n})
	}
	return out
}

// sharedUse are the nodes of one container that refer to a shared node.
type sharedUse struct {
	Container
	ids []string
}

// sharedUsesLocked finds the nodes that refer to a shared node, in the order
// of eachContainerLocked. A container with a node of the same ID uses that.
func (e *FlowEngine) sharedUsesLocked(id string) []sharedUse {
	var out []sharedUse
	target := map[string]bool{id: true}
	e.eachContainerLocked(func(c Container, nodes []*Node) bool {
		use := sharedUse{Container: c}
		for _, n := range nodes {
			if n.ID == id && !c.Shared() {
				return true
			}
			if n.ID != id && refersTo(n.Config, target) {
				use.ids = append(use.ids, n.ID)
			}
		}
		if len(use.ids) > 0 {
			out = append(out, use)
		}
		return true
	})
	return out
}

// deploySharedLocked runs the shared nodes as they are in the draft.
func (e *FlowEngine) deploySharedLocked(all bool, cause deployCause) error {
	def := e.flows[SharedFlowID]
	if err := e.checkShared(def); err != nil {
		return err
	}
	renew := e.outdatedSharedLocked()
	if all {
		for id := range def.Nodes {
			renew[id] = true
		}
	}
	sd, err := e.prepareSharedLocked(def.Clone(), renew, "", cause)
	if err != nil {
		return err
	}
	sd.apply()
	return nil
}

// startSharedLocked runs the stored shared nodes when the server starts, as
// they ran before it stopped if their draft has edits since. One
// that cannot be created must not keep the others, and so the flows, from
// running: it is left out and reported.
func (e *FlowEngine) startSharedLocked() {
	next := e.flows[SharedFlowID].Clone()
	if state := e.keptLocked(next); state != nil {
		next = state.Flow
	}
	complete := true
	for {
		sd, err := e.prepareSharedLocked(next, nil, "", deployCause{})
		if err == nil {
			sd.apply()
			if complete { // otherwise the next start tries the others again
				e.recordSharedLocked(deployCause{kind: KindStart})
			}
			return
		}
		var failed *initError
		if !errors.As(err, &failed) || next.Nodes[failed.node] == nil {
			slog.Error("the shared config nodes do not run", "err", err)
			return
		}
		n := next.Nodes[failed.node]
		delete(next.Nodes, failed.node)
		complete = false
		slog.Error("a shared config node does not run", "node", n.ID, "type", n.Type, "err", failed.err)
		e.recordDebug(DebugEvent{FlowID: SharedFlowID, NodeID: n.ID, NodeName: n.Name, NodeType: n.Type, Level: DebugLevelError, Payload: failed.Error()})
	}
}

// lookup is a config node that a node asked for (NodeRuntime.GetNode): the
// full ID of one in its flow, or the ID of a shared one.
type lookup struct {
	shared bool
	id     string
}

// getNode finds a config node for inst: in its scope, in the enclosing ones,
// then among the shared nodes. It remembers the answer, because inst may keep
// using the node it got.
func (inst *nodeInstance) getNode(nodeID string) (registry.Node, bool) {
	for s := inst.sc; s != nil; s = s.parent {
		if target, ok := inst.fr.nodes()[s.prefix+nodeID]; ok {
			inst.remember(lookup{id: target.id}, target)
			return target.node, true
		}
	}
	if inst.fr.id == SharedFlowID {
		return nil, false
	}
	var target *nodeInstance
	if shared := inst.fr.engine.route(SharedFlowID); shared != nil {
		target = shared.nodes()[nodeID]
	}
	inst.remember(lookup{shared: true, id: nodeID}, target)
	if target == nil {
		return nil, false
	}
	return target.node, true
}

func (inst *nodeInstance) remember(key lookup, target *nodeInstance) {
	if got, ok := inst.lookups.Load(key); !ok || got != target {
		inst.lookups.Store(key, target)
	}
}

// dependents returns the running nodes that use one of the shared nodes,
// directly or through another node: those that asked for it, and those whose
// config names it, because they may be just about to.
func (fr *flowRuntime) dependents(shared map[string]bool) map[string]bool {
	nodes, named, out := fr.nodes(), map[string]bool{}, map[string]bool{}
	for id := range shared {
		if nodes[id] == nil { // otherwise the flow's own node hides it
			named[id] = true
		}
	}
	for grew := len(named) > 0; grew; {
		grew = false
		for id, inst := range nodes {
			if !out[id] && refersTo(inst.config, named) {
				out[id], named[inst.local], grew = true, true, true
			}
		}
	}
	return fr.askedFor(out, func(key lookup, _ *nodeInstance) bool { return key.shared && shared[key.id] })
}

// outdated returns the running nodes that hold a shared node which has been
// replaced since, and those that hold one of them.
func (fr *flowRuntime) outdated() map[string]bool {
	shared := fr.engine.active[SharedFlowID].nodes()
	return fr.askedFor(map[string]bool{}, func(key lookup, got *nodeInstance) bool { return key.shared && got != shared[key.id] })
}

// askedFor adds to out the nodes with a lookup that matches, and those that
// asked for one in out.
func (fr *flowRuntime) askedFor(out map[string]bool, match func(lookup, *nodeInstance) bool) map[string]bool {
	nodes := fr.nodes()
	for grew := true; grew; {
		grew = false
		for id, inst := range nodes {
			if out[id] {
				continue
			}
			inst.lookups.Range(func(k, v any) bool {
				key := k.(lookup)
				if match(key, v.(*nodeInstance)) || !key.shared && out[key.id] {
					out[id], grew = true, true
					return false
				}
				return true
			})
		}
	}
	return out
}

// prepareRestart prepares new instances of some nodes as they were deployed.
// It returns nil if there are none.
func (fr *flowRuntime) prepareRestart(nodes map[string]bool) (*nodeSwap, error) {
	if len(nodes) == 0 {
		return nil, nil
	}
	g, err := fr.engine.plan(fr.def, fr.subflows)
	if err != nil {
		return nil, err
	}
	return fr.prepareSwap(fr.def, g, nodes)
}
