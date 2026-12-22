package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/gorilla/websocket"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/GrimbiXcode/Go-RED/internal/adminauth"
	"github.com/GrimbiXcode/Go-RED/internal/dashboard"
	"github.com/GrimbiXcode/Go-RED/internal/dto"
	"github.com/GrimbiXcode/Go-RED/internal/notices"
	"github.com/GrimbiXcode/Go-RED/internal/points"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
	"github.com/GrimbiXcode/Go-RED/internal/state"
)

func dashboardOptions(t *testing.T) routerOptions {
	t.Helper()
	data, err := state.OpenDataDir(t.TempDir())
	require.NoError(t, err)
	m, err := points.Open(data)
	require.NoError(t, err)
	d, err := dashboard.Open(data)
	require.NoError(t, err)
	return routerOptions{Points: m, Notices: notices.NewManager(), Dashboards: d}
}

func dialLive(t *testing.T, server *httptest.Server, id string, header http.Header, protocols ...string) (*websocket.Conn, *http.Response, error) {
	t.Helper()
	dialer := websocket.Dialer{Subprotocols: protocols, HandshakeTimeout: 5 * time.Second}
	conn, res, err := dialer.Dial("ws"+strings.TrimPrefix(server.URL, "http")+"/api/dashboards/"+id+"/live", header)
	if err == nil {
		t.Cleanup(func() { conn.Close() })
	}
	return conn, res, err
}

func readLive(t *testing.T, conn *websocket.Conn) dto.LiveMessage {
	t.Helper()
	require.NoError(t, conn.SetReadDeadline(time.Now().Add(5*time.Second)))
	var m dto.LiveMessage
	require.NoError(t, conn.ReadJSON(&m))
	return m
}

func TestPointsAPI(t *testing.T) {
	_, h := newTestServerWith(t, dashboardOptions(t))
	def := map[string]any{"path": "room/temp", "name": " Temperature\x00 ", "kind": "number", "limits": map[string]any{"warnHigh": 26}}
	assert.Equal(t, http.StatusCreated, do(t, h, "POST", "/api/points", def).Code)
	assert.Equal(t, http.StatusConflict, do(t, h, "POST", "/api/points", def).Code)
	assert.Equal(t, http.StatusBadRequest, do(t, h, "POST", "/api/points", map[string]any{"path": "a//b"}).Code)
	assert.Equal(t, http.StatusBadRequest, do(t, h, "PUT", "/api/points/room/temp", map[string]any{"kind": "gauge"}).Code)

	var p dto.PointState
	decodeBody(t, do(t, h, "GET", "/api/points/room/temp", nil), &p)
	assert.Equal(t, "Temperature", p.Name)
	assert.Nil(t, p.Value)
	assert.False(t, p.Active)
	assert.Equal(t, http.StatusOK, do(t, h, "PUT", "/api/points/room/temp", map[string]any{"kind": "text"}).Code)
	assert.Equal(t, http.StatusNoContent, do(t, h, "DELETE", "/api/points/room/temp", nil).Code)
	assert.Equal(t, http.StatusNotFound, do(t, h, "GET", "/api/points/room/temp", nil).Code)
	assert.JSONEq(t, "[]", do(t, h, "GET", "/api/points", nil).Body.String())

	_, without := newTestServer(t)
	assert.Equal(t, http.StatusNotFound, do(t, without, "GET", "/api/points", nil).Code)
	assert.Equal(t, http.StatusNotFound, do(t, without, "GET", "/api/dashboards/home/live", nil).Code)
}

func TestDashboardShowsWhatAFlowWrites(t *testing.T) {
	e, h := newTestServerWith(t, dashboardOptions(t))
	server := httptest.NewServer(h)
	defer server.Close()
	createFlow(t, h, "house", "House")
	putFlow(t, h, "house", map[string]any{"p": map[string]any{"id": "p", "type": "point", "name": "Write", "config": map[string]any{"path": "room/temp"}}})

	conn, _, err := dialLive(t, server, "home", nil)
	require.NoError(t, err)
	m := readLive(t, conn)
	assert.Equal(t, dto.LiveSnapshot, m.Type)
	assert.Empty(t, m.Points)

	require.Equal(t, http.StatusCreated, do(t, h, "POST", "/api/points", map[string]any{"path": "room/temp", "limits": map[string]any{"warnHigh": 26}, "expectedEvery": 10}).Code)
	w := do(t, h, "POST", "/api/dashboards/home/tiles", dto.AddTileRequest{Point: "room/temp", Section: "House"})
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	m = readLive(t, conn)
	assert.Equal(t, dto.LiveSnapshot, m.Type, "an open page gets the new tile")
	require.Len(t, m.Points, 1)
	assert.False(t, m.Points[0].Active)

	// next skips messages until one matches: a deploy and a write may
	// arrive together or apart.
	next := func(ok func(dto.PointState) bool) dto.PointState {
		for {
			if m := readLive(t, conn); ok(m.Points[0]) {
				return m.Points[0]
			}
		}
	}
	require.NoError(t, e.DeployFlow("house"))
	next(func(p dto.PointState) bool { return p.Active })
	require.NoError(t, e.InjectMessage("house", "p", registry.Msg{"payload": 27.5}))
	p := next(func(p dto.PointState) bool { return p.Value != nil })
	assert.Equal(t, 27.5, p.Value)
	assert.Equal(t, points.LevelWarning, p.Level)
	assert.Equal(t, 26.0, *p.Limit)
	assert.Equal(t, 15.0, p.StaleAfter)
	assert.Equal(t, "House", p.Source.FlowName)
	assert.Equal(t, "Write", p.Source.NodeName)

	require.NoError(t, e.Undeploy("house"))
	p = next(func(p dto.PointState) bool { return !p.Active })
	assert.Equal(t, 27.5, p.Value, "the last value stays, marked as stopped")

	var d dto.Dashboard
	decodeBody(t, do(t, h, "GET", "/api/dashboards/home", nil), &d)
	assert.Equal(t, http.StatusNoContent, do(t, h, "DELETE", "/api/dashboards/home/tiles/"+d.Sections[0].Tiles[0].ID, nil).Code)
	assert.Empty(t, readLive(t, conn).Dashboard.Sections)
	assert.Equal(t, http.StatusNotFound, do(t, h, "GET", "/api/dashboards/nope", nil).Code)
	_, res, err := dialLive(t, server, "nope", nil)
	require.Error(t, err)
	assert.Equal(t, http.StatusNotFound, res.StatusCode)
}

// A burst reaches the browser as a few messages that end with the newest
// value.
func TestLiveSocketCoalesces(t *testing.T) {
	opts := dashboardOptions(t)
	_, h := newTestServerWith(t, opts)
	server := httptest.NewServer(h)
	defer server.Close()
	_, err := opts.Dashboards.AddTile("home", "S", "p", "")
	require.NoError(t, err)
	conn, _, err := dialLive(t, server, "home", nil)
	require.NoError(t, err)
	readLive(t, conn)
	start := time.Now()
	for i := 0; time.Since(start) < time.Second; i++ {
		require.NoError(t, opts.Points.WritePoint("p", i, registry.PointSource{}))
	}
	require.NoError(t, opts.Points.WritePoint("p", "last", registry.PointSource{}))
	messages := 0
	for {
		messages++
		if readLive(t, conn).Points[0].Value == "last" {
			break
		}
	}
	assert.LessOrEqual(t, messages, 7, "at most five a second")
}

func TestDashboardAccess(t *testing.T) {
	opts := dashboardOptions(t)
	opts.AuthToken = "secret"
	hash, err := testHash("pw")
	require.NoError(t, err)
	opts.Users, err = adminauth.NewUsers([]adminauth.User{{Username: "reader", PasswordHash: hash, Permission: adminauth.PermissionRead}})
	require.NoError(t, err)
	opts.Sessions, err = adminauth.OpenSessions("", time.Hour)
	require.NoError(t, err)
	_, h := newTestServerWith(t, opts)
	server := httptest.NewServer(h)
	defer server.Close()

	_, res, err := dialLive(t, server, "home", nil)
	require.Error(t, err)
	assert.Equal(t, http.StatusUnauthorized, res.StatusCode)
	conn, _, err := dialLive(t, server, "home", nil, "gored", tokenSubprotocolPrefix+"secret")
	require.NoError(t, err)
	assert.Equal(t, "gored", conn.Subprotocol())
	readLive(t, conn)
	_, res, err = dialLive(t, server, "home", http.Header{"Origin": {"https://evil.example"}}, "gored", tokenSubprotocolPrefix+"secret")
	require.Error(t, err)
	assert.Equal(t, http.StatusForbidden, res.StatusCode)

	// The token in the address is for sockets only.
	assert.Equal(t, http.StatusUnauthorized, do(t, h, "GET", "/api/dashboards/home?access_token=secret", nil).Code)

	token, _, err := opts.Sessions.Create("reader", adminauth.PermissionRead)
	require.NoError(t, err)
	as := func(method, path string) int {
		req := httptest.NewRequest(method, path, strings.NewReader("{}"))
		req.Header.Set("Authorization", "Bearer "+token)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		return w.Code
	}
	assert.Equal(t, http.StatusOK, as("GET", "/api/dashboards/home"))
	for _, write := range [][2]string{{"POST", "/api/points"}, {"PUT", "/api/points/a"}, {"DELETE", "/api/points/a"}, {"POST", "/api/dashboards/home/tiles"}, {"DELETE", "/api/dashboards/home/tiles/x"}} {
		assert.Equal(t, http.StatusForbidden, as(write[0], write[1]), write)
	}
}

func TestDashboardPage(t *testing.T) {
	h := spaHandler(fstest.MapFS{"index.html": {Data: []byte("editor")}, "dashboard.html": {Data: []byte("dashboard")}})
	for path, want := range map[string]string{"/d": "dashboard", "/d/home": "dashboard", "/d/": "dashboard", "/": "editor", "/demo": "editor", "/flow/d": "editor"} {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, nil))
		assert.Equal(t, want, w.Body.String(), path)
		// Keeps custom tiles from leading their frame to another address.
		assert.Equal(t, want == "dashboard", strings.Contains(w.Header().Get("Content-Security-Policy"), "frame-src 'none'"), path)
	}
}

func TestOperate(t *testing.T) {
	e, h := newTestServerWith(t, dashboardOptions(t))
	server := httptest.NewServer(h)
	defer server.Close()
	createFlow(t, h, "house", "House")
	putFlow(t, h, "house", map[string]any{
		"c": map[string]any{"id": "c", "type": "command", "name": "Lamp", "config": map[string]any{"path": "lamp"}},
		"p": map[string]any{"id": "p", "type": "point", "name": "Report", "config": map[string]any{"path": "lamp"}},
	})
	operate := func(body map[string]any) *httptest.ResponseRecorder {
		return do(t, h, "POST", "/api/dashboards/home/commands", body)
	}
	on := map[string]any{"point": "lamp", "value": true}
	assert.Equal(t, http.StatusNotFound, operate(on).Code, "not on this dashboard")
	require.Equal(t, http.StatusCreated, do(t, h, "POST", "/api/points", map[string]any{"path": "lamp", "control": map[string]any{"kind": "switch", "timeout": 60}}).Code)
	require.Equal(t, http.StatusOK, do(t, h, "POST", "/api/dashboards/home/tiles", dto.AddTileRequest{Point: "lamp"}).Code)
	assert.Equal(t, http.StatusConflict, operate(on).Code, "the flow does not run")

	require.NoError(t, e.DeployFlow("house"))
	state := func() (p dto.PointState) {
		decodeBody(t, do(t, h, "GET", "/api/points/lamp", nil), &p)
		return p
	}
	require.Eventually(t, func() bool { return state().Listening }, 2*time.Second, 5*time.Millisecond)

	assert.Equal(t, http.StatusBadRequest, operate(map[string]any{"point": "lamp", "value": 3}).Code)
	assert.Equal(t, http.StatusBadRequest, operate(map[string]any{"point": "lamp", "value": true, "issuedAt": "now"}).Code)
	late := time.Now().Add(-time.Minute).Format(time.RFC3339Nano)
	assert.Equal(t, http.StatusConflict, operate(map[string]any{"point": "lamp", "value": true, "issuedAt": late}).Code)
	assert.Nil(t, state().Command, "nothing refused was carried out")

	// Two dashboards see the same command, also when the one that sent it
	// loses its connection meanwhile.
	first, _, err := dialLive(t, server, "home", nil)
	require.NoError(t, err)
	readLive(t, first)
	second, _, err := dialLive(t, server, "home", nil)
	require.NoError(t, err)
	readLive(t, second)
	w := operate(map[string]any{"point": "lamp", "value": true, "issuedAt": time.Now().Format(time.RFC3339Nano)})
	require.Equal(t, http.StatusAccepted, w.Code, w.Body.String())
	assert.Equal(t, http.StatusConflict, operate(on).Code, "already under way")
	first.Close()
	next := func(conn *websocket.Conn, want points.CommandStatus) dto.PointState {
		for {
			m := readLive(t, conn)
			if len(m.Points) == 1 && m.Points[0].Command != nil && m.Points[0].Command.Status == want {
				return m.Points[0]
			}
		}
	}
	p := next(second, points.CommandPending)
	assert.Nil(t, p.Value)
	assert.Equal(t, 60, p.Command.Timeout)
	require.NoError(t, e.InjectMessage("house", "p", registry.Msg{"payload": true}))
	assert.Equal(t, true, next(second, points.CommandConfirmed).Value)

	require.NoError(t, e.Undeploy("house"))
	assert.Equal(t, http.StatusConflict, operate(map[string]any{"point": "lamp", "value": false}).Code)
}
