package main

import (
	"cmp"
	"errors"
	"log/slog"
	"net/http"
	"path/filepath"
	"runtime"
	"time"

	"github.com/GrimbiXcode/Go-RED/internal/audit"
	"github.com/GrimbiXcode/Go-RED/internal/dto"
	"github.com/GrimbiXcode/Go-RED/internal/fleet"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/fleetstatus"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/health"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/queuenode"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/tlsconfig"
	"github.com/GrimbiXcode/Go-RED/internal/packs"
	"github.com/GrimbiXcode/Go-RED/internal/state"
)

// A server can be the hub of others, which connect to it and tell how they
// are, and can have a hub itself (docs/PROTOCOL.md, "Fleet").

const (
	// fleetFile has the servers of a hub, hubFile the hub of a server, in
	// the data directory.
	fleetFile = ".fleet.json"
	hubFile   = ".hub.json"
	// rolloutsDir has the rollouts of a hub.
	rolloutsDir = ".rollouts"

	hubCredentials = "fleet:hub" // no flow ID has a colon
	// joinRate is how many codes a minute a client address can try.
	joinRate = 60
)

// hubSecret keeps the secret of this server with the credentials.
type hubSecret struct{ store *state.CredentialStore }

func (h hubSecret) Load() string {
	secret, _ := h.store.Flow(hubCredentials)["hub"]["secret"].(string)
	return secret
}

func (h hubSecret) Store(secret string) error {
	if secret == "" {
		return h.store.DeleteFlow(hubCredentials)
	}
	return h.store.SetFlow(hubCredentials, map[string]map[string]any{"hub": {"secret": secret}})
}

// fleetStatus is what this server tells its hub.
func (s *server) fleetStatus() fleet.Status {
	reports := health.Reports()
	out := fleet.Status{Version: version, Variant: packs.Variant(), OS: runtime.GOOS, Arch: runtime.GOARCH, Started: s.startedAt.UTC(), Ready: s.ready(reports)}
	prints := s.engine.Fingerprints()
	for _, f := range s.engine.FlowStates() {
		out.Flows = append(out.Flows, fleet.Flow{ID: f.ID, Name: f.Name, Status: statusLabel(f.Status), Hash: prints[f.ID]})
	}
	for _, r := range reports {
		for _, f := range r.Faults {
			out.Faults = append(out.Faults, fleet.Fault{Flow: r.FlowID, Node: healthName(r), Topic: f.Topic, Text: f.Text, Critical: r.Critical, Since: f.Since.UTC()})
		}
	}
	for _, q := range queuenode.Backlogs() {
		out.Queued += q.Messages
	}
	for _, n := range s.engine.FailedCounts() {
		out.Failed += n
	}
	for _, c := range tlsconfig.Expiries() {
		if out.CertificateEnds.IsZero() || c.Ends.Before(out.CertificateEnds) {
			out.CertificateEnds = c.Ends.UTC()
		}
	}
	return out
}

func healthName(r health.Report) string { return cmp.Or(r.Name, r.NodeID) }

func wireTime(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(time.RFC3339)
}

func wireServer(s fleet.Server) dto.FleetServer {
	out := dto.FleetServer{ID: s.ID, Name: s.Name, Labels: s.Labels, Version: s.Version, Joined: wireTime(s.Joined), InvitedBy: s.InvitedBy,
		Online: s.Online, Since: wireTime(s.Since), Stopped: s.Stopped, Twice: s.Twice}
	if out.Labels == nil {
		out.Labels = map[string]string{}
	}
	if st := s.Status; st != nil {
		out.Status = &dto.FleetStatus{Variant: st.Variant, OS: st.OS, Arch: st.Arch, Started: wireTime(st.Started), Ready: st.Ready, Queued: st.Queued, Failed: st.Failed,
			CertificateEnds: wireTime(st.CertificateEnds), Allow: dto.HubAccess(st.Allow), Flows: make([]dto.FleetFlow, len(st.Flows)), Faults: make([]dto.FleetFault, len(st.Faults))}
		for i, f := range st.Flows {
			out.Status.Flows[i] = dto.FleetFlow(f)
		}
		for i, f := range st.Faults {
			out.Status.Faults[i] = dto.FleetFault{Flow: f.Flow, Node: f.Node, Topic: f.Topic, Text: f.Text, Critical: f.Critical, Since: wireTime(f.Since)}
		}
	}
	return out
}

// hasFleet answers requests on a server that cannot be a hub.
func (s *server) hasFleet(w http.ResponseWriter) bool {
	if s.fleet == nil {
		writeError(w, http.StatusServiceUnavailable, "the fleet cannot be used; see the log of the server")
		return false
	}
	if !s.auth.guarded() {
		writeFleetError(w, fleet.ErrNoLogins)
		return false
	}
	return true
}

// writeFleetError answers with an error the editor and other servers know by
// its code.
func writeFleetError(w http.ResponseWriter, err error) {
	code := fleet.Code(err)
	status := http.StatusBadRequest
	switch {
	case code == "":
		slog.Error("fleet request failed", "err", err)
		writeError(w, http.StatusInternalServerError, "internal error")
		return
	case errors.Is(err, fleet.ErrUnreachable), errors.Is(err, fleet.ErrUntrusted), errors.Is(err, fleet.ErrNotAHub):
		slog.Warn("the hub cannot be used", "err", err)
		status = http.StatusBadGateway
		// The rest of err says how the network looks from here.
		for _, known := range []error{fleet.ErrUnreachable, fleet.ErrUntrusted, fleet.ErrNotAHub} {
			if errors.Is(err, known) {
				err = known
				break
			}
		}
	case errors.Is(err, fleet.ErrCode):
		status = http.StatusForbidden
	case errors.Is(err, fleet.ErrKnown), errors.Is(err, fleet.ErrSelf), errors.Is(err, fleet.ErrFull), errors.Is(err, fleet.ErrNoLogins), errors.Is(err, fleet.ErrJoined), errors.Is(err, fleet.ErrNotJoined),
		errors.Is(err, fleet.ErrHeld), errors.Is(err, fleet.ErrMember):
		status = http.StatusConflict
	}
	writeJSON(w, status, dto.ErrorResponse{Error: err.Error(), Code: code})
}

func (s *server) handleGetFleet(w http.ResponseWriter, _ *http.Request) {
	out := dto.Fleet{Logins: s.auth.guarded(), Servers: []dto.FleetServer{}}
	if s.fleet != nil {
		for _, x := range s.fleet.Servers() {
			out.Servers = append(out.Servers, wireServer(x))
		}
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *server) handleInvite(w http.ResponseWriter, r *http.Request) {
	if !s.hasFleet(w) {
		return
	}
	by, _ := identityOf(r)
	code, expires, err := s.fleet.Invite(by.Username)
	if err != nil {
		writeFleetError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, dto.FleetInvitation{Code: code, Expires: wireTime(expires)})
}

func (s *server) handleRemoveServer(w http.ResponseWriter, r *http.Request) {
	if !s.hasFleet(w) {
		return
	}
	gone, err := s.fleet.Remove(r.PathValue("id"))
	if errors.Is(err, fleet.ErrNoServer) {
		writeError(w, http.StatusNotFound, err.Error())
		return
	}
	if err != nil {
		writeFleetError(w, err)
		return
	}
	noteOf(r).about(gone.ID, gone.Name)
	w.WriteHeader(http.StatusNoContent)
}

// handleFleetJoin answers another server that has a code.
func (s *server) handleFleetJoin(w http.ResponseWriter, r *http.Request) {
	if !s.hasFleet(w) {
		return
	}
	joined, err := s.fleet.Join(w, r)
	if err != nil {
		if errors.Is(err, fleet.ErrCode) {
			noteOf(r).denied = true // limits the entries
			slog.Warn("a server tried to join the fleet with a wrong code", "client", clientKey(r))
		}
		writeFleetError(w, err)
		return
	}
	noteOf(r).about(joined.ID, joined.Name)
	noteOf(r).detail("invitedBy", joined.InvitedBy)
	slog.Info("a server joined the fleet", "server", joined.ID, "name", joined.Name, "client", clientKey(r))
}

// handleFleetConnect keeps the connection of a server of the fleet, which
// shows its secret.
func (s *server) handleFleetConnect(w http.ResponseWriter, r *http.Request) {
	if s.hasFleet(w) {
		s.fleet.Connect(w, r)
	}
}

// serverLeft makes the entry of a server that left the fleet by itself.
func serverLeft(log *audit.Log) func(fleet.Server) {
	return func(x fleet.Server) {
		log.Add(audit.Entry{Via: audit.ViaServer, Action: "fleet.leave", Target: x.ID, Name: x.Name, Result: audit.OK})
	}
}

func (s *server) hasAgent(w http.ResponseWriter) bool {
	if s.agent == nil {
		writeError(w, http.StatusServiceUnavailable, "this server cannot have a hub; see its log")
		return false
	}
	return true
}

func (s *server) writeHub(w http.ResponseWriter) {
	l := s.agent.Link()
	writeJSON(w, http.StatusOK, dto.HubLink{URL: l.URL, CA: l.CA, Joined: wireTime(l.Joined), Connected: l.Connected, Since: wireTime(l.Since), Problem: string(l.Problem), Allow: dto.HubAccess(l.Allow), Rollout: wireRolloutState(s.agent.Rollout())})
}

func (s *server) handleGetHub(w http.ResponseWriter, _ *http.Request) {
	if s.hasAgent(w) {
		s.writeHub(w)
	}
}

func (s *server) handlePutHub(w http.ResponseWriter, r *http.Request) {
	if !s.hasAgent(w) {
		return
	}
	var body dto.HubRequest
	if err := decodeJSON(w, r, &body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	if err := s.agent.Join(r.Context(), body.URL, body.Code, body.CA); err != nil {
		writeFleetError(w, err)
		return
	}
	noteOf(r).detail("hub", s.agent.Link().URL)
	s.writeHub(w)
}

// alone says that this server may leave its standby group: it runs its flows
// from then on, whatever the other servers do.
func alone(r *http.Request) bool { return r.URL.Query().Get("alone") == "true" }

// handleHubAccess decides what the hub may do here.
func (s *server) handleHubAccess(w http.ResponseWriter, r *http.Request) {
	if !s.hasAgent(w) {
		return
	}
	var body dto.HubAccess
	if err := decodeJSON(w, r, &body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	if err := s.agent.Allow(fleet.Access(body), alone(r)); err != nil {
		writeFleetError(w, err)
		return
	}
	noteOf(r).detail("log", body.Log)
	noteOf(r).detail("debug", body.Debug)
	noteOf(r).detail("rollout", body.Rollout)
	noteOf(r).detail("standby", body.Standby)
	if alone(r) {
		noteOf(r).detail("alone", true)
	}
	s.writeHub(w)
}

func (s *server) handleDeleteHub(w http.ResponseWriter, r *http.Request) {
	if !s.hasAgent(w) {
		return
	}
	hub := s.agent.Link().URL
	told, err := s.agent.Leave(alone(r))
	if err != nil {
		writeFleetError(w, err)
		return
	}
	noteOf(r).detail("hub", hub)
	if alone(r) {
		noteOf(r).detail("alone", true)
	}
	writeJSON(w, http.StatusOK, dto.HubLeft{Told: told})
}

// openHub is nil if this server cannot be a hub. Flows run without it.
func openHub(dir string, log *audit.Log) *fleet.Hub {
	hub, err := fleet.OpenHub(filepath.Join(dir, fleetFile))
	if err != nil {
		slog.Error("this server cannot be a hub", "err", err)
		return nil
	}
	hub.OnLeave = serverLeft(log)
	fleetstatus.SetSource(fleetstatus.Source{Servers: hub.Servers, Version: version})
	return hub
}

// openAgent likewise for the connection to a hub.
func openAgent(dir string, credentials *state.CredentialStore, opts fleet.AgentOptions) *fleet.Agent {
	opts.Path, opts.TrialPath, opts.DutyPath = filepath.Join(dir, hubFile), filepath.Join(dir, rolloutFile), filepath.Join(dir, dutyFile)
	opts.Secrets = hubSecret{credentials}
	agent, err := fleet.OpenAgent(opts)
	if err != nil {
		slog.Error("this server cannot connect to its hub", "err", err)
		return nil
	}
	return agent
}
