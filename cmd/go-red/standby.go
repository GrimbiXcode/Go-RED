package main

import (
	"errors"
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

// A standby group are servers with the same flows, of which the hub lets one
// run them (internal/fleet/duty.go).

const (
	// dutyFile has the standby group of a server, standbysFile the groups of
	// a hub, in the data directory.
	dutyFile     = ".standby.json"
	standbysFile = ".standby-groups.json"
)

// dutySwitch runs and stops the flows for the agent.
type dutySwitch struct{ *engine.FlowEngine }

func (d dutySwitch) SetActive(active bool, still func() bool) { d.SetPassive(!active, still) }

// openStandbys: without it, servers of a group get no answer and stop, which
// is better than two that run.
func openStandbys(dir string, hub *fleet.Hub, log *audit.Log) *fleet.Standbys {
	if hub == nil {
		return nil
	}
	standbys, err := fleet.OpenStandbys(filepath.Join(dir, standbysFile), hub, standbyWent(log, hub))
	if err != nil {
		slog.Error("the standby groups of the fleet do not work", "err", err)
		return nil
	}
	return standbys
}

// standbyWent makes an entry of who is active. It must not wait for the disk.
func standbyWent(log *audit.Log, hub *fleet.Hub) func(fleet.StandbyEvent) {
	return func(e fleet.StandbyEvent) {
		at := time.Now()
		go func() {
			names := map[string]string{}
			for _, s := range hub.Servers() {
				names[s.ID] = s.Name
			}
			name := func(id string) string {
				if names[id] != "" {
					return names[id]
				}
				return id
			}
			details := map[string]any{}
			if e.Active != "" {
				details["active"] = name(e.Active)
			}
			if e.Was != "" {
				details["was"] = name(e.Was)
			}
			log.Add(audit.Entry{At: at, Via: audit.ViaServer, Action: "fleet.standbyState", Target: e.Group.ID, Name: e.Group.Name, Result: audit.OK, Details: details})
		}()
	}
}

func wireDuty(d fleet.Duty) dto.Standby {
	return dto.Standby{Held: d.Held, Active: d.Active, Group: d.Group, Holder: d.Holder, Reason: d.Reason, Since: wireTime(d.Since)}
}

// dutyChanged tells the editors and makes an entry. The agent calls it one
// after the other and must not have to wait.
func (s *server) dutyChanged(d fleet.Duty) {
	was := s.duty.Swap(&d)
	at := time.Now()
	go func() {
		s.dutyMu.Lock()
		s.notify.StandbyChanged(wireDuty(*s.duty.Load())) // the last one wins
		s.dutyMu.Unlock()
		if was == nil {
			was = &fleet.Duty{Active: true}
		}
		if was.Active == d.Active {
			return
		}
		details := map[string]any{"active": d.Active, "group": d.Group}
		if !d.Active {
			details["reason"] = d.Reason
		}
		s.audit.Add(audit.Entry{At: at, Via: audit.ViaServer, Action: "fleet.duty", Name: d.Group, Result: audit.OK, Details: details})
	}()
}

func (s *server) handleGetStandby(w http.ResponseWriter, _ *http.Request) {
	if s.agent == nil {
		writeJSON(w, http.StatusOK, dto.Standby{Held: s.engine.Passive(), Active: !s.engine.Passive(), Reason: map[bool]string{true: fleet.DutyHub}[s.engine.Passive()]})
		return
	}
	writeJSON(w, http.StatusOK, wireDuty(s.agent.Duty()))
}

// handleActive answers GET /api/active for load balancers: 200 where the
// flows run, 503 on a reserve.
func (s *server) handleActive(w http.ResponseWriter, _ *http.Request) {
	status, active := http.StatusOK, s.active()
	if !active {
		status = http.StatusServiceUnavailable
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, status, map[string]bool{"active": active})
}

// active does not wait for a deploy.
func (s *server) active() bool {
	if s.agent == nil {
		return !s.engine.Passive()
	}
	return s.agent.Duty().Active
}

func wireStandbyGroup(g fleet.StandbyGroup) dto.StandbyGroup {
	return dto.StandbyGroup{ID: g.ID, Name: g.Name, By: g.By, Created: wireTime(g.Created), Servers: append([]string{}, g.Members...), Seconds: g.Seconds, Takeover: g.TakeoverSeconds(),
		Holder: g.Holder, Since: wireTime(g.Since), Lost: g.Lost, Alone: g.Alone, Wanted: g.Wanted}
}

func writeStandbyError(w http.ResponseWriter, err error) {
	for known, code := range map[error]string{
		fleet.ErrGroupName: "name", fleet.ErrGroupSize: "size", fleet.ErrGroupTime: "seconds",
		fleet.ErrInGroup: "taken", fleet.ErrNotAllowed: "notallowed", fleet.ErrNotReady: "notready", fleet.ErrGroupsFull: "groups",
	} {
		if errors.Is(err, known) {
			status := http.StatusConflict
			if slices.Contains([]error{fleet.ErrGroupName, fleet.ErrGroupSize, fleet.ErrGroupTime}, known) {
				status = http.StatusBadRequest
			}
			writeJSON(w, status, dto.ErrorResponse{Error: err.Error(), Code: code})
			return
		}
	}
	if errors.Is(err, fleet.ErrNoGroup) {
		writeError(w, http.StatusNotFound, err.Error())
		return
	}
	slog.Error("standby request failed", "err", err)
	writeError(w, http.StatusInternalServerError, "internal error")
}

func (s *server) hasStandbys(w http.ResponseWriter) bool {
	if s.standbys == nil {
		writeError(w, http.StatusServiceUnavailable, "this server cannot have standby groups; see its log")
		return false
	}
	return s.hasFleet(w)
}

func (s *server) handleListStandbys(w http.ResponseWriter, _ *http.Request) {
	out := dto.StandbyGroups{Groups: []dto.StandbyGroup{}}
	if s.standbys != nil {
		for _, g := range s.standbys.List() {
			out.Groups = append(out.Groups, wireStandbyGroup(g))
		}
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *server) handleCreateStandby(w http.ResponseWriter, r *http.Request) {
	if !s.hasStandbys(w) {
		return
	}
	var body dto.StandbyRequest
	if err := decodeJSON(w, r, &body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	if body.Seconds == 0 {
		body.Seconds = fleet.DefaultLease
	}
	by, _ := identityOf(r)
	g, err := s.standbys.Create(strings.TrimSpace(sanitizeString(body.Name)), by.Username, body.Servers, body.Active, body.Seconds)
	if err != nil {
		writeStandbyError(w, err)
		return
	}
	noteOf(r).about(g.ID, g.Name)
	noteOf(r).detail("servers", g.Members)
	noteOf(r).detail("seconds", g.Seconds)
	writeJSON(w, http.StatusCreated, wireStandbyGroup(g))
}

func (s *server) handleSwitchStandby(w http.ResponseWriter, r *http.Request) {
	if !s.hasStandbys(w) {
		return
	}
	var body dto.StandbySwitch
	if err := decodeJSON(w, r, &body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	g, err := s.standbys.SwitchTo(r.PathValue("id"), body.Server)
	if err != nil {
		writeStandbyError(w, err)
		return
	}
	noteOf(r).about(g.ID, g.Name)
	noteOf(r).detail("server", body.Server)
	writeJSON(w, http.StatusOK, wireStandbyGroup(g))
}

func (s *server) handleDeleteStandby(w http.ResponseWriter, r *http.Request) {
	if !s.hasStandbys(w) {
		return
	}
	g, err := s.standbys.Delete(r.PathValue("id"))
	if err != nil {
		writeStandbyError(w, err)
		return
	}
	noteOf(r).about(g.ID, g.Name)
	w.WriteHeader(http.StatusNoContent)
}
