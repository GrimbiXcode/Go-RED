package engine

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log/slog"
	"maps"
	"slices"
	"sync"
	"time"
)

// A passive engine is the reserve of another server that runs the same flows
// (internal/fleet, duty.go). It does everything an active one does, also
// deploying and checking the settings of the nodes, but no node starts: there
// are no connections, no timers and no messages. What it would run waits in
// e.active, so that it can start at any time.
//
// Flows with FlowConfig.RunOnReserve are the exception, here called hot: they
// run all the time, and so do the shared config nodes they use. Their contexts
// do not descend from the one that Fence ends. A "leader gate" node (leads)
// keeps them from acting while another server is active.

// ErrPassive means that nothing can be sent because this server is passive.
var ErrPassive = errors.New("this server is the reserve: its flows do not run now")

// running is the context of all flows. Unlike everything else about them it
// can be ended without e.mu, which a deploy may hold for a while.
type running struct {
	mu     sync.Mutex
	ctx    context.Context
	cancel context.CancelFunc
}

func (r *running) renew(parent context.Context) {
	ctx, cancel := context.WithCancel(parent)
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.cancel != nil {
		r.cancel()
	}
	r.ctx, r.cancel = ctx, cancel
}

func (r *running) context() context.Context {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.ctx
}

// Fence ends the work of all nodes at once and without waiting for them, also
// during a deploy. SetPassive has to follow.
func (e *FlowEngine) Fence() {
	e.running.mu.Lock()
	defer e.running.mu.Unlock()
	e.running.cancel()
}

// Passive reports whether the flows are kept from running.
func (e *FlowEngine) Passive() bool { return e.passive.Load() }

// leads reports whether this server may act now. Nodes ask it for every
// message, so it takes no lock that a deploy holds.
func (e *FlowEngine) leads() bool {
	return !e.passive.Load() && e.running.context().Err() == nil && (e.config.Leads == nil || e.config.Leads())
}

// SetPassive stops all flows, or starts those that are deployed, as they
// were deployed. still, if not nil, is asked before each start; when it says
// no the rest stays as it is, and the caller has to make the engine passive
// again.
func (e *FlowEngine) SetPassive(passive bool, still func() bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.ctx.Err() != nil || passive == e.passive.Load() && e.running.context().Err() == nil {
		return
	}
	e.passive.Store(passive)
	if passive {
		e.pauseLocked()
	} else {
		e.resumeAllLocked(still)
	}
	for _, def := range e.flows {
		e.publishFlowStatus(def, "")
	}
}

// othersLocked are the runtimes that stop with the activity of the server.
func (e *FlowEngine) othersLocked() []*flowRuntime {
	var out []*flowRuntime
	for id, fr := range e.active {
		if id != SharedFlowID && !fr.hot {
			out = append(out, fr)
		}
	}
	return out
}

func (e *FlowEngine) pauseLocked() {
	others := e.othersLocked()
	for _, fr := range others {
		delete(e.active, fr.id)
	}
	e.publishRoutesLocked()
	var wg sync.WaitGroup
	for _, fr := range others { // all at once: somebody waits to take over
		wg.Go(func() { fr.stop(e.stopTimeout()) })
	}
	wg.Wait()
	e.running.renew(e.ctx)
	e.renewColdLocked() // last: the others use them
	e.flushContexts()

	for _, fr := range others {
		e.prepareLocked(fr)
	}
	slog.Info("flows stopped, this server is the reserve", "flows", len(others), "running", len(e.active)-len(others)-1)
}

// renewColdLocked replaces the shared nodes that no hot flow uses by new ones,
// which start unless the engine is passive.
func (e *FlowEngine) renewColdLocked() {
	fr := e.active[SharedFlowID]
	e.hotShared = e.hotSharedLocked(fr.def)
	cold := map[string]bool{}
	for id := range fr.nodes() {
		if !e.hotShared[id] {
			cold[id] = true
		}
	}
	sw, err := fr.prepareRestart(cold)
	switch {
	case err != nil:
		// They ran with these settings, so a file or a variable is gone.
		slog.Error("the shared config nodes cannot be prepared again", "err", err)
		old := maps.Clone(fr.nodes())
		maps.DeleteFunc(old, func(id string, _ *nodeInstance) bool { return !cold[id] })
		if e.passive.Load() {
			for _, inst := range old {
				fr.retire(inst, e.stopTimeout())
			}
		} else {
			fr.startNodes(old)
		}
	case sw != nil:
		sw.retire(e.stopTimeout())
		sw.install()
	}
}

// hotSharedLocked returns the nodes of shared that hot flows use, directly or
// through others.
func (e *FlowEngine) hotSharedLocked(shared *Flow) map[string]bool {
	hot := map[string]bool{}
	add := func(refs map[string]bool, own *Flow) {
		todo := slices.Collect(maps.Keys(refs))
		for len(todo) > 0 {
			id := todo[len(todo)-1]
			todo = todo[:len(todo)-1]
			n := shared.Nodes[id]
			if n == nil || hot[id] || own.Nodes[id] != nil {
				continue
			}
			hot[id] = true
			more := map[string]bool{}
			collectStrings(n.Config, more)
			todo = slices.AppendSeq(todo, maps.Keys(more))
		}
	}
	for id, fr := range e.active {
		if id != SharedFlowID && fr.hot {
			add(stateRefs(fr.def, slices.Collect(maps.Values(fr.subflows))), fr.def)
		}
	}
	for _, def := range e.loading {
		add(stateRefs(def, slices.Collect(maps.Values(e.collectSubflowsLocked(def.Nodes)))), def)
	}
	return hot
}

// heatSharedLocked notes which nodes of next hot flows use, and adds to renew
// those among them that run as cold ones.
func (e *FlowEngine) heatSharedLocked(next *Flow, renew map[string]bool) map[string]bool {
	e.hotShared = e.hotSharedLocked(next)
	out := maps.Clone(renew)
	for id, inst := range e.active[SharedFlowID].nodes() {
		if e.hotShared[id] && !inst.hot {
			if out == nil {
				out = map[string]bool{}
			}
			out[id] = true
		}
	}
	return out
}

// warmSharedLocked makes the shared nodes hot that fr, which is about to
// start, needs.
func (e *FlowEngine) warmSharedLocked(fr *flowRuntime) {
	if !fr.hot {
		return
	}
	shared := e.active[SharedFlowID]
	if len(e.heatSharedLocked(shared.def, nil)) == 0 {
		return
	}
	sd, err := e.prepareSharedLocked(shared.def.Clone(), nil, fr.id, deployCause{})
	if err != nil {
		slog.Error("shared config nodes do not run on the reserve", "flow", fr.id, "err", err)
		return
	}
	sd.apply()
}

// prepareLocked makes a runtime like was that has not started.
func (e *FlowEngine) prepareLocked(was *flowRuntime) {
	e.clearNodeStatus(was.id)
	fr, node, err := e.newFlowRuntime(was.def.Clone(), was.subflows)
	if err != nil {
		// It ran with these settings, so a file or a variable is gone. The
		// flow is tried again when it is to run.
		slog.Error("a flow cannot be prepared", "flow", was.id, "node", node, "err", err)
		return
	}
	e.active[was.id] = fr
}

func (e *FlowEngine) resumeAllLocked(still func() bool) {
	started := time.Now()
	if e.running.context().Err() != nil {
		e.running.renew(e.ctx)
	}
	e.renewColdLocked()
	ids := slices.SortedFunc(maps.Keys(e.flows), func(a, b string) int { return e.flows[a].Order - e.flows[b].Order })
	count := 0
	for _, id := range ids {
		def := e.flows[id]
		if id == SharedFlowID {
			continue
		}
		if still != nil && !still() {
			slog.Warn("the start of the flows was broken off")
			return
		}
		if fr := e.active[id]; fr != nil && fr.started {
			continue // a hot one
		} else if fr != nil {
			e.restartPreparedLocked(fr)
		} else if def.Status != FlowStatusActive {
			continue
		} else if err := e.startLocked(def); err != nil {
			slog.Error("a flow does not start", "flow", id, "err", err)
			continue
		}
		count++
	}
	slog.Info("flows started, this server is active", "flows", count, "took", time.Since(started).Round(time.Millisecond))
}

// restartPreparedLocked starts what a passive engine kept, with the secrets
// and parameters there are now, or if that fails with those of before.
func (e *FlowEngine) restartPreparedLocked(was *flowRuntime) {
	fr, node, err := e.newFlowRuntime(was.def.Clone(), was.subflows)
	if err != nil {
		slog.Error("a flow starts with the settings from when it was prepared", "flow", was.id, "node", node, "err", err)
		fr = was
	} else {
		was.stop(e.stopTimeout()) // nothing of it runs
	}
	e.runLocked(fr)
}

// fingerprint identifies what a flow runs: def with the shared config nodes
// of shared it uses.
type fingerprint struct {
	def, shared *Flow
	hash        string
}

// Fingerprints identify what the deployed flows run, with the subflows and
// shared config nodes they use, without secrets, so that two servers can be
// compared.
func (e *FlowEngine) Fingerprints() map[string]string {
	e.mu.RLock()
	defer e.mu.RUnlock()
	out := make(map[string]string, len(e.active))
	shared := e.active[SharedFlowID].def
	for id, fr := range e.active {
		if id == SharedFlowID {
			continue
		}
		p := fr.print.Load()
		if p == nil || p.def != fr.def || p.shared != shared {
			p = &fingerprint{def: fr.def, shared: shared, hash: e.hashState(e.stateLocked(fr.def, fr.subflows, shared.Nodes))}
			fr.print.Store(p)
		}
		out[id] = p.hash
	}
	return out
}

// hashState changes state, a copy.
func (e *FlowEngine) hashState(state DeployState) string {
	f := state.Flow
	e.stripNodes(f.Nodes)
	f.Status, f.Order = "", 0
	f.CreatedAt, f.UpdatedAt, f.DeployedAt = time.Time{}, time.Time{}, time.Time{}
	for _, sf := range state.Subflows {
		e.stripNodes(sf.Nodes)
		sf.CreatedAt, sf.UpdatedAt = time.Time{}, time.Time{}
	}
	for _, n := range state.Shared {
		e.stripNodes(map[string]*Node{n.ID: n})
	}
	data, err := json.Marshal(state)
	if err != nil {
		slog.Error("a flow has no fingerprint", "flow", f.ID, "err", err)
		return ""
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:8])
}
