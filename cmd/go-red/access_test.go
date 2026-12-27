package main

import (
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/GrimbiXcode/Go-RED/cmd/go-red/websocket"
	"github.com/GrimbiXcode/Go-RED/internal/adminauth"
	"github.com/GrimbiXcode/Go-RED/internal/dashboard"
	"github.com/GrimbiXcode/Go-RED/internal/dto"
	"github.com/GrimbiXcode/Go-RED/internal/fleet"
	"github.com/GrimbiXcode/Go-RED/internal/points"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

// accessServer has the dashboards home and secret, each with a point of its
// own, and a session for every permission in perms.
func accessServer(t *testing.T, perms ...adminauth.Permission) (h http.Handler, patterns []string, tokens map[adminauth.Permission]string, opts routerOptions) {
	t.Helper()
	opts = dashboardOptions(t)
	opts.AuthToken = testToken
	hash, err := testHash("pw")
	require.NoError(t, err)
	opts.Users, err = adminauth.NewUsers([]adminauth.User{{Username: "somebody", PasswordHash: hash, Permission: adminauth.PermissionAll}})
	require.NoError(t, err)
	opts.Sessions, err = adminauth.OpenSessions("", time.Hour)
	require.NoError(t, err)
	opts.WebDir = t.TempDir()
	opts.RateLimitPerMinute = 100000
	for _, p := range []string{"open", "hidden"} {
		require.NoError(t, opts.Points.Put(points.Definition{Path: p, Control: &points.Control{Kind: points.ControlSwitch}}))
	}
	_, err = opts.Dashboards.AddTile("home", "", "open", "")
	require.NoError(t, err)
	_, err = opts.Dashboards.Create("secret", "Secret", []dashboard.Section{{ID: "s", Name: "S", Tiles: []dashboard.Tile{{ID: "t", Point: "hidden", Size: "small"}}}})
	require.NoError(t, err)

	e, _ := newTestServerWith(t, opts)
	reg := registry.GetGlobalRegistry()
	hub := websocket.NewHub()
	go hub.Run()
	h, patterns = buildRouter(e, reg, websocket.NewWebSocketHandler(hub, e, reg), opts)
	tokens = map[adminauth.Permission]string{}
	for _, p := range perms {
		tokens[p], _, err = opts.Sessions.Create("somebody", p)
		require.NoError(t, err)
	}
	return h, patterns, tokens, opts
}

var pathParameter = regexp.MustCompile(`\{[a-z]+(\.\.\.)?\}`)

// TestEveryRouteIsClosedToDashboardUsers calls every route of the router.
// A new route is closed to dashboard users; opening one means to add it to
// this list on purpose.
func TestEveryRouteIsClosedToDashboardUsers(t *testing.T) {
	const view, operate = adminauth.Permission("dashboard:home"), adminauth.Permission("dashboard:home:operate")
	h, patterns, tokens, _ := accessServer(t, view, operate)
	require.Greater(t, len(patterns), 80)

	public := map[string]bool{
		"GET /api/health": true, "GET /api/ready": true, "GET /api/active": true, "GET /api/version": true, "GET /auth/login": true, "GET /auth/setup": true, "POST /auth/setup": true, "POST /auth/token": true,
		"POST /auth/revoke": true, "POST /auth/device": true, "POST /auth/device/token": true,
		"GET " + oidcLoginPath: true, "GET " + oidcCallbackPath: true, "POST " + oidcTokenPath: true,
		"POST " + fleet.JoinPath: true, "GET " + fleet.ConnectPath: true, "GET " + fleet.ContentPath: true, // TestFleet
	}
	// What is open, and to which permission.
	open := map[string][]adminauth.Permission{
		"GET /api/me":                        {view, operate},
		"POST /api/me/password":              {view, operate},
		"GET /api/dashboards":                {view, operate},
		"GET /api/dashboards/{id}":           {view, operate},
		"GET /api/dashboards/{id}/live":      {view, operate},
		"GET /api/dashboards/{id}/history":   {view, operate},
		"GET /api/dashboards/{id}/commands":  {view, operate},
		"POST /api/dashboards/{id}/commands": {operate},
		"POST /api/dashboards/{id}/answers":  {operate},
		"GET /api/dashboards/{id}/image":     {view, operate},
	}
	refused := func(code int) bool { return code == http.StatusUnauthorized || code == http.StatusForbidden }

	for _, pattern := range patterns {
		method, path, _ := strings.Cut(pattern, " ")
		call := func(id, token string) int {
			headers := map[string]string{}
			if token != "" {
				headers = bearer(token)
			}
			return serve(h, withBody(request(method, pathParameter.ReplaceAllString(path, id), headers), "{}")).Code
		}
		if public[pattern] {
			continue
		}
		assert.Equal(t, http.StatusUnauthorized, call("home", ""), "%s without a login", pattern)
		for p, token := range tokens {
			want := false
			for _, o := range open[pattern] {
				want = want || o == p
			}
			assert.Equal(t, !want, refused(call("home", token)), "%s with %s", pattern, p)
			if strings.Contains(path, "{") {
				assert.Equal(t, http.StatusForbidden, call("secret", token), "%s for another dashboard with %s", pattern, p)
			}
		}
		delete(open, pattern)
	}
	assert.Empty(t, open, "routes that do not exist")
}

func TestDashboardUserCannotTrickThePath(t *testing.T) {
	h, _, tokens, _ := accessServer(t, "dashboard:home:operate")
	token := tokens["dashboard:home:operate"]
	for _, path := range []string{
		"/api/dashboards/home/../secret", "/api/dashboards/home%2F..%2Fsecret", "/api/dashboards/secret%2Flive", "/api/dashboards/home/",
		"/api/dashboards/home/export", "/api/dashboards/home/live/x", "/api/dashboards//secret", "/api/dashboards/home%2Fexport", "/api/nothing", "/api/%64ashboards/secret",
	} {
		assert.Equal(t, http.StatusForbidden, serve(h, request(http.MethodGet, path, bearer(token))).Code, path)
	}
	// Points of another dashboard are not reachable through the own one.
	for _, path := range []string{"/api/dashboards/home/history?point=hidden", "/api/dashboards/home/commands?point=hidden", "/api/dashboards/home/image?point=hidden"} {
		assert.Equal(t, http.StatusNotFound, serve(h, request(http.MethodGet, path, bearer(token))).Code, path)
	}
	assert.Equal(t, http.StatusNotFound, serve(h, withBody(request(http.MethodPost, "/api/dashboards/home/commands", bearer(token)), `{"point":"hidden","value":true}`)).Code)
}

func TestDashboardUserSeesNoFlows(t *testing.T) {
	h, _, tokens, opts := accessServer(t, "dashboard:home", "read", "read,dashboard:home:operate")
	require.NoError(t, opts.Points.WritePoint("open", true, registry.PointSource{FlowID: "f", NodeID: "n", NodeName: "private"}))
	server := httptest.NewServer(h)
	defer server.Close()

	conn, _, err := dialLive(t, server, "home", nil, "gored", tokenSubprotocolPrefix+tokens["dashboard:home"])
	require.NoError(t, err)
	assert.Nil(t, readLive(t, conn).Points[0].Source)
	require.NoError(t, opts.Points.WritePoint("open", false, registry.PointSource{FlowID: "f", NodeID: "n", NodeName: "private"}))
	assert.Nil(t, readLive(t, conn).Points[0].Source)
	conn, _, err = dialLive(t, server, "home", nil, "gored", tokenSubprotocolPrefix+tokens["read"])
	require.NoError(t, err)
	assert.Equal(t, "private", readLive(t, conn).Points[0].Source.NodeName)

	var list []dto.DashboardSummary
	decodeBody(t, serve(h, request("GET", "/api/dashboards", bearer(tokens["dashboard:home"]))), &list)
	require.Len(t, list, 1)
	assert.Equal(t, "home", list[0].ID)

	me := func(p adminauth.Permission) (a dto.Access) {
		decodeBody(t, serve(h, request("GET", "/api/me", bearer(tokens[p]))), &a)
		return a
	}
	a := me("dashboard:home")
	assert.Equal(t, "somebody", a.User)
	assert.False(t, a.Editor || a.Edit || a.Device)
	require.Len(t, a.Dashboards, 1)
	assert.False(t, a.Dashboards[0].Operate)
	a = me("read,dashboard:home:operate")
	assert.True(t, a.Editor)
	assert.False(t, a.Edit)
	require.Len(t, a.Dashboards, 2)
	for _, d := range a.Dashboards {
		assert.Equal(t, d.ID == "home", d.Operate, d.ID)
	}
	// Reading alone does not operate; the extra right does.
	command := func(p adminauth.Permission) int {
		return serve(h, withBody(request(http.MethodPost, "/api/dashboards/home/commands", bearer(tokens[p])), `{"point":"open","value":true}`)).Code
	}
	assert.Equal(t, http.StatusForbidden, command("read"))
	assert.Equal(t, http.StatusConflict, command("read,dashboard:home:operate"), "allowed, but no flow listens")
}

func TestMeWithoutLogins(t *testing.T) {
	_, h := newTestServerWith(t, dashboardOptions(t))
	var a dto.Access
	decodeBody(t, do(t, h, "GET", "/api/me", nil), &a)
	assert.True(t, a.Editor && a.Edit)
	assert.False(t, a.Anonymous)
	assert.True(t, a.Dashboards[0].Operate)
	assert.Equal(t, http.StatusNotFound, do(t, h, "GET", "/api/devices", nil).Code)
	assert.Equal(t, http.StatusNotFound, do(t, h, "POST", "/auth/device", nil).Code)
}

func TestAnonymousDashboard(t *testing.T) {
	opts := dashboardOptions(t)
	opts.AuthToken = testToken
	opts.AnonymousPermission = "dashboard:home"
	_, h := newTestServerWith(t, opts)
	assert.Equal(t, http.StatusOK, do(t, h, "GET", "/api/dashboards/home", nil).Code)
	assert.Equal(t, http.StatusUnauthorized, do(t, h, "GET", "/api/flows", nil).Code, "a login may help")
	var a dto.Access
	decodeBody(t, do(t, h, "GET", "/api/me", nil), &a)
	assert.True(t, a.Anonymous)
}

func TestPairADevice(t *testing.T) {
	h, _, tokens, opts := accessServer(t, "*", "read", "dashboard:home:operate")
	admin := bearer(tokens["*"])
	post := func(path, body string, headers map[string]string) *httptest.ResponseRecorder {
		return serve(h, withBody(request(http.MethodPost, path, headers), body))
	}
	var start dto.PairingStart
	decodeBody(t, post("/auth/device", "", nil), &start)
	require.Len(t, start.Code, 6)
	collect := func() (int, string) {
		w := post("/auth/device/token", `{"secret":"`+start.Secret+`"}`, nil)
		var r dto.PairingResult
		decodeBody(t, w, &r)
		return w.Code, r.Token
	}
	code, token := collect()
	assert.Equal(t, http.StatusOK, code)
	assert.Empty(t, token, "nobody approved it yet")
	assert.Equal(t, http.StatusNotFound, post("/auth/device/token", `{"secret":"`+start.Code+`"}`, nil).Code, "the code on the screen is not the secret")

	body := func(code, name, dashboards string) string {
		return `{"code":"` + code + `","name":"` + name + `","dashboards":[` + dashboards + `]}`
	}
	home := `{"id":"home","operate":true}`
	for p, status := range map[adminauth.Permission]int{"read": 403, "dashboard:home:operate": 403} {
		assert.Equal(t, status, post("/api/devices", body(start.Code, "Wall", home), bearer(tokens[p])).Code)
	}
	assert.Equal(t, http.StatusNotFound, post("/api/devices", body("AAAAAA", "Wall", home), admin).Code)
	for _, bad := range []string{body(start.Code, " ", home), body(start.Code, "Wall", ""), body(start.Code, "Wall", `{"id":"none"}`), body(start.Code, "somebody", home)} {
		assert.Equal(t, http.StatusBadRequest, post("/api/devices", bad, admin).Code, bad)
	}
	written := strings.ToLower(start.Code[:3] + "-" + start.Code[3:])
	w := post("/api/devices", body(written, "Wall", home), admin)
	require.Equal(t, http.StatusCreated, w.Code, w.Body)
	var device dto.Device
	decodeBody(t, w, &device)
	assert.NotContains(t, w.Body.String(), "oken")
	assert.Equal(t, http.StatusNotFound, post("/api/devices", body(start.Code, "Again", home), admin).Code, "a code works once")

	_, token = collect()
	require.NotEmpty(t, token)
	var a dto.Access
	decodeBody(t, serve(h, request("GET", "/api/me", bearer(token))), &a)
	assert.Equal(t, "Wall", a.User)
	assert.True(t, a.Device)
	assert.False(t, a.Editor)

	// It operates under its name.
	var user string
	stop := opts.Points.ListenPoint("open", registry.PointSource{}, func(c registry.PointCommand) bool { user = c.User; return true })
	defer stop()
	assert.Equal(t, http.StatusAccepted, post("/api/dashboards/home/commands", `{"point":"open","value":true}`, bearer(token)).Code)
	assert.Equal(t, "Wall", user)

	// Changed and revoked rights hold at once.
	assert.Equal(t, http.StatusOK, serve(h, withBody(request("PUT", "/api/devices/"+device.ID, admin), body("", "Hall", `{"id":"secret","operate":false}`))).Code)
	assert.Equal(t, http.StatusForbidden, serve(h, request("GET", "/api/dashboards/home", bearer(token))).Code)
	assert.Equal(t, http.StatusOK, serve(h, request("GET", "/api/dashboards/secret", bearer(token))).Code)
	assert.Equal(t, http.StatusNoContent, serve(h, request("DELETE", "/api/dashboards/secret", admin)).Code)
	_, err := opts.Dashboards.Create("secret", "New", nil)
	require.NoError(t, err)
	assert.Equal(t, http.StatusForbidden, serve(h, request("GET", "/api/dashboards/secret", bearer(token))).Code, "a new dashboard does not inherit rights")
	assert.Equal(t, http.StatusNoContent, serve(h, request("DELETE", "/api/devices/"+device.ID, admin)).Code)
	assert.Equal(t, http.StatusUnauthorized, serve(h, request("GET", "/api/me", bearer(token))).Code)
	assert.Equal(t, http.StatusNotFound, serve(h, request("DELETE", "/api/devices/"+device.ID, admin)).Code)
}

func TestSameLogin(t *testing.T) {
	devices, err := adminauth.OpenDevices("")
	require.NoError(t, err)
	code, secret, err := devices.Begin("c")
	require.NoError(t, err)
	d, err := devices.Approve(code, "Wall", "dashboard:home")
	require.NoError(t, err)
	token, err := devices.Collect(secret)
	require.NoError(t, err)
	s := &server{auth: newAuthenticator(routerOptions{AuthToken: testToken, Devices: devices})}
	var r *http.Request
	h := s.auth.middleware(http.HandlerFunc(func(_ http.ResponseWriter, got *http.Request) { r = got }))
	open := func() {
		r = nil
		serve(h, request("GET", "/api/dashboards/home/live", bearer(token)))
		require.NotNil(t, r)
	}
	open()
	assert.True(t, s.sameLogin(r))
	_, err = devices.Update(d.ID, "Wall", "dashboard:home:operate")
	require.NoError(t, err)
	assert.False(t, s.sameLogin(r), "other rights")
	open()
	require.NoError(t, devices.Revoke(d.ID))
	assert.False(t, s.sameLogin(r))
	assert.True(t, (&server{}).sameLogin(httptest.NewRequest("GET", "/", nil)), "without logins")
}

func TestCommandLog(t *testing.T) {
	opts := historyOptions(t)
	require.NoError(t, opts.Points.Put(points.Definition{Path: "p", Control: &points.Control{Kind: points.ControlSwitch}}))
	_, err := opts.Dashboards.AddTile("home", "", "p", "")
	require.NoError(t, err)
	defer opts.Points.ListenPoint("p", registry.PointSource{}, func(registry.PointCommand) bool { return true })()
	_, h := newTestServerWith(t, opts)
	require.Equal(t, http.StatusAccepted, do(t, h, "POST", "/api/dashboards/home/commands", map[string]any{"point": "p", "value": true}).Code)
	var log []dto.LoggedCommand
	decodeBody(t, do(t, h, "GET", "/api/dashboards/home/commands?point=p", nil), &log)
	require.Len(t, log, 1)
	assert.Equal(t, true, log[0].Value)
	assert.Equal(t, points.CommandPending, log[0].Status)
}
