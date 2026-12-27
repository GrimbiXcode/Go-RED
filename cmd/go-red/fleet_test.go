package main

import (
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/GrimbiXcode/Go-RED/internal/adminauth"
	"github.com/GrimbiXcode/Go-RED/internal/audit"
	"github.com/GrimbiXcode/Go-RED/internal/dto"
	"github.com/GrimbiXcode/Go-RED/internal/engine"
	"github.com/GrimbiXcode/Go-RED/internal/fleet"
	"github.com/GrimbiXcode/Go-RED/internal/instance"
	"github.com/GrimbiXcode/Go-RED/internal/logtail"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
	"github.com/GrimbiXcode/Go-RED/internal/state"
)

const (
	hubID  = "bbbbbbbb-0000-4000-8000-000000000002"
	edgeID = "aaaaaaaa-0000-4000-8000-000000000001"
)

// TestFleet runs a hub and a server that joins it, through the REST API of
// both.
func TestFleet(t *testing.T) {
	was := instance.Current()
	t.Cleanup(func() { instance.Set(was) })
	instance.Set(instance.Identity{ID: hubID, Name: "Hub"})

	_, _, tokens, opts := accessServer(t, "*", "read", "develop,deploy")
	log := opts.Audit
	if log == nil {
		data, err := state.OpenDataDir(t.TempDir())
		require.NoError(t, err)
		log, err = audit.Open(data, audit.Options{})
		require.NoError(t, err)
		t.Cleanup(func() { _ = log.Close() })
		opts.Audit = log
	}
	hub, err := fleet.OpenHub("")
	require.NoError(t, err)
	hub.OnLeave = serverLeft(log)
	opts.Fleet = hub
	_, h := newTestServerWith(t, opts)
	hubServer := httptest.NewServer(h)
	t.Cleanup(func() { hub.Close(); hubServer.Close() })
	onHub := func(p adminauth.Permission, method, path string) *httptest.ResponseRecorder {
		return serve(h, withBody(request(method, path, bearer(tokens[p])), "{}"))
	}
	list := func() dto.Fleet {
		var out dto.Fleet
		answer := onHub("read", "GET", "/api/fleet")
		require.Equal(t, http.StatusOK, answer.Code)
		require.NoError(t, json.Unmarshal(answer.Body.Bytes(), &out))
		return out
	}
	assert.Equal(t, dto.Fleet{Logins: true, Servers: []dto.FleetServer{}}, list())
	assert.Equal(t, http.StatusForbidden, onHub("develop,deploy", "POST", "/api/fleet/invitations").Code)
	var invitation dto.FleetInvitation
	answer := onHub("*", "POST", "/api/fleet/invitations")
	require.Equal(t, http.StatusCreated, answer.Code)
	require.NoError(t, json.Unmarshal(answer.Body.Bytes(), &invitation))

	// The other server.
	instance.Set(instance.Identity{ID: edgeID, Name: "Linie 1", Labels: map[string]string{"werk": "a"}})
	data, err := state.OpenDataDir(t.TempDir())
	require.NoError(t, err)
	credentials, _, err := state.OpenCredentialStore(data, state.CredentialOptions{})
	require.NoError(t, err)
	var agent *fleet.Agent
	tail := logtail.New(10, "setupCode")
	edgeLog := slog.New(tail.Handler(slog.NewTextHandler(io.Discard, nil)))
	edgeEngine, edge := newTestServerWith(t, routerOptions{Log: tail, OpenAgent: func(status func() fleet.Status, source fleet.Source) *fleet.Agent {
		agent = openAgent(data.Base(), credentials, status, source)
		return agent
	}})
	t.Cleanup(func() { agent.Close() })
	_, err = edgeEngine.CreateFlow("press", "Presse", "")
	require.NoError(t, err)
	onEdge := func(method, body string) (int, map[string]any) {
		answer := serve(edge, withBody(request(method, "/api/hub", nil), body))
		var out map[string]any
		_ = json.Unmarshal(answer.Body.Bytes(), &out)
		return answer.Code, out
	}
	code, out := onEdge("PUT", `{"url":"`+hubServer.URL+`","code":"WRONG"}`)
	assert.Equal(t, []any{http.StatusForbidden, "code"}, []any{code, out["code"]})
	code, out = onEdge("PUT", `{"url":"http://127.0.0.1:1","code":"X"}`)
	assert.Equal(t, []any{http.StatusBadGateway, "unreachable", "the hub cannot be reached"}, []any{code, out["code"], out["error"]}, "without what the network says")
	code, out = onEdge("PUT", `{"url":"`+hubServer.URL+`","code":"`+invitation.Code+`"}`)
	require.Equal(t, http.StatusOK, code, "%v", out)
	assert.Equal(t, hubServer.URL, out["url"])

	require.Eventually(t, func() bool { l := list().Servers; return len(l) == 1 && l[0].Status != nil }, 10*time.Second, 10*time.Millisecond)
	s := list().Servers[0]
	assert.Equal(t, []any{edgeID, "Linie 1", "a", true, version}, []any{s.ID, s.Name, s.Labels["werk"], s.Online, s.Version})
	assert.Equal(t, []dto.FleetFlow{{ID: "press", Name: "Presse", Status: "draft"}}, s.Status.Flows)
	assert.Contains(t, onHub("*", "GET", "/metrics").Body.String(), `gored_fleet_server_online{id="`+edgeID+`",name="Linie 1"} 1`)
	assert.Contains(t, serve(edge, request("GET", "/metrics", nil)).Body.String(), "gored_hub_connected 1")

	testWatching(t, hubServer.URL, tokens, edgeEngine, edgeLog, func(body string) int {
		return serve(edge, withBody(request("PUT", "/api/hub/access", nil), body)).Code
	})

	// The secret of a server opens nothing but the connection.
	secret := hubSecret{credentials}.Load()
	require.NotEmpty(t, secret)
	assert.Equal(t, http.StatusUnauthorized, serve(h, request("GET", "/api/fleet", bearer(secret))).Code)
	assert.Equal(t, http.StatusUnauthorized, serve(h, request("GET", fleet.ConnectPath, bearer(tokens["*"]))).Code, "nor does a login of a user open that")

	code, out = onEdge("DELETE", "")
	assert.Equal(t, []any{http.StatusOK, true}, []any{code, out["told"]})
	assert.Empty(t, list().Servers)
	assert.Empty(t, hubSecret{credentials}.Load())
	assert.Equal(t, http.StatusNotFound, onHub("*", "DELETE", "/api/fleet/servers/"+edgeID).Code)

	require.Eventually(t, func() bool {
		entries, err := log.List(t.Context(), audit.Filter{Kind: "fleet"}, 10)
		require.NoError(t, err)
		got := map[string]string{}
		for _, e := range entries {
			got[e.Action+" "+string(e.Result)] = e.Name
		}
		return got["fleet.join ok"] == "Linie 1" && got["fleet.leave ok"] == "Linie 1" && len(got) >= 4
	}, 5*time.Second, 20*time.Millisecond)
}

// testWatching looks at the log and the debug output of the server that joined.
func testWatching(t *testing.T, hub string, tokens map[adminauth.Permission]string, e *engine.FlowEngine, log *slog.Logger, access func(body string) int) {
	watch := func(p adminauth.Permission, query string) (*websocket.Conn, int) {
		dialer := websocket.Dialer{Subprotocols: []string{"gored", "gored.token." + tokens[p]}}
		conn, answer, err := dialer.Dial("ws"+strings.TrimPrefix(hub, "http")+"/api/fleet/servers/"+edgeID+"/watch?"+query, nil)
		if err != nil {
			require.NotNil(t, answer, "%v", err)
			return nil, answer.StatusCode
		}
		t.Cleanup(func() { _ = conn.Close() })
		return conn, http.StatusSwitchingProtocols
	}
	// next is the next message that is not just a sign of life.
	next := func(conn *websocket.Conn) (m dto.FleetWatchMessage) {
		_ = conn.SetReadDeadline(time.Now().Add(10 * time.Second))
		for m.Type == "" || m.Type == dto.WatchAlive {
			m = dto.FleetWatchMessage{}
			require.NoError(t, conn.ReadJSON(&m))
		}
		return m
	}
	for _, p := range []adminauth.Permission{"read", "develop,deploy"} {
		_, code := watch(p, "what=log")
		assert.Equal(t, http.StatusForbidden, code, p)
	}
	_, code := watch("*", "what=files")
	assert.Equal(t, http.StatusBadRequest, code)
	_, code = watch("*", "what=debug&flow=../press")
	assert.Equal(t, http.StatusBadRequest, code)

	log.Warn("locked", "setupCode", "ABCD")
	conn, _ := watch("*", "what=log")
	assert.Equal(t, dto.FleetWatchMessage{Type: dto.WatchEnd, Reason: "denied"}, next(conn), "nothing is allowed at first")

	require.Equal(t, http.StatusOK, access(`{"log":true}`))
	require.Eventually(t, func() bool {
		conn, _ = watch("*", "what=log")
		return next(conn).Type == dto.WatchEntries
	}, 10*time.Second, 20*time.Millisecond)
	conn, _ = watch("*", "what=log")
	first := next(conn)
	require.Len(t, first.Log, 1)
	assert.Equal(t, []string{"WARN", "locked", "setupCode=…"}, []string{first.Log[0].Level, first.Log[0].Text, first.Log[0].Attributes})
	log.Error("no answer", "flow", "press")
	assert.Equal(t, "no answer", next(conn).Log[0].Text)
	debug, _ := watch("*", "what=debug&flow=press")
	assert.Equal(t, "denied", next(debug).Reason, "the log is allowed, debug is not")

	require.Equal(t, http.StatusOK, access(`{"debug":true}`))
	assert.Equal(t, dto.FleetWatchMessage{Type: dto.WatchEnd, Reason: "denied"}, next(conn), "taken back while somebody looks")

	saveFlow(t, e)
	require.Eventually(t, func() bool {
		debug, _ = watch("*", "what=debug&flow=press")
		m := next(debug)
		return m.Type == dto.WatchEntries && len(m.Debug) == 1 && m.Debug[0].NodeID == "d"
	}, 10*time.Second, 20*time.Millisecond)
	require.NoError(t, e.InjectMessage("press", "d", registry.Msg{"payload": strings.Repeat("x", 100_000)}))
	m := next(debug).Debug
	require.Len(t, m, 1)
	assert.Less(t, len(m[0].Payload.(string)), 10_000)
	gone, _ := watch("*", "what=debug&flow=nothing")
	assert.Equal(t, "gone", next(gone).Reason)
}

// saveFlow runs a debug node that got one message.
func saveFlow(t *testing.T, e *engine.FlowEngine) {
	flow := engine.NewFlow("press", "Press")
	flow.Nodes["d"] = &engine.Node{ID: "d", Type: "debug", Name: "Out", Config: map[string]any{"active": true}}
	require.NoError(t, e.Deploy(flow))
	require.NoError(t, e.InjectMessage("press", "d", registry.Msg{"payload": 1}))
	require.Eventually(t, func() bool { return len(e.GetDebugLog("press")) == 1 }, 10*time.Second, 5*time.Millisecond)
}

func TestAServerWithoutLoginsIsNoHub(t *testing.T) {
	hub, err := fleet.OpenHub("")
	require.NoError(t, err)
	_, h := newTestServerWith(t, routerOptions{Fleet: hub})
	answer := serve(h, withBody(request("POST", "/api/fleet/invitations", nil), "{}"))
	assert.Equal(t, http.StatusConflict, answer.Code)
	assert.Contains(t, answer.Body.String(), `"code":"logins"`)
	assert.Equal(t, http.StatusConflict, serve(h, withBody(request("POST", fleet.JoinPath, nil), "{}")).Code)
	assert.Equal(t, http.StatusConflict, serve(h, request("GET", fleet.ConnectPath, nil)).Code)
}
