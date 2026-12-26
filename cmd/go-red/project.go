package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/GrimbiXcode/Go-RED/internal/dto"
	"github.com/GrimbiXcode/Go-RED/internal/engine"
	"github.com/GrimbiXcode/Go-RED/internal/history"
	"github.com/GrimbiXcode/Go-RED/internal/state"
)

// The project (docs/PROTOCOL.md, "Versions"): versions of all flows,
// subflows, dashboards and data point definitions in a Git repository in the data directory.

const (
	projectFlows      = "flows"
	projectSubflows   = "subflows"
	projectDashboards = "dashboards"
	projectPoints     = "points"
	projectPointsFile = projectPoints + "/definitions.json"
	projectPageSize   = 50
	projectMaxMessage = 2000
	currentVersion    = "current"
)

// volatileFields are not part of a version: they change without an edit.
var volatileFields = []string{"status", "createdAt", "updatedAt", "deployedAt", "revision"}

func newProject(dir string) *history.Repo {
	return history.New(dir, projectFlows, projectSubflows, projectDashboards, projectPoints)
}

func (s *server) hasProject(w http.ResponseWriter) bool {
	if s.project == nil {
		writeError(w, http.StatusNotFound, "this server keeps no versions")
		return false
	}
	return true
}

func writeProjectError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, history.ErrNotFound):
		writeError(w, http.StatusNotFound, err.Error())
	case errors.Is(err, history.ErrNothingToCommit):
		writeError(w, http.StatusConflict, err.Error())
	case writeCodedError(w, err):
	default:
		slog.Error("project request failed", "err", err)
		writeError(w, http.StatusInternalServerError, "internal error")
	}
}

// projectFile renders a flow or subflow the same way every time, with one
// line per value, so versions compare well.
func projectFile(wire any) ([]byte, error) {
	data, err := json.Marshal(wire)
	if err != nil {
		return nil, err
	}
	var fields map[string]any
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()
	if err := decoder.Decode(&fields); err != nil {
		return nil, err
	}
	for _, field := range volatileFields {
		delete(fields, field)
	}
	var out bytes.Buffer
	encoder := json.NewEncoder(&out)
	encoder.SetEscapeHTML(false)
	encoder.SetIndent("", "  ")
	err = encoder.Encode(fields)
	return out.Bytes(), err
}

// projectSnapshot renders the current drafts.
func (s *server) projectSnapshot() (history.Snapshot, error) {
	flows, subflows := s.engine.ExportAll()
	files := history.Snapshot{}
	add := func(folder, id string, wire any) error {
		data, err := projectFile(wire)
		files[folder+"/"+id+".json"] = data
		return err
	}
	for _, f := range flows {
		if err := add(projectFlows, f.ID, dto.ToWire(f)); err != nil {
			return nil, err
		}
	}
	for _, sf := range subflows {
		if err := add(projectSubflows, sf.ID, dto.SubflowToWire(sf)); err != nil {
			return nil, err
		}
	}
	if s.dashboards == nil || s.points == nil {
		return files, nil
	}
	for _, d := range s.dashboards.List() {
		if d.Revision == 0 {
			continue // the start dashboard nobody has touched
		}
		if err := add(projectDashboards, d.ID, dto.DashboardToWire(d)); err != nil {
			return nil, err
		}
	}
	if defs := s.pointDefinitions(nil); len(defs) > 0 {
		data, err := projectFile(projectPointList{defs})
		if err != nil {
			return nil, err
		}
		files[projectPointsFile] = data
	}
	return files, nil
}

type projectPointList struct {
	Points []dto.PointDefinition `json:"points"`
}

// readProject parses the files of a version. A file that is not a flow (the
// repository can be edited elsewhere) is left out with a warning.
func readProject(files history.Snapshot) dto.ProjectContent {
	good := make(history.Snapshot, len(files))
	for path, data := range files {
		if _, err := readProjectFiles(history.Snapshot{path: data}); err != nil {
			slog.Warn("file in the project is not readable", "err", err)
			continue
		}
		good[path] = data
	}
	content, _ := readProjectFiles(good)
	return content
}

// readProjectFiles is readProject that refuses such a file.
func readProjectFiles(files history.Snapshot) (dto.ProjectContent, error) {
	content := dto.ProjectContent{Flows: []dto.Flow{}, Subflows: []dto.Subflow{}, Dashboards: []dto.Dashboard{}, Points: []dto.PointDefinition{}}
	for _, change := range history.Diff(nil, files) { // sorted by path
		folder, id := splitProjectPath(change.Path)
		data := files[change.Path]
		var err error
		switch folder {
		case projectFlows:
			flow := dto.Flow{}
			err = decodeProjectFile(data, &flow)
			flow.ID = id
			content.Flows = append(content.Flows, flow)
		case projectSubflows:
			subflow := dto.Subflow{}
			err = decodeProjectFile(data, &subflow)
			subflow.ID = id
			content.Subflows = append(content.Subflows, subflow)
		case projectDashboards:
			d := dto.Dashboard{}
			err = decodeProjectFile(data, &d)
			d.ID = id
			if d.Sections == nil {
				d.Sections = []dto.DashboardSection{}
			}
			content.Dashboards = append(content.Dashboards, d)
		case projectPoints:
			list := projectPointList{}
			if err = decodeProjectFile(data, &list); change.Path == projectPointsFile && list.Points != nil {
				content.Points = list.Points
			}
		}
		if err != nil {
			return content, invalidProjectError{change.Path, err}
		}
	}
	return content, nil
}

func versionToWire(v history.Version) dto.ProjectVersion {
	return dto.ProjectVersion{Hash: v.Hash, Parent: v.Parent, Merged: v.Merged, Message: v.Message, Author: v.Author, Time: v.Time.Format(time.RFC3339)}
}

// handleListVersions answers GET /api/project/versions?after=&head=&file=.
func (s *server) handleListVersions(w http.ResponseWriter, r *http.Request) {
	if !s.hasProject(w) {
		return
	}
	query := r.URL.Query()
	if file := query.Get("file"); file != "" && !s.project.Owns(file) {
		writeError(w, http.StatusBadRequest, "invalid file")
		return
	}
	versions, err := s.project.Log(history.LogOptions{Head: query.Get("head"), After: query.Get("after"), File: query.Get("file"), Limit: projectPageSize})
	if err != nil {
		writeProjectError(w, err)
		return
	}
	out := make([]dto.ProjectVersion, len(versions))
	for i, v := range versions {
		out[i] = versionToWire(v)
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *server) handleGetVersion(w http.ResponseWriter, r *http.Request) {
	if !s.hasProject(w) {
		return
	}
	if r.PathValue("version") == currentVersion {
		files, err := s.projectSnapshot()
		if err != nil {
			writeProjectError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, readProject(files))
		return
	}
	version, files, err := s.project.Get(r.PathValue("version"))
	if err != nil {
		writeProjectError(w, err)
		return
	}
	content := readProject(files)
	wire := versionToWire(version)
	content.Version = &wire
	writeJSON(w, http.StatusOK, content)
}

// handleSaveVersion commits the current drafts, in the name of the user.
func (s *server) handleSaveVersion(w http.ResponseWriter, r *http.Request) {
	if !s.hasProject(w) {
		return
	}
	var request dto.SaveVersionRequest
	if err := decodeJSON(w, r, &request); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	message := strings.TrimSpace(sanitizeString(request.Message))
	if message == "" || len(message) > projectMaxMessage {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("a message of up to %d bytes is required", projectMaxMessage))
		return
	}
	s.projectMu.Lock()
	defer s.projectMu.Unlock()
	files, err := s.projectSnapshot()
	if err == nil && request.Files != nil {
		files, err = s.onlyFiles(files, request.Files)
	}
	if err != nil {
		writeProjectError(w, err)
		return
	}
	version, err := s.project.Commit(history.Save{Files: files, Message: message, Author: authorOf(r)})
	if err != nil {
		writeProjectError(w, err)
		return
	}
	noteOf(r).about(version.Hash, "")
	noteOf(r).detail("message", message)
	writeJSON(w, http.StatusCreated, versionToWire(version))
}

func authorOf(r *http.Request) string {
	if id, ok := identityOf(r); ok && id.Username != "" {
		return id.Username
	}
	return "Go-RED"
}

// onlyFiles is the newest version with some files as they are now.
func (s *server) onlyFiles(now history.Snapshot, names []string) (history.Snapshot, error) {
	status, err := s.project.Status()
	if err != nil {
		return nil, err
	}
	files := history.Snapshot{}
	if status.Head != "" {
		if _, files, err = s.project.Get(status.Head); err != nil {
			return nil, err
		}
	}
	for _, name := range names {
		if data, ok := now[name]; ok {
			files[name] = data
		} else {
			delete(files, name)
		}
	}
	return files, nil
}

// handleRestoreVersion makes the draft of one flow or subflow (or a
// dashboard, which has no draft on the server) what it was in a version, creating it if it was deleted. Nodes that still exist keep
// their secrets; what runs changes with the next deploy.
func (s *server) handleRestoreVersion(w http.ResponseWriter, r *http.Request) {
	if !s.hasProject(w) {
		return
	}
	var request dto.RestoreRequest
	if err := decodeJSON(w, r, &request); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	noteOf(r).about(request.ID, "")
	noteOf(r).detail("kind", request.Kind)
	noteOf(r).detail("version", request.Version)
	p := permissionOf(r)
	if request.Kind == "flow" && !s.mayDevelop(p, request.ID) || request.Kind == "subflow" && !p.Develop().All || request.Kind == "dashboard" && !mayPublish(p) {
		s.deny(w, r)
		return
	}
	_, files, err := s.project.Get(request.Version)
	if err != nil {
		writeProjectError(w, err)
		return
	}
	content := readProject(files)
	s.projectMu.Lock()
	defer s.projectMu.Unlock()
	switch request.Kind {
	case "flow":
		for _, flow := range content.Flows {
			if flow.ID == request.ID {
				s.restoreFlow(w, flow)
				return
			}
		}
	case "subflow":
		for _, subflow := range content.Subflows {
			if subflow.ID == request.ID {
				s.restoreSubflow(w, subflow)
				return
			}
		}
	case "dashboard":
		for _, d := range content.Dashboards {
			if d.ID == request.ID {
				s.restoreDashboard(w, d, content.Points)
				return
			}
		}
	default:
		writeError(w, http.StatusBadRequest, "kind must be flow, subflow or dashboard")
		return
	}
	writeError(w, http.StatusNotFound, "the version does not have this "+request.Kind)
}

func (s *server) restoreFlow(w http.ResponseWriter, wire dto.Flow) {
	if err := s.putFlow(wire); err != nil {
		writeEngineError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *server) restoreSubflow(w http.ResponseWriter, wire dto.Subflow) {
	if err := s.putSubflow(wire); err != nil {
		writeEngineError(w, err)
		return
	}
	s.notify.SubflowsChanged()
	w.WriteHeader(http.StatusNoContent)
}

// putFlow makes the draft of a flow what it is in a version.
func (s *server) putFlow(wire dto.Flow) error {
	parked := s.parkedSecrets(state.FlowSecrets(wire.ID), wire.Nodes)
	fill := func(f *engine.Flow) {
		old := f.Nodes
		f.Name = sanitizeString(wire.Name)
		f.Config.Environment = map[string]string{}
		dto.PopulateFromWire(f, wire)
		f.Description = sanitizeString(f.Description)
		s.fillSecrets(old, f.Nodes, parked)
	}
	_, err := s.engine.UpdateFlow(wire.ID, func(f *engine.Flow) error {
		fill(f)
		return nil
	})
	if errors.Is(err, engine.ErrFlowNotFound) {
		flow := engine.NewFlow(wire.ID, wire.Name)
		flow.Order = wire.Order
		fill(flow)
		err = s.engine.AddFlow(flow)
	}
	if err != nil {
		return err
	}
	s.unpark(state.FlowSecrets(wire.ID), parked)
	s.notify.FlowChanged(wire.ID)
	return nil
}

func (s *server) putSubflow(wire dto.Subflow) error {
	parked := s.parkedSecrets(state.SubflowSecrets(wire.ID), wire.Nodes)
	next := dto.SubflowFromWire(wire)
	sanitizeSubflow(next)
	_, err := s.engine.UpdateSubflow(wire.ID, func(sf *engine.Subflow) error {
		s.fillSecrets(sf.Nodes, next.Nodes, parked)
		dto.ReplaceSubflow(sf, next)
		return nil
	})
	if errors.Is(err, engine.ErrSubflowNotFound) {
		s.fillSecrets(nil, next.Nodes, parked)
		_, err = s.engine.CreateSubflow(next)
	}
	if err != nil {
		return err
	}
	s.unpark(state.SubflowSecrets(wire.ID), parked)
	return nil
}
