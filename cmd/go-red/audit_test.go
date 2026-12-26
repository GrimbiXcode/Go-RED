package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	hub "github.com/GrimbiXcode/Go-RED/cmd/go-red/websocket"
	"github.com/GrimbiXcode/Go-RED/internal/adminauth"
	"github.com/GrimbiXcode/Go-RED/internal/audit"
	"github.com/GrimbiXcode/Go-RED/internal/dto"
	"github.com/GrimbiXcode/Go-RED/internal/instance"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
	"github.com/GrimbiXcode/Go-RED/internal/state"
)

const operateHome = adminauth.Permission("dashboard:home:operate")

// auditedServer is accessServer with a log. entries returns what was added
// since the last call, the oldest first.
func auditedServer(t *testing.T, more ...adminauth.Permission) (h http.Handler, tokens map[adminauth.Permission]string, entries func() []audit.Entry) {
	t.Helper()
	data, err := state.OpenDataDir(t.TempDir())
	require.NoError(t, err)
	log, err := audit.Open(data, audit.Options{})
	require.NoError(t, err)
	t.Cleanup(func() { log.Close() })

	_, _, tokens, opts := accessServer(t, append(more, adminauth.PermissionAll, adminauth.PermissionRead, operateHome)...)
	opts.Audit = log
	e, _ := newTestServerWith(t, opts)
	reg := registry.GetGlobalRegistry()
	sockets := hub.NewHub()
	go sockets.Run()
	h = newRouter(e, reg, hub.NewWebSocketHandler(sockets, e, reg), opts)

	var last int64
	return h, tokens, func() []audit.Entry {
		t.Helper()
		var out []audit.Entry
		require.NoError(t, log.Each(context.Background(), audit.Filter{}, func(e audit.Entry) error {
			if e.ID > last {
				out, last = append(out, e), e.ID
			}
			return nil
		}))
		return out
	}
}

func TestEveryWritingRouteIsAudited(t *testing.T) {
	_, patterns, _, _ := accessServer(t)
	known := map[string]bool{}
	for _, pattern := range patterns {
		method, _, _ := strings.Cut(pattern, " ")
		if readOnlyMethod(method) {
			continue
		}
		known[pattern] = true
		_, ok := auditActions[pattern]
		assert.True(t, ok, "%s must have a line in auditActions", pattern)
	}
	for pattern := range auditActions {
		assert.True(t, known[pattern], "%s in auditActions is no route", pattern)
	}
}

func TestAuditOfFlows(t *testing.T) {
	h, tokens, entries := auditedServer(t)
	admin := bearer(tokens[adminauth.PermissionAll])
	call := func(method, path, body string) *httptest.ResponseRecorder {
		return serve(h, withBody(request(method, path, admin), body))
	}
	require.Equal(t, http.StatusCreated, call("POST", "/api/flows", `{"id":"f","name":"Energy"}`).Code)
	nodes := `{"nodes":{"b":{"id":"b","type":"mqtt-broker","name":"Broker","position":{"x":1,"y":1},"config":{"url":"tcp://127.0.0.1:1","password":"S3cret-pw"}}},"connections":[]}`
	require.Equal(t, http.StatusOK, call("PUT", "/api/flows/f", nodes).Code)
	masked := strings.Replace(nodes, "S3cret-pw", registry.SecretPlaceholder, 1)
	require.Equal(t, http.StatusOK, call("PUT", "/api/flows/f", masked).Code, "changes nothing")
	require.Equal(t, http.StatusOK, call("PUT", "/api/flows/f", strings.Replace(nodes, "S3cret-pw", "An0ther-pw", 1)).Code)
	require.Equal(t, http.StatusOK, call("PUT", "/api/flows/f", `{"order":3}`).Code, "moving a tab is no change")
	require.Equal(t, http.StatusConflict, call("PUT", "/api/flows/f", `{"name":"x","baseRevision":"1"}`).Code)
	require.Equal(t, http.StatusOK, call("POST", "/api/flows/f/deploy?mode=nodes", "").Code)
	require.Equal(t, http.StatusOK, call("DELETE", "/api/flows/f", "").Code)
	require.Equal(t, http.StatusNotFound, call("DELETE", "/api/flows/f", "").Code)

	got := entries()
	var actions []string
	for _, e := range got {
		actions = append(actions, e.Action+" "+string(e.Result))
		assert.Equal(t, "somebody", e.User)
		assert.Equal(t, audit.ViaLogin, e.Via)
		assert.Equal(t, "192.0.2.1", e.Address)
		assert.Equal(t, "f", e.Target)
	}
	require.Equal(t, []string{"flow.create ok", "flow.change ok", "flow.change ok", "flow.deploy ok", "flow.delete ok", "flow.delete failed"}, actions)
	assert.Equal(t, "Energy", got[0].Name)
	assert.Equal(t, "Broker", got[1].Details["added"].([]any)[0].(map[string]any)["name"])
	assert.Equal(t, []any{"config.password"}, got[2].Details["changed"].([]any)[0].(map[string]any)["fields"])
	assert.Equal(t, "nodes", got[3].Details["mode"])
	assert.Equal(t, "Energy", got[4].Name, "the name it had")
	assert.EqualValues(t, 404, got[5].Details["status"])
	all, err := json.Marshal(got)
	require.NoError(t, err)
	assert.NotContains(t, string(all), "-pw")

	w := call("POST", "/flows", nodeREDFlows)
	require.Equal(t, http.StatusNoContent, w.Code, w.Body)
	got = entries()
	require.Len(t, got, 1)
	assert.Equal(t, "flow.replaceAll", got[0].Action)
	assert.NotEmpty(t, got[0].Details["flows"])
}

func TestAuditOfPeople(t *testing.T) {
	h, tokens, entries := auditedServer(t)
	login := func(user, password string) int {
		body, _ := json.Marshal(map[string]string{"client_id": "node-red-editor", "grant_type": "password", "username": user, "password": password})
		return serve(h, withBody(request("POST", "/auth/token", nil), string(body))).Code
	}
	require.Equal(t, http.StatusOK, login("somebody", "pw"))
	require.Equal(t, http.StatusForbidden, login("somebody", "wrong"))
	require.Equal(t, http.StatusForbidden, login("MyPassw0rd", ""))
	require.Equal(t, http.StatusOK, serve(h, withBody(request("POST", "/auth/revoke", nil), `{"token":"unknown"}`)).Code)
	operator := bearer(tokens[operateHome])
	require.Equal(t, http.StatusForbidden, serve(h, request("DELETE", "/api/flows/f", operator)).Code)
	require.Equal(t, http.StatusForbidden, serve(h, request("GET", "/api/flows", operator)).Code)
	require.Equal(t, http.StatusUnauthorized, serve(h, request("DELETE", "/api/flows/f", nil)).Code)
	serve(h, withBody(request("POST", "/api/dashboards/home/commands", operator), `{"point":"open","value":true}`))
	require.Equal(t, http.StatusOK, serve(h, withBody(request("POST", "/auth/revoke", operator), `{}`)).Code)

	got := entries()
	var actions []string
	for _, e := range got {
		actions = append(actions, strings.TrimSpace(e.Action+" "+string(e.Result)+" "+e.User))
	}
	require.Len(t, got, 6, "%v", actions)
	assert.Equal(t, []string{"access.login ok somebody", "access.login failed somebody", "access.login failed", "access.denied denied somebody"}, actions[:4])
	assert.Equal(t, "DELETE /api/flows/f", got[3].Target)
	assert.Equal(t, "point.operate", got[4].Action)
	assert.Equal(t, "open", got[4].Target)
	assert.Equal(t, "access.logout ok somebody", actions[5])
	all, _ := json.Marshal(got)
	assert.NotContains(t, string(all), "MyPassw0rd")

	for range 2 * refusedPerMinute {
		serve(h, request("DELETE", "/api/flows/f", bearer(tokens[adminauth.PermissionRead])))
	}
	assert.LessOrEqual(t, len(entries()), refusedPerMinute, "nobody fills the log")
}

func TestReadingTheAuditLog(t *testing.T) {
	h, tokens, _ := auditedServer(t)
	instance.Set(instance.Identity{ID: "server-1", Name: "Press 1"})
	t.Cleanup(func() { instance.Set(instance.Identity{}) })
	admin := bearer(tokens[adminauth.PermissionAll])
	for range auditPage + 5 {
		require.Equal(t, http.StatusCreated, serve(h, withBody(request("POST", "/api/flows", admin), `{"name":"=1+1"}`)).Code)
	}
	for _, path := range []string{"/api/audit", "/api/audit/export"} {
		assert.Equal(t, http.StatusForbidden, serve(h, request("GET", path, bearer(tokens[adminauth.PermissionRead]))).Code, path)
	}
	list := func(query string) dto.AuditPage {
		w := serve(h, request("GET", "/api/audit"+query, admin))
		require.Equal(t, http.StatusOK, w.Code, w.Body)
		var page dto.AuditPage
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &page))
		return page
	}
	page := list("")
	assert.Len(t, page.Entries, auditPage)
	assert.True(t, page.More)
	assert.Equal(t, []string{"somebody"}, page.Users)
	page = list("?before=" + jsonNumber(page.Entries[auditPage-1].ID))
	assert.Len(t, page.Entries, 5)
	assert.False(t, page.More)
	assert.Empty(t, list("?kind=project").Entries)
	assert.Empty(t, list("?from="+time.Now().Add(time.Hour).UTC().Format(time.RFC3339)).Entries)
	for _, bad := range []string{"?from=yesterday", "?before=x"} {
		assert.Equal(t, http.StatusBadRequest, serve(h, request("GET", "/api/audit"+bad, admin)).Code)
	}

	w := serve(h, request("GET", "/api/audit/export?kind=flow", admin))
	require.Equal(t, http.StatusOK, w.Code)
	lines := strings.Split(strings.TrimSpace(w.Body.String()), "\n")
	assert.Len(t, lines, auditPage+6)
	assert.Contains(t, lines[1], "server-1,Press 1,")
	assert.Contains(t, lines[1], ",'=1+1,", "no formula")
	w = serve(h, request("GET", "/api/audit/export?format=jsonl", admin))
	assert.Contains(t, w.Body.String(), `{"instance":"server-1","id":1,`)
	assert.Equal(t, "audit.export", list("").Entries[0].Action)
}

func jsonNumber(n int64) string { data, _ := json.Marshal(n); return string(data) }

func TestOnlyEditorsInject(t *testing.T) {
	h, tokens, entries := auditedServer(t)
	admin := bearer(tokens[adminauth.PermissionAll])
	require.Equal(t, http.StatusCreated, serve(h, withBody(request("POST", "/api/flows", admin), `{"id":"f","name":"Energy"}`)).Code)
	require.Equal(t, http.StatusOK, serve(h, withBody(request("PUT", "/api/flows/f", admin), `{"nodes":{"i":{"id":"i","type":"inject","name":"Start","position":{"x":1,"y":1},"config":{}}},"connections":[]}`)).Code)
	require.Equal(t, http.StatusOK, serve(h, request("POST", "/api/flows/f/deploy", admin)).Code)
	entries()
	server := httptest.NewServer(h)
	defer server.Close()

	send := func(p adminauth.Permission) string {
		conn, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(server.URL, "http")+"/ws", http.Header{"Authorization": {"Bearer " + tokens[p]}})
		require.NoError(t, err)
		defer conn.Close()
		require.NoError(t, conn.WriteJSON(map[string]any{"type": "message:send", "data": map[string]any{"flowId": "f", "nodeId": "i", "payload": map[string]any{}}}))
		require.NoError(t, conn.SetReadDeadline(time.Now().Add(5*time.Second)))
		for {
			var msg struct {
				Type string
				Data json.RawMessage
			}
			require.NoError(t, conn.ReadJSON(&msg))
			if msg.Type == "error" || msg.Type == "message:send" {
				return msg.Type + string(msg.Data)
			}
		}
	}
	assert.Contains(t, send(adminauth.PermissionAll), `"sent"`)
	assert.Contains(t, send(adminauth.PermissionRead), "permission denied")
	got := entries()
	require.Len(t, got, 2)
	assert.Equal(t, "message.inject", got[0].Action)
	assert.Equal(t, map[string]any{"node": "i", "nodeName": "Start"}, got[0].Details)
	assert.Equal(t, audit.Denied, got[1].Result)
}

func TestAuditSettings(t *testing.T) {
	cfg, _, err := loadConfig(nil, envOf(map[string]string{"GORED_AUDIT_DAYS": "30"}))
	require.NoError(t, err)
	assert.Equal(t, AuditConfig{Days: 30}, cfg.Audit)
	cfg, _, err = loadConfig([]string{"-audit-days", "0", "-audit-log"}, envOf(nil))
	require.NoError(t, err)
	assert.Equal(t, AuditConfig{Log: true}, cfg.Audit)
	_, _, err = loadConfig([]string{"-audit-days", "-1"}, envOf(nil))
	assert.Error(t, err)
}
