package main

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/GrimbiXcode/Go-RED/internal/audit"
	"github.com/GrimbiXcode/Go-RED/internal/dto"
	"github.com/GrimbiXcode/Go-RED/internal/engine"
	"github.com/GrimbiXcode/Go-RED/internal/fleet"
	"github.com/GrimbiXcode/Go-RED/internal/instance"
	"github.com/GrimbiXcode/Go-RED/internal/state"
)

// TestStandby runs a hub and two servers of a standby group through the REST
// API. What happens when something fails is tested in internal/fleet.
func TestStandby(t *testing.T) {
	was := instance.Current()
	t.Cleanup(func() { instance.Set(was) })
	instance.Set(instance.Identity{ID: hubID, Name: "Hub"})
	_, _, tokens, opts := accessServer(t, "*", "read")
	var err error
	opts.Fleet, err = fleet.OpenHub("")
	require.NoError(t, err)
	data, err := state.OpenDataDir(t.TempDir())
	require.NoError(t, err)
	log, err := audit.Open(data, audit.Options{})
	require.NoError(t, err)
	t.Cleanup(func() { _ = log.Close() })
	opts.Audit = log
	opts.Standbys = openStandbys(data.Base(), opts.Fleet, log)
	_, h := newTestServerWith(t, opts)
	hubServer := httptest.NewServer(h)
	t.Cleanup(func() { opts.Fleet.Close(); hubServer.Close() })
	call := func(method, path, body string, out any) int {
		w := serve(h, withBody(request(method, path, bearer(tokens["*"])), body))
		if out != nil {
			decodeBody(t, w, out)
		}
		return w.Code
	}

	type edge struct {
		id     string
		engine *engine.FlowEngine
		http.Handler
	}
	var edges []edge
	for _, id := range []string{"aaaaaaaa-0000-4000-8000-000000000001", "aaaaaaaa-0000-4000-8000-000000000002"} {
		instance.Set(instance.Identity{ID: id, Name: "Server " + id[len(id)-1:]})
		var agent *fleet.Agent
		e, handler, _, _ := edgeServer(t, func(d state.DataDir, creds *state.CredentialStore, o fleet.AgentOptions) *fleet.Agent {
			agent = openAgent(d.Base(), creds, o)
			return agent
		})
		t.Cleanup(func() { agent.Close() })
		_, err := e.CreateFlow("line", "Line", "")
		require.NoError(t, err)
		require.Equal(t, http.StatusOK, serve(handler, withBody(request("PUT", "/api/flows/line", nil), `{"nodes":{"d":{"id":"d","type":"debug","name":"one","config":{}}}}`)).Code)
		require.NoError(t, e.DeployFlow("line"))
		var invitation dto.FleetInvitation
		call("POST", "/api/fleet/invitations", "", &invitation)
		require.Equal(t, http.StatusOK, serve(handler, withBody(request("PUT", "/api/hub", nil), `{"url":"`+hubServer.URL+`","code":"`+invitation.Code+`"}`)).Code)
		edges = append(edges, edge{id, e, handler})
	}
	a, b := edges[0], edges[1]
	group := `{"name":"Halle 1","servers":["` + a.id + `","` + b.id + `"],"active":"` + a.id + `"}`
	var problem dto.ErrorResponse
	assert.Equal(t, http.StatusConflict, call("POST", "/api/fleet/standby", group, &problem))
	assert.Equal(t, "notallowed", problem.Code)
	assert.Equal(t, http.StatusBadRequest, call("POST", "/api/fleet/standby", `{"name":"x","servers":[]}`, &problem))
	assert.Equal(t, "size", problem.Code)
	for _, x := range edges {
		require.Equal(t, http.StatusOK, serve(x, withBody(request("PUT", "/api/hub/access", nil), `{"standby":true}`)).Code)
	}
	var made dto.StandbyGroup
	require.Eventually(t, func() bool { return call("POST", "/api/fleet/standby", group, nil) == http.StatusCreated }, 10*time.Second, 20*time.Millisecond)

	status := func(x edge) (out dto.Standby, code int) {
		decodeBody(t, serve(x, request("GET", "/api/standby", nil)), &out)
		return out, serve(x, request("GET", "/api/active", nil)).Code
	}
	active := func(x, other edge) {
		t.Helper()
		require.Eventually(t, func() bool {
			d, code := status(x)
			o, not := status(other)
			return d.Held && d.Active && code == http.StatusOK && o.Held && !o.Active && not == http.StatusServiceUnavailable && other.engine.Passive() && !x.engine.Passive()
		}, 10*time.Second, 10*time.Millisecond)
	}
	active(a, b)
	require.Eventually(t, func() bool { d, _ := status(b); return d.Holder != "" }, 10*time.Second, 10*time.Millisecond)
	d, _ := status(b)
	assert.Equal(t, []any{"Halle 1", "reserve"}, []any{d.Group, d.Reason})
	assert.Contains(t, serve(b, request("GET", "/metrics", nil)).Body.String(), "gored_active 0")

	var list dto.StandbyGroups
	call("GET", "/api/fleet/standby", "", &list)
	require.Len(t, list.Groups, 1)
	made = list.Groups[0]
	assert.Equal(t, []any{"Halle 1", 30, 45, a.id, false}, []any{made.Name, made.Seconds, made.Takeover, made.Holder, made.Lost})
	assert.Contains(t, serve(h, request("GET", "/metrics", bearer(tokens["*"]))).Body.String(), `gored_standby_active{group="Halle 1",server="`+a.id+`"} 1`)

	// The hub can compare what they run.
	hashes := func() []string {
		var f dto.Fleet
		call("GET", "/api/fleet", "", &f)
		var out []string
		for _, s := range f.Servers {
			if s.Status != nil && len(s.Status.Flows) == 1 {
				out = append(out, s.Status.Flows[0].Hash)
			}
		}
		return out
	}
	require.Eventually(t, func() bool { h := hashes(); return len(h) == 2 && h[0] != "" && h[0] == h[1] }, 10*time.Second, 20*time.Millisecond)

	assert.Equal(t, http.StatusConflict, call("DELETE", "/api/fleet/servers/"+a.id, "", &problem))
	assert.Equal(t, "member", problem.Code)
	assert.Equal(t, http.StatusOK, call("POST", "/api/fleet/standby/"+made.ID+"/active", `{"server":"`+b.id+`"}`, nil))
	active(b, a)
	assert.Equal(t, http.StatusConflict, call("POST", "/api/fleet/standby/"+made.ID+"/active", `{"server":"x"}`, nil))
	assert.Equal(t, http.StatusNotFound, call("DELETE", "/api/fleet/standby/x", "", nil))

	// On its own, only on purpose.
	answer := serve(a, withBody(request("PUT", "/api/hub/access", nil), `{}`))
	assert.Equal(t, http.StatusConflict, answer.Code)
	assert.Contains(t, answer.Body.String(), `"held"`)
	assert.Equal(t, http.StatusConflict, serve(a, request("DELETE", "/api/hub", nil)).Code)

	require.Equal(t, http.StatusNoContent, call("DELETE", "/api/fleet/standby/"+made.ID, "", nil))
	require.Eventually(t, func() bool {
		x, _ := status(a)
		y, _ := status(b)
		return x.Reason == "orphan" && !y.Held && y.Active
	}, 10*time.Second, 10*time.Millisecond)
	require.Equal(t, http.StatusOK, serve(a, withBody(request("PUT", "/api/hub/access?alone=true", nil), `{}`)).Code)
	require.Eventually(t, func() bool { d, code := status(a); return !d.Held && d.Active && code == 200 && !a.engine.Passive() }, 10*time.Second, 10*time.Millisecond)

	require.Eventually(t, func() bool {
		entries, err := log.List(t.Context(), audit.Filter{Kind: "fleet"}, 100)
		require.NoError(t, err)
		got := map[string]int{}
		for _, e := range entries {
			got[e.Action]++
		}
		return got["fleet.standbyState"] >= 3 && got["fleet.createStandby"] >= 1 && got["fleet.switchStandby"] >= 1 && got["fleet.deleteStandby"] >= 1
	}, 5*time.Second, 20*time.Millisecond)
}
