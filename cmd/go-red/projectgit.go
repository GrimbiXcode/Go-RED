package main

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/GrimbiXcode/Go-RED/internal/dto"
	"github.com/GrimbiXcode/Go-RED/internal/history"
)

// Branches and the remote repository of the project (docs/PROTOCOL.md,
// "Project").

const (
	remoteTimeout     = time.Minute
	remoteCredentials = "project:remote" // no flow ID has a colon
)

var (
	errUnsaved = errors.New("there are changes that are in no version")
	errNoStore = errors.New("this server cannot store a token")
)

// projectErrors are the errors the editor explains in its own words. A login
// the Git server refuses is no 401: that would ask for the one of Go-RED.
var projectErrors = []struct {
	err    error
	status int
	code   string
}{
	{errUnsaved, http.StatusConflict, "unsaved"},
	{errNoStore, http.StatusBadRequest, "store"},
	{history.ErrMoved, http.StatusConflict, "moved"},
	{history.ErrUnmerged, http.StatusConflict, "unmerged"},
	{history.ErrBranchExists, http.StatusConflict, "exists"},
	{history.ErrCurrent, http.StatusConflict, "current"},
	{history.ErrRejected, http.StatusConflict, "rejected"},
	{history.ErrNoRemote, http.StatusConflict, "noremote"},
	{history.ErrBranchName, http.StatusBadRequest, "name"},
	{history.ErrURL, http.StatusBadRequest, "url"},
	{history.ErrInsecure, http.StatusBadRequest, "insecure"},
	{history.ErrAuth, http.StatusBadGateway, "auth"},
	{history.ErrRepository, http.StatusBadGateway, "notfound"},
	{history.ErrRefused, http.StatusBadGateway, "refused"},
	{history.ErrUnreachable, http.StatusBadGateway, "unreachable"},
}

func writeCodedError(w http.ResponseWriter, err error) bool {
	for _, e := range projectErrors {
		if errors.Is(err, e.err) {
			if e.status == http.StatusBadGateway {
				slog.Warn("the remote repository of the project failed", "err", err)
			}
			writeJSON(w, e.status, dto.ErrorResponse{Error: e.err.Error(), Code: e.code})
			return true
		}
	}
	var invalid invalidProjectError
	if errors.As(err, &invalid) {
		writeJSON(w, http.StatusUnprocessableEntity, dto.ErrorResponse{Error: err.Error(), Code: "invalid"})
		return true
	}
	var local history.LocalChangesError
	if errors.As(err, &local) {
		writeJSON(w, http.StatusConflict, dto.ErrorResponse{Error: err.Error(), Code: "localfile"})
		return true
	}
	return false
}

func (s *server) handleProjectStatus(w http.ResponseWriter, _ *http.Request) {
	if s.hasProject(w) {
		s.projectMu.Lock()
		defer s.projectMu.Unlock()
		s.writeProjectStatus(w, http.StatusOK)
	}
}

func (s *server) writeProjectStatus(w http.ResponseWriter, code int) {
	status, err := s.project.Status()
	if err != nil {
		writeProjectError(w, err)
		return
	}
	_, changes, err := s.projectChanges(status.Head)
	if err != nil {
		writeProjectError(w, err)
		return
	}
	out := dto.ProjectStatus{Branch: status.Branch, Head: status.Head, Changes: len(changes), Branches: make([]dto.ProjectBranch, len(status.Branches))}
	for i, b := range status.Branches {
		out.Branches[i] = dto.ProjectBranch(b)
	}
	if r := status.Remote; r != nil {
		username, token := s.remoteLogin()
		out.Remote = &dto.ProjectRemote{URL: r.URL, Username: username, HasToken: token != "", Head: r.Head, Ahead: r.Ahead, Behind: r.Behind}
		if at := s.fetchedAt.Load(); at != nil {
			out.Remote.FetchedAt = at.Format(time.RFC3339)
		}
	}
	writeJSON(w, code, out)
}

// clean returns where the project stands if every change is in a version.
func (s *server) clean() (history.Status, history.Snapshot, error) {
	status, err := s.project.Status()
	if err != nil {
		return status, nil, err
	}
	now, changes, err := s.projectChanges(status.Head)
	if err == nil && len(changes) > 0 {
		err = errUnsaved
	}
	return status, now, err
}

// moveProject makes the drafts what they are in a version and then calls
// move; if that fails, the drafts are put back.
func (s *server) moveProject(before history.Snapshot, version string, move func() error) error {
	files := history.Snapshot{}
	if version != "" {
		var err error
		if _, files, err = s.project.Get(version); err != nil {
			return err
		}
		others, err := s.project.Files(version)
		if err != nil {
			return err
		}
		if err := s.project.CheckFiles(others); err != nil {
			return err
		}
	}
	if err := s.applyProject(canonical(files)); err != nil {
		return err
	}
	if err := move(); err != nil {
		if undo := s.applyProject(before); undo != nil {
			slog.Error("the drafts could not be put back", "err", undo)
		}
		return err
	}
	return nil
}

func (s *server) decodeProject(w http.ResponseWriter, r *http.Request, v any) bool {
	if !s.hasProject(w) {
		return false
	}
	if err := decodeJSON(w, r, v); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return false
	}
	return true
}

// handleCreateBranch creates a branch and switches to it. At the current
// version, changes that are in no version come along.
func (s *server) handleCreateBranch(w http.ResponseWriter, r *http.Request) {
	var request dto.ProjectBranchRequest
	if !s.decodeProject(w, r, &request) {
		return
	}
	noteOf(r).about(request.Name, "")
	s.projectMu.Lock()
	defer s.projectMu.Unlock()
	status, err := s.project.Status()
	if err == nil {
		create := func() error { return s.project.CreateBranch(request.Name, request.From) }
		if request.From == "" || request.From == status.Head {
			err = create()
		} else {
			var before history.Snapshot
			if _, before, err = s.clean(); err == nil {
				err = s.moveProject(before, request.From, create)
			}
		}
	}
	if err != nil {
		writeProjectError(w, err)
		return
	}
	s.writeProjectStatus(w, http.StatusCreated)
}

func (s *server) handleSwitchBranch(w http.ResponseWriter, r *http.Request) {
	var request dto.ProjectBranchRequest
	if !s.decodeProject(w, r, &request) {
		return
	}
	noteOf(r).about(request.Name, "")
	s.projectMu.Lock()
	defer s.projectMu.Unlock()
	if err := s.switchBranch(request.Name); err != nil {
		writeProjectError(w, err)
		return
	}
	s.writeProjectStatus(w, http.StatusOK)
}

func (s *server) switchBranch(name string) error {
	status, before, err := s.clean()
	if status.Branch == name && status.Branch != "" {
		return nil
	}
	if err != nil {
		return err
	}
	for _, b := range status.Branches {
		if b.Name == name {
			return s.moveProject(before, b.Head, func() error { return s.project.Switch(name) })
		}
	}
	return history.ErrNotFound
}

func (s *server) handleDeleteBranch(w http.ResponseWriter, r *http.Request) {
	if !s.hasProject(w) {
		return
	}
	s.projectMu.Lock()
	defer s.projectMu.Unlock()
	if err := s.project.DeleteBranch(r.PathValue("name"), r.URL.Query().Get("force") == "1"); err != nil {
		writeProjectError(w, err)
		return
	}
	s.writeProjectStatus(w, http.StatusOK)
}

func (s *server) remoteLogin() (username, token string) {
	if s.credentials == nil {
		return "", ""
	}
	login := s.credentials.Flow(remoteCredentials)["login"]
	username, _ = login["username"].(string)
	token, _ = login["token"].(string)
	return username, token
}

func (s *server) setRemoteLogin(username, token string) error {
	if username == "" && token == "" {
		if s.credentials == nil {
			return nil
		}
		return s.credentials.DeleteFlow(remoteCredentials)
	}
	if s.credentials == nil {
		return errNoStore
	}
	return s.credentials.SetFlow(remoteCredentials, map[string]map[string]any{"login": {"username": username, "token": token}})
}

func remoteAuth(username, token string) *history.Auth {
	if token == "" {
		return nil
	}
	return &history.Auth{Username: username, Token: token}
}

func sameServer(a, b string) bool {
	x, errX := url.Parse(a)
	y, errY := url.Parse(b)
	return errX == nil && errY == nil && x.Scheme == y.Scheme && strings.EqualFold(x.Host, y.Host)
}

// withoutLogin is an address without the user name and token it may have.
func withoutLogin(address string) string {
	u, err := url.Parse(address)
	if err != nil {
		return ""
	}
	u.User, u.RawQuery, u.Fragment = nil, "", ""
	return u.String()
}

// handlePutRemote connects the project to a remote repository, if that
// answers.
func (s *server) handlePutRemote(w http.ResponseWriter, r *http.Request) {
	var request dto.ProjectRemoteRequest
	if !s.decodeProject(w, r, &request) {
		return
	}
	s.withRemote(w, r, func(ctx context.Context) error {
		address, username, token := strings.TrimSpace(request.URL), strings.TrimSpace(request.Username), strings.TrimSpace(request.Token)
		if token == "" {
			// The stored token goes to no other server than the one it is for.
			if status, err := s.project.Status(); err != nil {
				return err
			} else if status.Remote != nil && sameServer(status.Remote.URL, address) {
				_, token = s.remoteLogin()
			}
		}
		if token != "" && s.credentials == nil {
			return errNoStore
		}
		if err := s.project.SetRemote(ctx, address, remoteAuth(username, token)); err != nil {
			return err
		}
		noteOf(r).about(withoutLogin(address), "")
		if err := s.setRemoteLogin(username, token); err != nil {
			return err
		}
		return s.fetch(ctx)
	})
}

func (s *server) handleDeleteRemote(w http.ResponseWriter, r *http.Request) {
	if !s.hasProject(w) {
		return
	}
	s.withRemote(w, r, func(context.Context) error {
		if err := s.project.RemoveRemote(); err != nil {
			return err
		}
		s.fetchedAt.Store(nil)
		return s.setRemoteLogin("", "")
	})
}

func (s *server) handleFetch(w http.ResponseWriter, r *http.Request) {
	if s.hasProject(w) {
		s.withRemote(w, r, s.fetch)
	}
}

func (s *server) handlePush(w http.ResponseWriter, r *http.Request) {
	if s.hasProject(w) {
		s.withRemote(w, r, func(ctx context.Context) error { return s.project.Push(ctx, remoteAuth(s.remoteLogin())) })
	}
}

func (s *server) fetch(ctx context.Context) error {
	if err := s.project.Fetch(ctx, remoteAuth(s.remoteLogin())); err != nil {
		return err
	}
	now := time.Now()
	s.fetchedAt.Store(&now)
	return nil
}

// withRemote runs f, which may wait for the network and so must not hold
// projectMu, and answers with the status.
func (s *server) withRemote(w http.ResponseWriter, r *http.Request, f func(context.Context) error) {
	s.remoteMu.Lock()
	defer s.remoteMu.Unlock()
	ctx, cancel := context.WithTimeout(r.Context(), remoteTimeout)
	defer cancel()
	if err := f(ctx); err != nil {
		writeProjectError(w, err)
		return
	}
	s.projectMu.Lock()
	defer s.projectMu.Unlock()
	s.writeProjectStatus(w, http.StatusOK)
}
