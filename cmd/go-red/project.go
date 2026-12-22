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
	content := dto.ProjectContent{Flows: []dto.Flow{}, Subflows: []dto.Subflow{}, Dashboards: []dto.Dashboard{}, Points: []dto.PointDefinition{}}
	for _, change := range history.Diff(nil, files) { // sorted by path
		folder, name, _ := strings.Cut(change.Path, "/")
		id, ok := strings.CutSuffix(name, ".json")
		if !ok || engine.ValidateFlowID(id) != nil {
			continue
		}
		var err error
		switch folder {
		case projectFlows:
			flow := dto.Flow{}
			if err = json.Unmarshal(files[change.Path], &flow); err == nil {
				flow.ID = id
				content.Flows = append(content.Flows, flow)
			}
		case projectSubflows:
			subflow := dto.Subflow{}
			if err = json.Unmarshal(files[change.Path], &subflow); err == nil {
				subflow.ID = id
				content.Subflows = append(content.Subflows, subflow)
			}
		case projectDashboards:
			d := dto.Dashboard{}
			if err = json.Unmarshal(files[change.Path], &d); err == nil {
				d.ID = id
				if d.Sections == nil {
					d.Sections = []dto.DashboardSection{}
				}
				content.Dashboards = append(content.Dashboards, d)
			}
		case projectPoints:
			list := projectPointList{}
			if err = json.Unmarshal(files[change.Path], &list); err == nil && change.Path == projectPointsFile && list.Points != nil {
				content.Points = list.Points
			}
		}
		if err != nil {
			slog.Warn("file in the project is not readable", "file", change.Path, "err", err)
		}
	}
	return content
}

func versionToWire(v history.Version) dto.ProjectVersion {
	return dto.ProjectVersion{Hash: v.Hash, Parent: v.Parent, Message: v.Message, Author: v.Author, Time: v.Time.Format(time.RFC3339)}
}

// handleListVersions answers GET /api/project/versions?after=.
func (s *server) handleListVersions(w http.ResponseWriter, r *http.Request) {
	if !s.hasProject(w) {
		return
	}
	versions, err := s.project.Log(r.URL.Query().Get("after"), projectPageSize)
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
	author := "Go-RED"
	if id, ok := identityOf(r); ok && id.Username != "" {
		author = id.Username
	}
	files, err := s.projectSnapshot()
	if err != nil {
		writeProjectError(w, err)
		return
	}
	version, err := s.project.Commit(files, message, author)
	if err != nil {
		writeProjectError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, versionToWire(version))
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
	_, files, err := s.project.Get(request.Version)
	if err != nil {
		writeProjectError(w, err)
		return
	}
	content := readProject(files)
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
	fill := func(f *engine.Flow) {
		old := f.Nodes
		f.Name = sanitizeString(wire.Name)
		f.Config.Environment = map[string]string{}
		dto.PopulateFromWire(f, wire)
		f.Description = sanitizeString(f.Description)
		s.engine.KeepSecrets(old, f.Nodes)
	}
	_, err := s.engine.UpdateFlow(wire.ID, func(f *engine.Flow) error {
		fill(f)
		return nil
	})
	if errors.Is(err, engine.ErrFlowNotFound) {
		flow := engine.NewFlow(wire.ID, wire.Name)
		fill(flow)
		err = s.engine.AddFlow(flow)
	}
	if err != nil {
		writeEngineError(w, err)
		return
	}
	s.notify.FlowChanged(wire.ID)
	w.WriteHeader(http.StatusNoContent)
}

func (s *server) restoreSubflow(w http.ResponseWriter, wire dto.Subflow) {
	next := dto.SubflowFromWire(wire)
	sanitizeSubflow(next)
	_, err := s.engine.UpdateSubflow(wire.ID, func(sf *engine.Subflow) error {
		s.engine.KeepSecrets(sf.Nodes, next.Nodes)
		dto.ReplaceSubflow(sf, next)
		return nil
	})
	if errors.Is(err, engine.ErrSubflowNotFound) {
		_, err = s.engine.CreateSubflow(next)
	}
	if err != nil {
		writeEngineError(w, err)
		return
	}
	s.notify.SubflowsChanged()
	w.WriteHeader(http.StatusNoContent)
}
