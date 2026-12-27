package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/GrimbiXcode/Go-RED/internal/audit"
	"github.com/GrimbiXcode/Go-RED/internal/engine"
	"github.com/GrimbiXcode/Go-RED/internal/fleet"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/health"
)

// rolloutFile has the last rollout of the hub, in the data directory.
const rolloutFile = ".rollout.json"

// rolloutSettle is how long something may be wrong after new flows started:
// connections come up one after the other.
var rolloutSettle = 30 * time.Second

// rolloutRecord is what this server notes about a rollout, to undo it.
type rolloutRecord struct {
	// Hashes identify the parts as rollouts installed them. Others were
	// changed here.
	Hashes map[string]string `json:"hashes"`
	// Before are those of the rollouts before this one.
	Before map[string]string `json:"before,omitempty"`
	Flows  []flowBefore      `json:"flows"`
	// New are the subflows and shared config nodes that were not there.
	New []string `json:"new,omitempty"`
	// Faults are those that were there before.
	Faults []string `json:"faults,omitempty"`
}

// flowBefore is what a flow was before a rollout. Running and Draft are kept
// states (internal/deploys).
type flowBefore struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Existed bool   `json:"existed"`
	Ran     bool   `json:"ran"`
	Running int64  `json:"running,omitempty"`
	Draft   int64  `json:"draft,omitempty"`
	Hash    string `json:"hash,omitempty"`
}

// installer runs on this server what its hub rolls out.
type installer struct{ s *server }

var _ fleet.Installer = installer{}

func byHub(o fleet.Offer) string {
	if o.By == "" {
		return "hub"
	}
	return o.By + " (hub)"
}

func faultKey(f fleet.Fault) string { return f.Flow + "\n" + f.Node + "\n" + f.Topic }

// Prepare implements fleet.Installer.
func (x installer) Prepare(o fleet.Offer, content, last json.RawMessage) (json.RawMessage, error) {
	s := x.s
	if s.deploys == nil {
		return nil, errors.New("this server does not keep what it deployed, so nothing could be undone")
	}
	items, err := readRollout(content)
	if err != nil {
		return nil, &fleet.Refusal{Reason: fleet.ReasonContent, Text: err.Error()}
	}
	if missing := s.missingTypes(items); missing != "" {
		return nil, &fleet.Refusal{Reason: fleet.ReasonMissing, Text: missing}
	}
	record := rolloutRecord{Hashes: map[string]string{}, Before: map[string]string{}}
	if len(last) > 0 {
		var before rolloutRecord
		if err := json.Unmarshal(last, &before); err != nil {
			slog.Warn("the record of the last rollout cannot be read", "err", err)
		}
		maps.Copy(record.Before, before.Hashes)
	}
	maps.Copy(record.Hashes, record.Before)
	s.projectMu.Lock()
	defer s.projectMu.Unlock()
	local := s.localItems()
	var changed []string
	for _, path := range items.paths() {
		now, err := local.hash(path)
		if err != nil {
			return nil, err
		}
		next, err := items.hash(path)
		if err != nil {
			return nil, err
		}
		folder, _ := splitProjectPath(path)
		if now == "" {
			if folder != projectFlows {
				record.New = append(record.New, path)
			}
		} else if now != next && now != record.Before[path] {
			changed = append(changed, local.names(path))
		}
	}
	if len(changed) > 0 && !o.Overwrite {
		return nil, &fleet.Refusal{Reason: fleet.ReasonChanged, Text: strings.Join(changed, ", ")}
	}
	for _, id := range slices.Sorted(maps.Keys(items.flows)) {
		before := flowBefore{ID: id, Name: items.flows[id].Name}
		if local.flows[id] != nil {
			if err := x.keep(&before, local, byHub(o)); err != nil {
				return nil, err
			}
		}
		record.Flows = append(record.Flows, before)
	}
	for _, f := range s.fleetStatus().Faults {
		record.Faults = append(record.Faults, faultKey(f))
	}
	return json.Marshal(record)
}

// keep notes what a flow is and what it runs.
func (x installer) keep(b *flowBefore, local rolloutItems, by string) error {
	state, err := x.s.engine.DraftState(b.ID)
	if err != nil {
		return err
	}
	b.Existed, b.Ran = true, x.s.engine.IsDeployed(b.ID)
	if b.Hash, err = local.hash(partPath(projectFlows, b.ID)); err != nil {
		return err
	}
	if b.Ran {
		if _, b.Running, err = x.s.deploys.List(b.ID); err != nil {
			return err
		}
		if b.Running == 0 {
			return fmt.Errorf("what the flow %s runs is not kept", b.Name)
		}
	}
	b.Draft, err = x.s.deploys.Keep(engine.DeployEntry{FlowID: b.ID, At: time.Now().UTC(), By: by, Kind: engine.KindDraft}, state)
	return err
}

// dependencyKeys asks a rollback to bring everything a state uses.
func dependencyKeys(state engine.DeployState) []string {
	var keys []string
	for _, sf := range state.Subflows {
		keys = append(keys, engine.Dependency{Subflow: true, ID: sf.ID}.Key())
	}
	for _, n := range state.Shared {
		keys = append(keys, engine.Dependency{ID: n.ID}.Key())
	}
	return keys
}

func (x installer) told(flowID string) {
	x.s.notify.FlowChanged(flowID)
	x.s.notify.FlowChanged(engine.SharedFlowID)
	x.s.notify.SubflowsChanged()
}

// Install implements fleet.Installer.
func (x installer) Install(o fleet.Offer, content, raw json.RawMessage) (json.RawMessage, error) {
	var record rolloutRecord
	if err := json.Unmarshal(raw, &record); err != nil {
		return nil, err
	}
	items, err := readRollout(content)
	if err != nil {
		return nil, err
	}
	s := x.s
	s.projectMu.Lock()
	defer s.projectMu.Unlock()
	local := s.localItems()
	for _, id := range slices.Sorted(maps.Keys(items.flows)) {
		state := engine.NewDeployState(items.flows[id], items.subflows, items.shared)
		if err := x.keepSecrets(state); err != nil {
			return nil, err
		}
		if local.flows[id] == nil {
			flow := engine.NewFlow(id, state.Flow.Name)
			for _, f := range local.flows {
				flow.Order = max(flow.Order, f.Order+1)
			}
			if err := s.engine.AddFlow(flow); err != nil {
				return nil, err
			}
			local.flows[id] = flow
		}
		if err := s.engine.RollBack(id, state, engine.RollbackOptions{Mode: engine.DeployFull, By: byHub(o), Kind: engine.KindRollout, Restore: dependencyKeys(state)}); err != nil {
			return nil, fmt.Errorf("%s: %w", state.Flow.Name, err)
		}
		x.told(id)
	}
	now := s.localItems()
	for _, path := range items.paths() {
		if record.Hashes[path], err = now.hash(path); err != nil {
			return nil, err
		}
	}
	return json.Marshal(record)
}

// keepSecrets makes the nodes of state keep the secrets they have here.
func (x installer) keepSecrets(state engine.DeployState) error {
	e := x.s.engine
	if f, err := e.GetFlow(state.Flow.ID); err == nil {
		e.KeepSecrets(f.Nodes, state.Flow.Nodes)
	} else if !errors.Is(err, engine.ErrFlowNotFound) {
		return err
	}
	for _, sf := range state.Subflows {
		if now, err := e.GetSubflow(sf.ID); err == nil {
			e.KeepSecrets(now.Nodes, sf.Nodes)
		} else if !errors.Is(err, engine.ErrSubflowNotFound) {
			return err
		}
	}
	shared, err := e.GetFlow(engine.SharedFlowID)
	if err != nil {
		return err
	}
	for _, n := range state.Shared {
		e.KeepSecrets(shared.Nodes, map[string]*engine.Node{n.ID: n})
	}
	return nil
}

// Trouble implements fleet.Installer.
func (x installer) Trouble(o fleet.Offer, raw json.RawMessage) string {
	var record rolloutRecord
	if err := json.Unmarshal(raw, &record); err != nil {
		return err.Error()
	}
	running := map[string]engine.FlowStatus{}
	for _, f := range x.s.engine.FlowStates() {
		running[f.ID] = f.Status
	}
	errorCount := uint64(0)
	for _, f := range record.Flows {
		if running[f.ID] != engine.FlowStatusActive {
			return "the flow " + f.Name + " does not run"
		}
		for _, m := range x.s.engine.GetMetrics(f.ID) {
			errorCount += m.Errors
		}
	}
	if o.MaxErrors >= 0 && errorCount > uint64(o.MaxErrors) {
		return fmt.Sprintf("errors of the nodes: %d, allowed: %d", errorCount, o.MaxErrors)
	}
	settle := min(rolloutSettle, time.Duration(o.Seconds)*time.Second/4)
	for _, r := range health.Reports() {
		for _, f := range r.Faults {
			fault := fleet.Fault{Flow: r.FlowID, Node: healthName(r), Topic: f.Topic}
			if time.Since(f.Since) >= settle && !slices.Contains(record.Faults, faultKey(fault)) {
				return strings.TrimSuffix(fault.Node+" "+fault.Topic, " ") + ": " + f.Text
			}
		}
	}
	return ""
}

// Undo implements fleet.Installer.
func (x installer) Undo(o fleet.Offer, raw json.RawMessage) (json.RawMessage, error) {
	var record rolloutRecord
	if err := json.Unmarshal(raw, &record); err != nil {
		return nil, err
	}
	s := x.s
	s.projectMu.Lock()
	defer s.projectMu.Unlock()
	var errs []error
	for _, f := range slices.Backward(record.Flows) {
		if err := x.undoFlow(f, byHub(o)); err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", f.Name, err))
		}
	}
	if len(errs) > 0 {
		return nil, errors.Join(errs...)
	}
	after := rolloutRecord{Hashes: maps.Clone(record.Before)}
	if after.Hashes == nil {
		after.Hashes = map[string]string{}
	}
	for _, path := range record.New {
		folder, id := splitProjectPath(path)
		if folder == projectSubflows && s.engine.DeleteSubflow(id) == nil {
			continue
		}
		if h, ok := record.Hashes[path]; ok {
			after.Hashes[path] = h // it stays, unused, and still is from the hub
		}
	}
	s.notify.SubflowsChanged()
	return json.Marshal(after)
}

func (x installer) undoFlow(f flowBefore, by string) error {
	e := x.s.engine
	if !f.Existed {
		err := e.DeleteFlow(f.ID)
		if errors.Is(err, engine.ErrFlowNotFound) {
			return nil
		}
		if err == nil {
			x.s.notify.FlowDeleted(f.ID)
		}
		return err
	}
	now, err := x.s.localItems().hash(partPath(projectFlows, f.ID))
	if err != nil {
		return err
	}
	_, running, err := x.s.deploys.List(f.ID)
	if err != nil {
		return err
	}
	if now == f.Hash && e.IsDeployed(f.ID) == f.Ran && (!f.Ran || running == f.Running) {
		return nil // Install did not get to it
	}
	back := func(id int64, draft bool) error {
		_, state, err := x.s.deploys.Get(f.ID, id)
		if err != nil {
			return err
		}
		if err := x.keepSecrets(*state); err != nil { // one may be new since then
			return err
		}
		return e.RollBack(f.ID, *state, engine.RollbackOptions{Mode: engine.DeployFull, By: by, From: id, Restore: dependencyKeys(*state), DraftOnly: draft})
	}
	if now == "" {
		flow := engine.NewFlow(f.ID, f.Name) // somebody deleted it in the meantime
		if err := e.AddFlow(flow); err != nil {
			return err
		}
	}
	if f.Ran {
		err = back(f.Running, false)
	} else {
		err = e.Undeploy(f.ID)
	}
	if err == nil && f.Draft != f.Running {
		err = back(f.Draft, true)
	}
	x.told(f.ID)
	return err
}

// interruptedFlows are those that should not start: this server ended during
// their trial, and they are put back in a moment.
func interruptedFlows(dir string) []string {
	raw := fleet.Interrupted(filepath.Join(dir, rolloutFile))
	var record rolloutRecord
	if raw == nil || json.Unmarshal(raw, &record) != nil {
		return nil
	}
	ids := make([]string, len(record.Flows))
	for i, f := range record.Flows {
		ids[i] = f.ID
	}
	slog.Warn("this server ended while flows of its hub were on trial; they are put back", "flows", ids)
	return ids
}

// auditRollout makes an entry of how a rollout of the hub goes.
func (s *server) auditRollout(o fleet.Offer, state fleet.RolloutState) {
	if state.State == fleet.OnLoading {
		return
	}
	result := audit.OK
	if state.State != fleet.OnTrial && state.State != fleet.OnDone {
		result = audit.Failed
	}
	details := map[string]any{"state": state.State, "by": byHub(o)}
	if state.Reason != "" {
		details["reason"] = state.Reason
	}
	if state.Text != "" {
		details["text"] = state.Text
	}
	s.audit.Add(audit.Entry{Via: audit.ViaServer, Action: "fleet.receive", Target: state.ID, Result: result, Details: details})
}
