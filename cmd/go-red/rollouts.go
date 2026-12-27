package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/GrimbiXcode/Go-RED/internal/audit"
	"github.com/GrimbiXcode/Go-RED/internal/dto"
	"github.com/GrimbiXcode/Go-RED/internal/engine"
	"github.com/GrimbiXcode/Go-RED/internal/fleet"
)

const (
	maxRolloutName    = 100
	maxRolloutMinutes = 7 * 24 * 60
)

// openRollouts is nil if this server cannot be a hub.
func openRollouts(dir string, hub *fleet.Hub, log *audit.Log) *fleet.Rollouts {
	if hub == nil {
		return nil
	}
	rollouts, err := fleet.OpenRollouts(filepath.Join(dir, rolloutsDir), hub, rolloutWent(log))
	if err != nil {
		slog.Error("this server cannot roll out flows", "err", err)
		return nil
	}
	return rollouts
}

// rolloutWent makes an entry of what a rollout did by itself.
func rolloutWent(log *audit.Log) func(fleet.Rollout) {
	return func(r fleet.Rollout) {
		result, details := audit.OK, map[string]any{"state": r.State}
		var failed []string
		for _, t := range r.Targets {
			if t.State == fleet.OnRefused || t.State == fleet.OnUndone && r.State != fleet.RolloutUndone || t.State == fleet.OnStuck {
				failed = append(failed, t.Name)
			}
		}
		if len(failed) > 0 {
			result, details["servers"] = audit.Failed, failed
		}
		slog.Info("rollout to the fleet", "rollout", r.ID, "name", r.Name, "state", r.State, "failed", failed)
		log.Add(audit.Entry{Via: audit.ViaServer, Action: "fleet.rolloutState", Target: r.ID, Name: r.Name, Result: result, Details: details})
	}
}

func wireRolloutState(s *fleet.RolloutState) *dto.RolloutState {
	if s == nil {
		return nil
	}
	return &dto.RolloutState{State: s.State, Reason: s.Reason, Text: s.Text, Since: wireTime(s.Since)}
}

func wireRollout(r fleet.Rollout) dto.Rollout {
	out := dto.Rollout{
		RolloutOptions: dto.RolloutOptions{Name: r.Name, Stages: make([]dto.RolloutStage, len(r.Stages)), Minutes: r.Seconds / 60, MaxErrors: r.MaxErrors, Pause: r.Pause, UndoAll: r.UndoAll, Overwrite: r.Overwrite},
		ID:             r.ID, By: r.By, ApprovedBy: r.ApprovedBy, Created: wireTime(r.Created), Flows: make([]dto.RolloutFlow, len(r.Flows)), Version: r.Version, Secrets: append([]string{}, r.Secrets...),
		State: r.State, Since: wireTime(r.Since), Stage: r.Stage, Goal: r.Goal(), Targets: make([]dto.RolloutTarget, len(r.Targets)), Actions: append([]string{}, r.Actions()...),
	}
	for i, x := range r.Stages {
		out.Stages[i] = dto.RolloutStage(x)
	}
	for i, f := range r.Flows {
		out.Flows[i] = dto.RolloutFlow(f)
	}
	for i, t := range r.Targets {
		out.Targets[i] = dto.RolloutTarget{ID: t.ID, Name: t.Name, RolloutState: dto.RolloutState{State: t.State, Reason: t.Reason, Text: t.Text, Since: wireTime(t.Since)}}
	}
	return out
}

func (s *server) hasRollouts(w http.ResponseWriter) bool {
	if s.rollouts == nil {
		writeError(w, http.StatusServiceUnavailable, "this server cannot roll out flows; see its log")
		return false
	}
	return s.hasFleet(w)
}

func writeRolloutError(w http.ResponseWriter, err error) {
	for known, code := range map[error]string{
		fleet.ErrTargets: "targets", fleet.ErrStages: "stages", fleet.ErrTooLarge: "large", fleet.ErrInRollout: "busy", fleet.ErrAction: "action", fleet.ErrSamePerson: "same", fleet.ErrNoName: "names",
	} {
		if errors.Is(err, known) {
			status := http.StatusConflict
			switch known {
			case fleet.ErrTargets, fleet.ErrStages, fleet.ErrTooLarge:
				status = http.StatusBadRequest
			case fleet.ErrSamePerson:
				status = http.StatusForbidden
			}
			writeJSON(w, status, dto.ErrorResponse{Error: err.Error(), Code: code})
			return
		}
	}
	if errors.Is(err, fleet.ErrNoRollout) {
		writeError(w, http.StatusNotFound, err.Error())
		return
	}
	slog.Error("rollout request failed", "err", err)
	writeError(w, http.StatusInternalServerError, "internal error")
}

func (s *server) handleListRollouts(w http.ResponseWriter, _ *http.Request) {
	out := dto.Rollouts{Approval: s.rolloutApproval, Rollouts: []dto.Rollout{}}
	if s.rollouts != nil {
		for _, r := range s.rollouts.List() {
			out.Rollouts = append(out.Rollouts, wireRollout(r))
		}
	}
	writeJSON(w, http.StatusOK, out)
}

// handleCreateRollout packs the flows as they are now, so later edits do not
// change what is rolled out.
func (s *server) handleCreateRollout(w http.ResponseWriter, r *http.Request) {
	if !s.hasRollouts(w) {
		return
	}
	var body dto.RolloutRequest
	if err := decodeJSON(w, r, &body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	name := strings.TrimSpace(sanitizeString(body.Name))
	switch {
	case len(body.Flows) == 0:
		writeError(w, http.StatusBadRequest, "choose at least one flow")
		return
	case name == "" || len([]rune(name)) > maxRolloutName:
		writeError(w, http.StatusBadRequest, fmt.Sprintf("a name of up to %d characters is required", maxRolloutName))
		return
	case body.Minutes < 0 || body.Minutes > maxRolloutMinutes:
		writeError(w, http.StatusBadRequest, fmt.Sprintf("minutes must be between 0 and %d", maxRolloutMinutes))
		return
	case body.MaxErrors < -1:
		writeError(w, http.StatusBadRequest, "maxErrors must be -1 or more")
		return
	}
	items := s.localItems()
	if body.Version != "" {
		if !s.hasProject(w) {
			return
		}
		_, files, err := s.project.Get(body.Version)
		if err != nil {
			writeProjectError(w, err)
			return
		}
		items = itemsOf(readProject(files))
	}
	slices.Sort(body.Flows)
	body.Flows = slices.Compact(body.Flows)
	content, err := items.pack(body.Flows)
	if errors.Is(err, engine.ErrFlowNotFound) {
		writeEngineError(w, err)
		return
	}
	var data []byte
	if err == nil {
		data, err = json.Marshal(content)
	}
	if err != nil {
		writeRolloutError(w, err)
		return
	}
	for _, id := range body.Flows {
		if len(items.flows[id].Nodes) == 0 { // no server could start it
			writeJSON(w, http.StatusBadRequest, dto.ErrorResponse{Error: "the flow " + items.flows[id].Name + " has no nodes", Code: "empty"})
			return
		}
	}
	by, _ := identityOf(r)
	plan := fleet.RolloutPlan{Name: name, By: by.Username, Version: body.Version, Secrets: s.ownSecrets(content), Pause: body.Pause, UndoAll: body.UndoAll,
		Approval: s.rolloutApproval, Seconds: body.Minutes * int(time.Minute/time.Second), MaxErrors: body.MaxErrors, Overwrite: body.Overwrite}
	for _, x := range body.Stages {
		plan.Stages = append(plan.Stages, fleet.Stage(x))
	}
	flows := make([]string, len(body.Flows))
	for i, id := range body.Flows {
		flows[i] = items.flows[id].Name
		plan.Flows = append(plan.Flows, fleet.RolloutFlow{ID: id, Name: flows[i]})
	}
	rollout, err := s.rollouts.Create(plan, data, body.Servers)
	if err != nil {
		writeRolloutError(w, err)
		return
	}
	note := noteOf(r)
	note.about(rollout.ID, rollout.Name)
	note.detail("flows", flows)
	note.detail("servers", len(rollout.Targets))
	writeJSON(w, http.StatusCreated, wireRollout(rollout))
}

func (s *server) handleRolloutAction(w http.ResponseWriter, r *http.Request) {
	if !s.hasRollouts(w) {
		return
	}
	noteOf(r).detail("action", r.PathValue("action"))
	by, _ := identityOf(r)
	rollout, err := s.rollouts.Act(r.PathValue("id"), r.PathValue("action"), by.Username)
	if err != nil {
		writeRolloutError(w, err)
		return
	}
	noteOf(r).about(rollout.ID, rollout.Name)
	writeJSON(w, http.StatusOK, wireRollout(rollout))
}

// handleRolloutContent answers a server that was offered flows and shows its
// secret.
func (s *server) handleRolloutContent(w http.ResponseWriter, r *http.Request) {
	if s.hasRollouts(w) {
		s.rollouts.Content(w, r)
	}
}
