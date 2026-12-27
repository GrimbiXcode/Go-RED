package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/GrimbiXcode/Go-RED/internal/adminauth"
	"github.com/GrimbiXcode/Go-RED/internal/audit"
	"github.com/GrimbiXcode/Go-RED/internal/dto"
	"github.com/GrimbiXcode/Go-RED/internal/engine"
	"github.com/GrimbiXcode/Go-RED/internal/fleet"
)

// TestEveryRouteHasARule compares the rules with what is meant, written down
// a second time: for whom a route is open, on a flow of the area "hall" and on
// one in no area.
func TestEveryRouteHasARule(t *testing.T) {
	const (
		dev, dep, devDep          = adminauth.Permission("develop"), adminauth.Permission("deploy"), adminauth.Permission("develop,deploy")
		devHall, depHall, bothHal = adminauth.Permission("develop:hall"), adminauth.Permission("deploy:hall"), adminauth.Permission("develop:hall,deploy:hall")
	)
	everybody := []adminauth.Permission{dev, dep, devDep, devHall, depHall, bothHal}
	type open struct{ hall, other []adminauth.Permission }
	same := func(p ...adminauth.Permission) open { return open{p, p} }
	nobody, all := same(), same(everybody...)
	develops, deploys := same(dev, devDep, devHall, bothHal), same(dep, devDep, depHall, bothHal)
	developsAll, deploysAll, publishes := same(dev, devDep), same(dep, devDep), same(devDep)
	developsIt := open{develops.hall, developsAll.hall}
	deploysIt := open{deploys.hall, deploysAll.hall}

	want := map[string]open{
		"POST /api/flows": develops, "PUT /api/flows/{id}": develops, "DELETE /api/flows/{id}": developsIt, "POST /api/flows/{id}/merge": developsIt,
		"POST /api/flows/import": developsAll, "POST /api/flows/{id}/nodes/{node}/shared": developsAll, "DELETE /api/flows/{id}/nodes/{node}/shared": developsAll,
		"POST /api/flows/{id}/deploy": deploysIt, "POST /api/flows/{id}/undeploy": deploysIt, "POST /api/deploy": deploys,
		"POST /api/flows/{id}/rollback":             {everybody, same(dev, dep, devDep).hall},
		"POST /api/flows/{id}/nodes/{node}/explore": {same(devDep, bothHal).hall, publishes.hall},
		"DELETE /api/flows/{id}/failed":             deploysIt, "POST /api/flows/{id}/failed/resend": deploysIt,
		"DELETE /api/flows/{id}/failed/{message}": deploysIt, "POST /api/flows/{id}/failed/{message}/resend": deploysIt,
		"PUT /api/parameters": nobody, "POST /api/parameters/apply": deploysAll,
		"POST /api/subflows": developsAll, "PUT /api/subflows/{id}": developsAll, "DELETE /api/subflows/{id}": developsAll, "POST /api/subflows/{id}/merge": developsAll,
		"POST /api/project/branches": publishes, "POST /api/project/switch": publishes, "POST /api/project/merge": publishes,
		"DELETE /api/project/branches/{name...}": developsAll, "POST /api/project/fetch": developsAll, "POST /api/project/push": developsAll,
		"PUT /api/project/remote": nobody, "DELETE /api/project/remote": nobody,
		"POST /api/project/versions": all, "POST /api/project/restore": develops,
		"PUT /api/library/{kind}/{path...}": develops, "DELETE /api/library/{kind}/{path...}": develops,
		"POST /api/points": develops, "PUT /api/points/{path...}": publishes, "DELETE /api/points/{path...}": publishes,
		"POST /api/dashboards": publishes, "POST /api/dashboards/import": publishes, "PUT /api/dashboards/{id}": publishes, "DELETE /api/dashboards/{id}": publishes,
		"POST /api/dashboards/{id}/tiles": publishes, "DELETE /api/dashboards/{id}/tiles/{tile}": publishes,
		"POST /api/dashboards/{id}/commands": nobody, "POST /api/dashboards/{id}/answers": nobody, // rights of their own
		"POST /flows": publishes, "POST /flow": publishes, "PUT /flow/{id}": publishes, "DELETE /flow/{id}": publishes,
		"POST /nodes": nobody, "PUT /nodes/{module}": nobody, "PUT /nodes/{module}/{set}": nobody, "DELETE /nodes/{module}": nobody,
		"DELETE /context/global/{key}": deploysAll, "DELETE /context/{scope}/{id}/{key}": deploysIt,
		"POST /api/devices": nobody, "PUT /api/devices/{id}": nobody, "DELETE /api/devices/{id}": nobody,
		"POST /api/users": nobody, "PUT /api/users/{name}": nobody, "DELETE /api/users/{name}": nobody, "PUT /api/areas/{id}": nobody,
		"POST /api/me/password": all, "POST /auth/device": all, "POST /auth/device/token": all, "POST /auth/setup": all, "POST /auth/token": all, "POST /auth/revoke": all,
		"POST " + oidcTokenPath: all, "POST " + fleet.JoinPath: all,
		"POST /api/fleet/invitations": nobody, "POST /api/fleet/rollouts": nobody, "POST /api/fleet/rollouts/{id}/{action}": nobody, "DELETE /api/fleet/servers/{id}": nobody, "POST /api/fleet/standby": nobody, "POST /api/fleet/standby/{id}/active": nobody, "DELETE /api/fleet/standby/{id}": nobody, "PUT /api/hub": nobody, "DELETE /api/hub": nobody, "PUT /api/hub/access": nobody,
	}

	_, patterns, _, _ := accessServer(t)
	areas, err := adminauth.OpenAreas("")
	require.NoError(t, err)
	require.NoError(t, areas.Set("inhall", "hall"))
	s := &server{areas: areas}
	known := map[string]bool{}
	for _, pattern := range patterns {
		method, _, _ := strings.Cut(pattern, " ")
		if readOnlyMethod(method) {
			continue
		}
		known[pattern] = true
		may, expected := rules[pattern], want[pattern]
		if _, listed := want[pattern]; !assert.NotNil(t, may, "%s has no rule", pattern) || !assert.True(t, listed, "%s is not in this test", pattern) {
			continue
		}
		for flow, perms := range map[string][]adminauth.Permission{"inhall": expected.hall, "elsewhere": expected.other} {
			r := httptest.NewRequest(method, "/", nil)
			r.SetPathValue("id", flow)
			r.SetPathValue("scope", "flow")
			for _, p := range everybody {
				assert.Equal(t, slices.Contains(perms, p), may(s, p, r), "%s on %s with %s", pattern, flow, p)
			}
			assert.True(t, may(s, "*", r), "%s for an administrator", pattern)
		}
	}
	for pattern := range rules {
		assert.True(t, known[pattern], "a rule for a route that does not exist: %s", pattern)
	}
}

// rightsServer has the flows hall-1 (area hall), office-1 (area office) and
// common (in none), each saved with one node.
func rightsServer(t *testing.T, perms ...adminauth.Permission) (*engine.FlowEngine, func(p adminauth.Permission, method, target, body string) *httptest.ResponseRecorder) {
	t.Helper()
	_, _, tokens, opts := accessServer(t, append(perms, "*")...)
	e, h := newTestServerWith(t, opts)
	call := func(p adminauth.Permission, method, target, body string) *httptest.ResponseRecorder {
		t.Helper()
		require.NotEmpty(t, tokens[p], string(p))
		return serve(h, withBody(request(method, target, bearer(tokens[p])), body))
	}
	for id, area := range map[string]string{"hall-1": "hall", "office-1": "office", "common": ""} {
		require.Equal(t, http.StatusCreated, call("*", "POST", "/api/flows", `{"id":"`+id+`","name":"`+id+`","area":"`+area+`"}`).Code)
		require.Equal(t, http.StatusOK, call("*", "PUT", "/api/flows/"+id, `{"nodes":{"n":{"id":"n","type":"debug","name":"","position":{"x":1,"y":1},"config":{}}}}`).Code)
	}
	return e, call
}

func TestDevelopWithoutDeploying(t *testing.T) {
	_, call := rightsServer(t, "develop", "deploy", "develop,deploy")
	assert.Equal(t, http.StatusOK, call("develop", "PUT", "/api/flows/common", `{"name":"Changed"}`).Code)
	assert.Equal(t, http.StatusForbidden, call("develop", "POST", "/api/flows/common/deploy", "").Code)
	assert.Equal(t, http.StatusForbidden, call("develop", "PUT", "/flow/common", `{"id":"common","label":"x","nodes":[]}`).Code, "the admin API deploys at once")
	assert.Equal(t, http.StatusForbidden, call("deploy", "PUT", "/api/flows/common", `{"name":"No"}`).Code)

	require.Equal(t, http.StatusOK, call("deploy", "POST", "/api/flows/common/deploy", "").Code)
	assert.Equal(t, http.StatusForbidden, call("develop", "DELETE", "/api/flows/common", "").Code, "it runs")
	assert.Equal(t, http.StatusForbidden, call("deploy", "DELETE", "/api/flows/common", "").Code)
	require.Equal(t, http.StatusOK, call("deploy", "POST", "/api/flows/common/undeploy", "").Code)
	assert.Equal(t, http.StatusOK, call("develop", "DELETE", "/api/flows/common", "").Code)

	// Points and dashboards act at once.
	assert.Equal(t, http.StatusCreated, call("develop", "POST", "/api/points", `{"path":"new"}`).Code)
	assert.Equal(t, http.StatusForbidden, call("develop", "PUT", "/api/points/open", `{"name":"No"}`).Code)
	assert.Equal(t, http.StatusOK, call("develop,deploy", "PUT", "/api/points/open", `{"name":"Yes"}`).Code)

	var a dto.Access
	decodeBody(t, call("develop", "GET", "/api/me", ""), &a)
	assert.True(t, a.Editor && a.Develop.All)
	assert.False(t, a.Edit || a.Deploy.All)
	for _, closed := range []string{"/api/audit", "/api/users"} {
		assert.Equal(t, http.StatusForbidden, call("develop,deploy", "GET", closed, "").Code, closed)
	}
}

func TestRightsForAnArea(t *testing.T) {
	const hall = adminauth.Permission("develop:hall,deploy:hall")
	e, call := rightsServer(t, hall, "develop,deploy:hall")
	status := func(id string) engine.FlowStatus {
		f, err := e.GetFlow(id)
		require.NoError(t, err)
		return f.Status
	}
	for id, code := range map[string]int{"hall-1": http.StatusOK, "office-1": http.StatusForbidden, "common": http.StatusForbidden, engine.SharedFlowID: http.StatusForbidden} {
		assert.Equal(t, code, call(hall, "PUT", "/api/flows/"+id, `{"description":"x"}`).Code, id)
		assert.Equal(t, code, call(hall, "POST", "/api/flows/"+id+"/deploy", "").Code, id)
		assert.Equal(t, http.StatusOK, call(hall, "GET", "/api/flows/"+id, "").Code, "%s can be read", id)
	}
	assert.Equal(t, http.StatusOK, call(hall, "PUT", "/api/flows/office-1", `{"order":7}`).Code, "the order of the tabs")

	// "Deploy all" reaches only theirs.
	require.Equal(t, http.StatusOK, call("*", "POST", "/api/flows/office-1/deploy", "").Code)
	var all dto.DeployAllResponse
	decodeBody(t, call(hall, "POST", "/api/deploy", `{"mode":"full"}`), &all)
	require.Len(t, all.Results, 1)
	assert.Equal(t, "hall-1", all.Results[0].FlowID)

	// New flows are in their area, and nowhere else.
	create := func(p adminauth.Permission, body string) *httptest.ResponseRecorder {
		return call(p, "POST", "/api/flows", body)
	}
	require.Equal(t, http.StatusCreated, create(hall, `{"id":"new","name":"New"}`).Code)
	assert.Equal(t, http.StatusForbidden, create(hall, `{"name":"New","area":"office"}`).Code)
	assert.Equal(t, http.StatusBadRequest, create("*", `{"name":"New","area":"not good"}`).Code)
	var areas dto.Areas
	decodeBody(t, call(hall, "GET", "/api/areas", ""), &areas)
	assert.Equal(t, map[string]string{"hall-1": "hall", "office-1": "office", "new": "hall"}, areas.Flows)

	// Nobody moves a flow to where they may do more.
	for _, p := range []adminauth.Permission{hall, "develop,deploy:hall"} {
		assert.Equal(t, http.StatusForbidden, call(p, "PUT", "/api/areas/common", `{"area":"hall"}`).Code)
	}
	assert.Equal(t, http.StatusOK, call("*", "PUT", "/api/areas/common", `{"area":"hall"}`).Code)
	assert.Equal(t, http.StatusOK, call(hall, "POST", "/api/flows/common/deploy", "").Code)
	assert.Equal(t, engine.FlowStatusActive, status("common"))
	for target, code := range map[string]int{"/api/areas/none": 404, "/api/areas/" + engine.SharedFlowID: 404} {
		assert.Equal(t, code, call("*", "PUT", target, `{"area":"hall"}`).Code)
	}
	assert.Equal(t, http.StatusBadRequest, call("*", "PUT", "/api/areas/common", `{"area":"a b"}`).Code)

	// A deleted flow leaves nothing for one with the same ID.
	require.Equal(t, http.StatusOK, call(hall, "DELETE", "/api/flows/new", "").Code)
	require.Equal(t, http.StatusCreated, create("*", `{"id":"new","name":"New"}`).Code)
	assert.Equal(t, http.StatusForbidden, call(hall, "PUT", "/api/flows/new", `{"name":"No"}`).Code)

	// Values of a node belong to the flow of the node.
	assert.Equal(t, http.StatusForbidden, call(hall, "DELETE", "/context/global/x", "").Code)
	assert.Equal(t, http.StatusForbidden, call(hall, "DELETE", "/context/flow/office-1/x", "").Code)
	assert.Equal(t, http.StatusForbidden, call(hall, "DELETE", "/context/node/unknown/x", "").Code)
	assert.Equal(t, http.StatusNoContent, call(hall, "DELETE", "/context/flow/hall-1/x", "").Code)
}

func TestDeployWhatWasSeen(t *testing.T) {
	_, call := rightsServer(t, "deploy")
	var seen dto.Flow
	decodeBody(t, call("deploy", "GET", "/api/flows/common", ""), &seen)
	require.NotEmpty(t, seen.Revision)
	require.Equal(t, http.StatusOK, call("*", "PUT", "/api/flows/common", `{"description":"changed"}`).Code)
	assert.Equal(t, http.StatusConflict, call("deploy", "POST", "/api/flows/common/deploy?revision="+seen.Revision, "").Code)
	decodeBody(t, call("deploy", "GET", "/api/flows/common", ""), &seen)
	assert.Equal(t, http.StatusOK, call("deploy", "POST", "/api/flows/common/deploy?revision="+seen.Revision, "").Code)
}

func TestInjectNeedsTheRightToDeploy(t *testing.T) {
	areas, err := adminauth.OpenAreas("")
	require.NoError(t, err)
	require.NoError(t, areas.Set("f", "hall"))
	e, _ := newTestServerWith(t, routerOptions{})
	s := &server{engine: e, areas: areas, auth: newAuthenticator(routerOptions{AuthToken: testToken})}
	as := func(p adminauth.Permission) *http.Request {
		r := httptest.NewRequest("GET", "/ws", nil)
		return r.WithContext(context.WithValue(r.Context(), identityKey{}, identity{Username: "a", Permission: p}))
	}
	for p, ok := range map[adminauth.Permission]bool{"*": true, "deploy": true, "deploy:hall": true, "deploy:office": false, "develop": false, "read": false} {
		sent := false
		err := s.inject(as(p), "f", "n", func() error { sent = true; return nil })
		assert.Equal(t, ok, sent, string(p))
		assert.Equal(t, ok, err == nil, string(p))
	}
}

func TestRefusedRequestsAreAudited(t *testing.T) {
	h, tokens, entries := auditedServer(t, "develop")
	entries()
	w := serve(h, withBody(request("POST", "/api/flows/none/deploy", bearer(tokens["develop"])), ""))
	require.Equal(t, http.StatusForbidden, w.Code)
	got := entries()
	require.Len(t, got, 1)
	assert.Equal(t, "flow.deploy", got[0].Action)
	assert.Equal(t, audit.Denied, got[0].Result)
	assert.Equal(t, "somebody", got[0].User)
	assert.Empty(t, got[0].Details)
}

// usersFileServer manages its users: anna is an administrator, ben reads.
func usersFileServer(t *testing.T) (http.Handler, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), usersFile)
	list := []adminauth.User{}
	for name, p := range map[string]adminauth.Permission{"anna": "*", "ben": "read"} {
		hash, err := testHash(name + "-password")
		require.NoError(t, err)
		list = append(list, adminauth.User{Username: name, PasswordHash: hash, Permission: p})
	}
	users, err := adminauth.NewUsers(list)
	require.NoError(t, err)
	sessions, err := adminauth.OpenSessions("", 0)
	require.NoError(t, err)
	_, h := newTestServerWith(t, routerOptions{Users: users, Sessions: sessions, UsersFile: path, RateLimitPerMinute: 600})
	return h, path
}

func TestManageUsers(t *testing.T) {
	h, path := usersFileServer(t)
	anna, ben := bearer(loginAs(t, h, "anna", "anna-password")), bearer(loginAs(t, h, "ben", "ben-password"))
	call := func(login map[string]string, method, target, body string) *httptest.ResponseRecorder {
		return serve(h, withBody(request(method, target, login), body))
	}
	assert.Equal(t, http.StatusForbidden, call(ben, "GET", "/api/users", "").Code)
	assert.Equal(t, http.StatusForbidden, call(ben, "POST", "/api/users", `{}`).Code)

	var list dto.Users
	decodeBody(t, call(anna, "GET", "/api/users", ""), &list)
	assert.True(t, list.Editable)
	require.Len(t, list.Users, 2)
	assert.Equal(t, "anna", list.Users[0].Username)
	assert.True(t, list.Users[0].Rights.Admin)
	assert.NotContains(t, call(anna, "GET", "/api/users", "").Body.String(), "$2")

	const rights = `"rights":{"develop":{"all":false,"areas":["hall"]},"deploy":{"all":true},"dashboards":[{"id":"home","operate":true}]}`
	for body, code := range map[string]int{
		`{"username":"cleo","password":"short",` + rights + `}`:                                                        http.StatusUnprocessableEntity,
		`{"username":" ","password":"long enough for it",` + rights + `}`:                                              http.StatusUnprocessableEntity,
		`{"username":"cleo","password":"long enough for it"}`:                                                          http.StatusUnprocessableEntity,
		`{"username":"cleo","password":"long enough for it","rights":{"dashboards":[]}}`:                               http.StatusUnprocessableEntity,
		`{"username":"cleo","password":"long enough for it","rights":{"develop":{"areas":["a,*"]},"dashboards":[]}}`:   http.StatusBadRequest,
		`{"username":"cleo","password":"long enough for it","rights":{"develop":{"areas":["a *"]},"dashboards":[]}}`:   http.StatusBadRequest,
		`{"username":"cleo","password":"long enough for it","rights":{"dashboards":[{"id":"home,*","operate":true}]}}`: http.StatusBadRequest,
		`{"username":"ben","password":"long enough for it",` + rights + `}`:                                            http.StatusConflict,
	} {
		assert.Equal(t, code, call(anna, "POST", "/api/users", body).Code, body)
	}
	w := call(anna, "POST", "/api/users", `{"username":"cleo/2","password":"long enough for it",`+rights+`}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body)
	cleo := bearer(loginAs(t, h, "cleo/2", "long enough for it"))
	var a dto.Access
	decodeBody(t, call(cleo, "GET", "/api/me", ""), &a)
	assert.Equal(t, dto.FlowRight{Areas: []string{"hall"}}, a.Develop)
	assert.True(t, a.Deploy.All && a.MinPassword == adminauth.MinPasswordLength)
	stored, err := adminauth.LoadUsers(path)
	require.NoError(t, err)
	assert.Len(t, stored, 3)

	// Changed rights and passwords end the logins of the user.
	require.Equal(t, http.StatusOK, call(anna, "PUT", "/api/users/cleo%2F2", `{"rights":{"read":true,"dashboards":[]}}`).Code)
	assert.Equal(t, http.StatusUnauthorized, call(cleo, "GET", "/api/me", "").Code)
	cleo = bearer(loginAs(t, h, "cleo/2", "long enough for it"))
	decodeBody(t, call(cleo, "GET", "/api/me", ""), &a)
	assert.False(t, a.Deploy.All)
	require.Equal(t, http.StatusOK, call(anna, "PUT", "/api/users/cleo%2F2", `{"password":"something different"}`).Code)
	assert.Equal(t, http.StatusUnauthorized, call(cleo, "GET", "/api/me", "").Code)
	require.Equal(t, http.StatusNoContent, call(anna, "DELETE", "/api/users/cleo%2F2", "").Code)
	assert.Equal(t, http.StatusNotFound, call(anna, "DELETE", "/api/users/cleo%2F2", "").Code)
	assert.Equal(t, http.StatusNotFound, call(anna, "PUT", "/api/users/nobody", `{"password":"something different"}`).Code)

	// Somebody has to stay who can undo it.
	assert.Equal(t, http.StatusConflict, call(anna, "DELETE", "/api/users/anna", "").Code)
	assert.Equal(t, http.StatusConflict, call(anna, "PUT", "/api/users/anna", `{"rights":{"read":true,"dashboards":[]}}`).Code)
	assert.Equal(t, http.StatusOK, call(anna, "GET", "/api/users", "").Code, "still logged in")
}

func TestChangeOwnPassword(t *testing.T) {
	h, _ := usersFileServer(t)
	here, there := bearer(loginAs(t, h, "ben", "ben-password")), bearer(loginAs(t, h, "ben", "ben-password"))
	change := func(login map[string]string, body string) int {
		return serve(h, withBody(request("POST", "/api/me/password", login), body)).Code
	}
	assert.Equal(t, http.StatusUnprocessableEntity, change(here, `{"current":"wrong","password":"a new long one"}`))
	assert.Equal(t, http.StatusUnprocessableEntity, change(here, `{"current":"ben-password","password":"short"}`))
	assert.Equal(t, http.StatusNoContent, change(here, `{"current":"ben-password","password":"a new long one"}`))
	assert.Equal(t, http.StatusOK, serve(h, request("GET", "/api/me", here)).Code, "this login goes on")
	assert.Equal(t, http.StatusUnauthorized, serve(h, request("GET", "/api/me", there)).Code, "the others end")
	loginAs(t, h, "ben", "a new long one")
}

func TestUsersOfTheConfigurationStay(t *testing.T) {
	h := usersServer(t, adminauth.PermissionNone)
	admin := bearer(loginAs(t, h, "admin", "admin-pw"))
	var list dto.Users
	decodeBody(t, serve(h, request("GET", "/api/users", admin)), &list)
	assert.False(t, list.Editable)
	assert.Len(t, list.Users, 2)
	for method, target := range map[string]string{"POST": "/api/users", "DELETE": "/api/users/reader"} {
		w := serve(h, withBody(request(method, target, admin), `{"username":"x","password":"long enough for it","rights":{"read":true,"dashboards":[]}}`))
		assert.Equal(t, http.StatusConflict, w.Code, method)
	}
	assert.Equal(t, http.StatusConflict, serve(h, withBody(request("POST", "/api/me/password", admin), `{"current":"admin-pw","password":"long enough for it"}`)).Code)
	_, open := newTestServerWith(t, routerOptions{})
	assert.Equal(t, http.StatusConflict, do(t, open, "DELETE", "/api/users/x", nil).Code, "without logins")
	assert.Equal(t, http.StatusNotFound, do(t, open, "POST", "/api/me/password", map[string]string{}).Code)
}
