package main

import (
	"errors"
	"log/slog"
	"net/http"
	"strconv"

	"github.com/GrimbiXcode/Go-RED/internal/deploys"
	"github.com/GrimbiXcode/Go-RED/internal/dto"
	"github.com/GrimbiXcode/Go-RED/internal/engine"
	"github.com/GrimbiXcode/Go-RED/internal/history"
)

// deployedBy names the user of r for the kept state of a deploy.
func deployedBy(r *http.Request) engine.DeployOption { return engine.DeployedBy(who(r).User) }

// keptDeploys answers the request itself if there is nothing to go back to.
func (s *server) keptDeploys(w http.ResponseWriter, r *http.Request) (*engine.Flow, bool) {
	flow, err := s.engine.GetFlow(r.PathValue("id"))
	if err != nil {
		writeEngineError(w, err)
		return nil, false
	}
	if s.deploys == nil {
		writeError(w, http.StatusNotFound, "this server does not keep what it deployed")
		return nil, false
	}
	return flow, true
}

func writeDeploysError(w http.ResponseWriter, err error) {
	if errors.Is(err, deploys.ErrNotFound) {
		writeError(w, http.StatusNotFound, err.Error())
		return
	}
	slog.Error("deployed states cannot be read", "err", err)
	writeError(w, http.StatusInternalServerError, "internal error")
}

// handleListDeploys answers GET /api/flows/{id}/deploys, newest first.
func (s *server) handleListDeploys(w http.ResponseWriter, r *http.Request) {
	flow, ok := s.keptDeploys(w, r)
	if !ok {
		return
	}
	entries, running, err := s.deploys.List(flow.ID)
	if err != nil {
		writeDeploysError(w, err)
		return
	}
	if !s.engine.IsDeployed(flow.ID) {
		running = 0
	}
	versions := s.versionsOf(flow, entries)
	out := make([]dto.FlowDeploy, len(entries))
	for i, e := range entries {
		out[i] = dto.DeployToWire(e)
		out[i].Running = e.ID == running
		if v := versions[i]; v != nil {
			wire := versionToWire(*v)
			out[i].Version = &wire
		}
	}
	writeJSON(w, http.StatusOK, out)
}

// versionsOf finds the versions of the project that have the same flow and
// subflows as the kept states. It is a hint, so errors are only logged.
func (s *server) versionsOf(flow *engine.Flow, entries []engine.DeployEntry) []*history.Version {
	none := make([]*history.Version, len(entries))
	if s.project == nil {
		return none
	}
	if status, err := s.project.Status(); err != nil || status.Head == "" {
		return none
	}
	sets := make([]history.Snapshot, len(entries))
	for i, e := range entries {
		_, state, err := s.deploys.Get(flow.ID, e.ID)
		if err != nil {
			slog.Warn("a deployed state cannot be read", "flow", flow.ID, "deploy", e.ID, "err", err)
			continue
		}
		state.Flow.Order = flow.Order // the place of the tab is no part of the state
		if sets[i], err = s.stateFiles(state); err != nil {
			return none
		}
	}
	found, err := s.project.Match(sets)
	if err != nil {
		slog.Warn("deployed states could not be compared with the project", "err", err)
		return none
	}
	return found
}

// stateFiles renders a kept state as the files of a version.
func (s *server) stateFiles(state *engine.DeployState) (history.Snapshot, error) {
	files := history.Snapshot{}
	s.engine.StripSecrets(state.Flow.Nodes)
	data, err := projectFile(dto.ToWire(state.Flow))
	if err != nil {
		return nil, err
	}
	files[projectFlows+"/"+state.Flow.ID+".json"] = data
	for _, sf := range state.Subflows {
		s.engine.StripSecrets(sf.Nodes)
		if files[projectSubflows+"/"+sf.ID+".json"], err = projectFile(dto.SubflowToWire(sf)); err != nil {
			return nil, err
		}
	}
	return files, nil
}

// handleGetDeploy answers GET /api/flows/{id}/deploys/{deploy}.
func (s *server) handleGetDeploy(w http.ResponseWriter, r *http.Request) {
	flow, ok := s.keptDeploys(w, r)
	if !ok {
		return
	}
	id, err := strconv.ParseInt(r.PathValue("deploy"), 10, 64)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid deploy")
		return
	}
	entry, state, err := s.deploys.Get(flow.ID, id)
	if err != nil {
		writeDeploysError(w, err)
		return
	}
	dependencies := s.engine.Dependencies(flow.ID, *state)
	s.engine.MaskState(state)
	writeJSON(w, http.StatusOK, dto.FlowDeployState{Deploy: dto.DeployToWire(entry), Flow: dto.ToWire(state.Flow), Dependencies: dto.DependenciesToWire(dependencies)})
}

// handleRollback answers POST /api/flows/{id}/rollback: the draft becomes what
// it was in a deploy, and runs. Edits that never ran only become the draft.
func (s *server) handleRollback(w http.ResponseWriter, r *http.Request) {
	flow, ok := s.keptDeploys(w, r)
	if !ok {
		return
	}
	var request dto.RollbackRequest
	if err := decodeJSON(w, r, &request); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	mode, err := engine.ParseDeployMode(request.Mode)
	if err != nil {
		writeEngineError(w, err)
		return
	}
	entry, state, err := s.deploys.Get(flow.ID, request.Deploy)
	if err != nil {
		writeDeploysError(w, err)
		return
	}
	// Going back to edits that never ran is an edit. What other flows use as
	// well is not for somebody who may only deploy some.
	may := s.mayDeploy
	if entry.Kind == engine.KindDraft {
		may = s.mayDevelop
	}
	if p := permissionOf(r); !may(p, flow.ID) || len(request.Restore) > 0 && !p.Deploy().All {
		s.deny(w, r)
		return
	}
	note := noteOf(r)
	note.detail("to", dto.DeployToWire(entry).Time)
	note.detail("kind", string(entry.Kind))
	if len(request.Restore) > 0 {
		note.detail("restored", request.Restore)
	}
	s.projectMu.Lock() // versions are not made from half of it
	err = s.engine.RollBack(flow.ID, *state, engine.RollbackOptions{
		Mode: mode, By: who(r).User, From: entry.ID, Restore: request.Restore, DraftOnly: entry.Kind == engine.KindDraft,
	})
	s.projectMu.Unlock()
	if err != nil {
		writeEngineError(w, err)
		return
	}
	s.notify.FlowChanged(flow.ID)
	s.notify.FlowChanged(engine.SharedFlowID)
	s.notify.SubflowsChanged()
	writeJSON(w, http.StatusOK, s.deployResponse(flow.ID, ""))
}
