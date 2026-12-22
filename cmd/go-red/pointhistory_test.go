package main

import (
	"net/http"
	"net/url"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/GrimbiXcode/Go-RED/internal/dto"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
	"github.com/GrimbiXcode/Go-RED/internal/state"
	"github.com/GrimbiXcode/Go-RED/internal/timeline"
)

func historyOptions(t *testing.T) routerOptions {
	t.Helper()
	opts := dashboardOptions(t)
	data, err := state.OpenDataDir(t.TempDir())
	require.NoError(t, err)
	opts.History, err = timeline.Open(data)
	require.NoError(t, err)
	t.Cleanup(func() { _ = opts.History.Close() })
	opts.Points.SetHistory(opts.History)
	return opts
}

func TestPointHistory(t *testing.T) {
	opts := historyOptions(t)
	_, h := newTestServerWith(t, opts)

	for path, body := range map[string]map[string]any{
		"hall/temp":  {"history": 30},
		"hall/light": {"history": 1},
		"hall/other": {},
	} {
		body["path"] = path
		require.Equal(t, http.StatusCreated, do(t, h, "POST", "/api/points", body).Code)
	}
	assert.Equal(t, http.StatusBadRequest, do(t, h, "POST", "/api/points", map[string]any{"path": "x", "history": 367}).Code)
	src := registry.PointSource{FlowID: "f", NodeID: "n"}
	for path, value := range map[string]any{"hall/temp": 21.5, "hall/light": true, "hall/other": 1.0} {
		opts.Points.AttachPoint(path, src)
		require.NoError(t, opts.Points.WritePoint(path, value, src))
	}
	get := func(path string) (out dto.PointHistory) {
		w := do(t, h, "GET", path, nil)
		require.Equal(t, http.StatusOK, w.Code, w.Body.String())
		decodeBody(t, w, &out)
		return out
	}
	temp := get("/api/point-history/hall/temp?hours=720&buckets=100")
	require.NotEmpty(t, temp.Times)
	assert.Equal(t, 21.5, *temp.Mean[0])
	assert.Len(t, temp.Max, len(temp.Times))
	assert.NotNil(t, get("/api/point-history/hall/light").Spans)
	assert.Empty(t, get("/api/point-history/hall/other").Times, "nobody asked to keep it")

	// Through a dashboard only what it shows.
	path := "/api/dashboards/home/history?point=" + url.QueryEscape("hall/temp")
	assert.Equal(t, http.StatusNotFound, do(t, h, "GET", path, nil).Code)
	require.Equal(t, http.StatusOK, do(t, h, "POST", "/api/dashboards/home/tiles", dto.AddTileRequest{Point: "hall/temp"}).Code)
	assert.NotEmpty(t, get(path).Times)
	for _, bad := range []string{"&hours=0", "&hours=99999", "&buckets=x"} {
		assert.Equal(t, http.StatusBadRequest, do(t, h, "GET", path+bad, nil).Code, bad)
	}
	assert.Equal(t, http.StatusNotFound, do(t, h, "GET", "/api/point-history/nope", nil).Code)

	// The history goes with the point.
	require.Equal(t, http.StatusNoContent, do(t, h, "DELETE", "/api/points/hall/temp", nil).Code)
	require.Equal(t, http.StatusCreated, do(t, h, "POST", "/api/points", map[string]any{"path": "hall/temp", "kind": "number", "history": 30}).Code)
	assert.Empty(t, get("/api/point-history/hall/temp").Times)
}
