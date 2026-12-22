package main

import (
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/GrimbiXcode/Go-RED/internal/dashboard"
	"github.com/GrimbiXcode/Go-RED/internal/dto"
)

func TestEditDashboards(t *testing.T) {
	_, h := newTestServerWith(t, dashboardOptions(t))
	server := httptest.NewServer(h)
	defer server.Close()

	assert.Equal(t, http.StatusBadRequest, do(t, h, "POST", "/api/dashboards", dto.DashboardRequest{Name: " "}).Code)
	w := do(t, h, "POST", "/api/dashboards", dto.DashboardRequest{Name: "Garage"})
	require.Equal(t, http.StatusCreated, w.Code)
	var d dto.Dashboard
	decodeBody(t, w, &d)
	assert.Equal(t, "garage", d.ID)

	conn, _, err := dialLive(t, server, "garage", nil)
	require.NoError(t, err)
	readLive(t, conn)
	body := dto.DashboardRequest{Name: "Garage", Revision: d.Revision, Sections: []dto.DashboardSection{
		{ID: "s", Name: "Door\x00", Tiles: []dto.DashboardTile{{ID: "t", Point: "garage/door", Size: dashboard.SizeWide, View: dashboard.ViewValue, First: true}}},
	}}
	w = do(t, h, "PUT", "/api/dashboards/garage", body)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	m := readLive(t, conn)
	require.NotNil(t, m.Dashboard, "open pages get the published dashboard")
	assert.Equal(t, "Door", m.Dashboard.Sections[0].Name)
	assert.True(t, m.Dashboard.Sections[0].Tiles[0].First)
	assert.Equal(t, http.StatusConflict, do(t, h, "PUT", "/api/dashboards/garage", body).Code, "somebody else was faster")
	assert.Equal(t, http.StatusNotFound, do(t, h, "PUT", "/api/dashboards/nope", body).Code)

	// The export brings its points along; the import keeps what is there.
	point := map[string]any{"path": "garage/door", "name": "Door", "range": map[string]any{"min": 0, "max": 10}}
	require.Equal(t, http.StatusCreated, do(t, h, "POST", "/api/points", point).Code)
	var export dto.DashboardExport
	decodeBody(t, do(t, h, "GET", "/api/dashboards/garage/export", nil), &export)
	require.Len(t, export.Points, 1)
	assert.Equal(t, 10.0, export.Points[0].Range.Max)
	export.Points[0].Name = "Other"
	export.Points = append(export.Points, dto.PointDefinition{Path: "garage/light"})
	w = do(t, h, "POST", "/api/dashboards/import", export)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var imported dto.DashboardImport
	decodeBody(t, w, &imported)
	assert.Equal(t, "garage-2", imported.Dashboard.ID)
	assert.Equal(t, []string{"garage/light"}, imported.Created)
	assert.Equal(t, []string{"garage/door"}, imported.Kept)
	export.SchemaVersion++
	assert.Equal(t, http.StatusBadRequest, do(t, h, "POST", "/api/dashboards/import", export).Code)
	assert.Equal(t, http.StatusBadRequest, do(t, h, "POST", "/api/dashboards/import", map[string]any{"nodes": 1}).Code)

	assert.Equal(t, http.StatusBadRequest, do(t, h, "DELETE", "/api/dashboards/home", nil).Code)
	assert.Equal(t, http.StatusNoContent, do(t, h, "DELETE", "/api/dashboards/garage", nil).Code)
	// Open pages lose their connection and then find the dashboard gone.
	require.NoError(t, conn.SetReadDeadline(time.Now().Add(5*time.Second)))
	for err = nil; err == nil; {
		_, _, err = conn.ReadMessage()
	}
	var timeout net.Error
	assert.False(t, errors.As(err, &timeout) && timeout.Timeout(), "%v", err)
}

func TestPointUsageAndFlowExport(t *testing.T) {
	_, h := newTestServerWith(t, dashboardOptions(t))
	createFlow(t, h, "house", "House")
	putFlow(t, h, "house", map[string]any{
		"p": map[string]any{"id": "p", "type": "point", "name": "Report", "config": map[string]any{"path": "lamp"}},
	})
	require.Equal(t, http.StatusCreated, do(t, h, "POST", "/api/points", map[string]any{"path": "lamp", "unit": "W"}).Code)
	require.Equal(t, http.StatusCreated, do(t, h, "POST", "/api/points", map[string]any{"path": "unused"}).Code)
	require.Equal(t, http.StatusOK, do(t, h, "POST", "/api/dashboards/home/tiles", dto.AddTileRequest{Point: "lamp"}).Code)

	var usage []dto.PointUsage
	decodeBody(t, do(t, h, "GET", "/api/point-usage", nil), &usage)
	require.Len(t, usage, 2)
	assert.Equal(t, "lamp", usage[0].Path)
	require.Len(t, usage[0].Nodes, 1)
	assert.Equal(t, "House", usage[0].Nodes[0].FlowName)
	assert.Equal(t, "home", usage[0].Dashboards[0].ID)
	assert.Empty(t, usage[1].Nodes)

	export := map[string]any{}
	decodeBody(t, do(t, h, "GET", "/api/flows/house/export", nil), &export)
	require.Len(t, export["points"], 1)
	require.Equal(t, http.StatusNoContent, do(t, h, "DELETE", "/api/points/lamp", nil).Code)
	var result struct {
		Points struct{ Created, Kept []string }
	}
	w := do(t, h, "POST", "/api/flows/import", export)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	decodeBody(t, w, &result)
	assert.Equal(t, []string{"lamp"}, result.Points.Created)
}

func TestVersionsOfDashboards(t *testing.T) {
	opts := dashboardOptions(t)
	opts.Project = newProject(t.TempDir())
	_, h := newTestServerWith(t, opts)
	require.Equal(t, http.StatusCreated, do(t, h, "POST", "/api/points", map[string]any{"path": "lamp", "unit": "W"}).Code)
	require.Equal(t, http.StatusOK, do(t, h, "POST", "/api/dashboards/home/tiles", dto.AddTileRequest{Point: "lamp"}).Code)
	var version dto.ProjectVersion
	w := do(t, h, "POST", "/api/project/versions", dto.SaveVersionRequest{Message: "first"})
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	decodeBody(t, w, &version)
	assert.Equal(t, http.StatusConflict, do(t, h, "POST", "/api/project/versions", dto.SaveVersionRequest{Message: "same"}).Code)

	require.Equal(t, http.StatusOK, do(t, h, "PUT", "/api/dashboards/home", dto.DashboardRequest{Revision: 1}).Code)
	require.Equal(t, http.StatusNoContent, do(t, h, "DELETE", "/api/points/lamp", nil).Code)
	var content dto.ProjectContent
	decodeBody(t, do(t, h, "GET", "/api/project/versions/"+version.Hash, nil), &content)
	require.Len(t, content.Dashboards, 1)
	require.Len(t, content.Points, 1)

	w = do(t, h, "POST", "/api/project/restore", dto.RestoreRequest{Version: version.Hash, Kind: "dashboard", ID: "home"})
	require.Equal(t, http.StatusNoContent, w.Code, w.Body.String())
	var d dto.Dashboard
	decodeBody(t, do(t, h, "GET", "/api/dashboards/home", nil), &d)
	assert.Equal(t, 3, d.Revision)
	assert.Equal(t, "lamp", d.Sections[0].Tiles[0].Point)
	var p dto.PointState
	decodeBody(t, do(t, h, "GET", "/api/points/lamp", nil), &p)
	assert.Equal(t, "W", p.Definition.Unit, "the point came back too")
}
