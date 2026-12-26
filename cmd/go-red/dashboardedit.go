package main

import (
	"fmt"
	"log/slog"
	"net/http"
	"strings"

	"github.com/GrimbiXcode/Go-RED/internal/dashboard"
	"github.com/GrimbiXcode/Go-RED/internal/dto"
	"github.com/GrimbiXcode/Go-RED/internal/engine"
	"github.com/GrimbiXcode/Go-RED/internal/points"
)

// Building dashboards (docs/PROTOCOL.md, "Editing dashboards"). The draft
// lives in the browser; the server only sees what is published.

const dashboardExportType = "go-red-dashboard"

func cleanText(s string) string { return strings.TrimSpace(sanitizeString(s)) }

// cleanDashboard returns the name and sections of a request.
func cleanDashboard(name string, sections []dto.DashboardSection) (string, []dashboard.Section) {
	out := dto.SectionsFromWire(sections)
	for i := range out {
		out[i].Name = cleanText(out[i].Name)
		for _, t := range out[i].Tiles {
			// The HTML stays as it is: the page runs it in a sandbox.
			if t.Custom != nil {
				t.Custom.Name = cleanText(t.Custom.Name)
			}
		}
	}
	return cleanText(name), out
}

func (s *server) handleCreateDashboard(w http.ResponseWriter, r *http.Request) {
	if !s.hasDashboards(w) {
		return
	}
	var body dto.DashboardRequest
	if err := decodeJSON(w, r, &body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	name, sections := cleanDashboard(body.Name, body.Sections)
	if name == "" {
		writeError(w, http.StatusBadRequest, "a name is required")
		return
	}
	d, err := s.dashboards.Create("", name, sections)
	if err != nil {
		writeDashboardError(w, err)
		return
	}
	noteOf(r).about(d.ID, d.Name)
	writeJSON(w, http.StatusCreated, dto.DashboardToWire(d))
}

func (s *server) handlePublishDashboard(w http.ResponseWriter, r *http.Request) {
	if !s.hasDashboards(w) {
		return
	}
	var body dto.DashboardRequest
	if err := decodeJSON(w, r, &body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	name, sections := cleanDashboard(body.Name, body.Sections)
	d, err := s.dashboards.Publish(r.PathValue("id"), body.Revision, name, sections)
	if err != nil {
		writeDashboardError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, dto.DashboardToWire(d))
}

func (s *server) handleDeleteDashboard(w http.ResponseWriter, r *http.Request) {
	if !s.hasDashboards(w) {
		return
	}
	id := r.PathValue("id")
	if err := s.dashboards.Delete(id); err != nil {
		writeDashboardError(w, err)
		return
	}
	if s.auth != nil {
		if err := s.auth.devices.ForgetDashboard(id); err != nil {
			slog.Error("devices keep the rights for a deleted dashboard", "dashboard", id, "err", err)
		}
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *server) handleExportDashboard(w http.ResponseWriter, r *http.Request) {
	if !s.hasDashboards(w) {
		return
	}
	d, err := s.dashboards.Get(r.PathValue("id"))
	if err != nil {
		writeDashboardError(w, err)
		return
	}
	w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=dashboard-%s.json", d.ID))
	writeJSON(w, http.StatusOK, dto.DashboardExport{
		Type: dashboardExportType, SchemaVersion: dashboard.SchemaVersion,
		Dashboard: dto.DashboardToWire(d), Points: s.pointDefinitions(append([]string{}, d.Points()...)),
	})
}

// pointDefinitions returns the definitions of these points; of all for nil.
func (s *server) pointDefinitions(paths []string) []dto.PointDefinition {
	out := []dto.PointDefinition{}
	if s.points == nil {
		return out
	}
	for _, d := range s.points.Definitions(paths) {
		out = append(out, dto.DefinitionToWire(d))
	}
	return out
}

// importPoints defines the points that are missing and never changes one.
func (s *server) importPoints(defs []dto.PointDefinition) (created, kept []string, err error) {
	if s.points == nil {
		return []string{}, []string{}, nil
	}
	list := make([]points.Definition, len(defs))
	for i, d := range defs {
		cleanPoint(&d)
		list[i] = dto.PointFromWire(d)
	}
	return s.points.Import(list)
}

// handleImportDashboard adds an exported dashboard as a new one.
func (s *server) handleImportDashboard(w http.ResponseWriter, r *http.Request) {
	if !s.hasDashboards(w) {
		return
	}
	var body dto.DashboardExport
	if err := decodeJSON(w, r, &body); err != nil || body.Type != dashboardExportType {
		writeError(w, http.StatusBadRequest, "this is not an exported dashboard")
		return
	}
	if body.SchemaVersion > dashboard.SchemaVersion {
		writeError(w, http.StatusBadRequest, "the dashboard was exported by a newer Go-RED")
		return
	}
	name, sections := cleanDashboard(body.Dashboard.Name, body.Dashboard.Sections)
	if name == "" {
		name = "Dashboard"
	}
	// Checked first, so a dashboard that is refused leaves no points behind.
	if err := dashboard.Check(name, sections); err != nil {
		writeDashboardError(w, err)
		return
	}
	created, kept, err := s.importPoints(body.Points)
	if err != nil {
		writeDashboardError(w, err)
		return
	}
	wanted := body.Dashboard.ID
	if wanted == dashboard.HomeID {
		wanted = "" // home-2 says less than the name
	}
	d, err := s.dashboards.Create(wanted, name, sections)
	if err != nil {
		writeDashboardError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, dto.DashboardImport{Dashboard: dto.DashboardToWire(d), Created: created, Kept: kept})
}

// restoreDashboard publishes a dashboard as it was in a version, with the
// points of that time that are gone now.
func (s *server) restoreDashboard(w http.ResponseWriter, wire dto.Dashboard, defs []dto.PointDefinition) {
	if !s.hasDashboards(w) {
		return
	}
	name, sections := cleanDashboard(wire.Name, wire.Sections)
	old := dashboard.Dashboard{ID: wire.ID, Name: name, Sections: sections}
	if err := dashboard.Check(name, sections); err != nil {
		writeDashboardError(w, err)
		return
	}
	shown := map[string]bool{}
	for _, p := range old.Points() {
		shown[p] = true
	}
	var used []dto.PointDefinition
	for _, d := range defs {
		if shown[d.Path] {
			used = append(used, d)
		}
	}
	if _, _, err := s.importPoints(used); err != nil {
		writeDashboardError(w, err)
		return
	}
	if _, err := s.dashboards.Restore(old); err != nil {
		writeDashboardError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// pointNodeTypes are the nodes that belong to a data point (config "path").
var pointNodeTypes = []string{"point", "command"}

func pointOfNode(n *engine.Node) string {
	path, _ := n.Config["path"].(string)
	return strings.TrimSpace(path)
}

// pointsOfNodes returns the points that these nodes use.
func pointsOfNodes(groups ...map[string]*engine.Node) []string {
	paths := []string{}
	for _, nodes := range groups {
		for _, n := range nodes {
			if path := pointOfNode(n); path != "" && (n.Type == pointNodeTypes[0] || n.Type == pointNodeTypes[1]) {
				paths = append(paths, path)
			}
		}
	}
	return paths
}

// handlePointUsage answers GET /api/point-usage: every point, also one that
// only a node or a dashboard names, with what uses it.
func (s *server) handlePointUsage(w http.ResponseWriter, _ *http.Request) {
	if !s.hasDashboards(w) {
		return
	}
	out := []dto.PointUsage{}
	index := map[string]int{}
	use := func(path string) *dto.PointUsage {
		i, ok := index[path]
		if !ok {
			i = len(out)
			index[path] = i
			out = append(out, dto.PointUsage{Path: path, Nodes: []dto.PointNode{}, Dashboards: []dto.DashboardSummary{}})
		}
		return &out[i]
	}
	for _, p := range s.points.List() {
		use(p.Path)
	}
	for _, n := range s.engine.NodesOfType(pointNodeTypes...) {
		if path := pointOfNode(n.Node); path != "" {
			u := use(path)
			u.Nodes = append(u.Nodes, dto.PointNode{
				FlowID: n.Container.ID, FlowName: n.Container.Name, Subflow: n.Container.Subflow,
				NodeID: n.Node.ID, NodeName: n.Node.Name, NodeType: n.Node.Type,
			})
		}
	}
	for _, d := range s.dashboards.List() {
		for _, path := range d.Points() {
			u := use(path)
			u.Dashboards = append(u.Dashboards, summaryOf(d))
		}
	}
	writeJSON(w, http.StatusOK, out)
}

func summaryOf(d dashboard.Dashboard) dto.DashboardSummary {
	out := dto.DashboardSummary{ID: d.ID, Name: d.Name}
	for _, sec := range d.Sections {
		out.Tiles += len(sec.Tiles)
	}
	return out
}
