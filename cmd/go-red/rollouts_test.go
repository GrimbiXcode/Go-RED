package main

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/GrimbiXcode/Go-RED/internal/adminauth"
	"github.com/GrimbiXcode/Go-RED/internal/audit"
	"github.com/GrimbiXcode/Go-RED/internal/deploys"
	"github.com/GrimbiXcode/Go-RED/internal/dto"
	"github.com/GrimbiXcode/Go-RED/internal/engine"
	"github.com/GrimbiXcode/Go-RED/internal/fleet"
	"github.com/GrimbiXcode/Go-RED/internal/instance"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
	"github.com/GrimbiXcode/Go-RED/internal/state"
)

// edgeServer is a server that takes rollouts. open gets the options of its
// agent.
func edgeServer(t *testing.T, open func(state.DataDir, *state.CredentialStore, fleet.AgentOptions) *fleet.Agent) (*engine.FlowEngine, http.Handler, *audit.Log, *deploys.Store) {
	t.Helper()
	data, err := state.OpenDataDir(t.TempDir())
	require.NoError(t, err)
	log, err := audit.Open(data, audit.Options{})
	require.NoError(t, err)
	t.Cleanup(func() { log.Close() })
	creds, _, err := state.OpenCredentialStore(data, state.CredentialOptions{})
	require.NoError(t, err)
	reg := registry.GetGlobalRegistry()
	store, err := deploys.Open(data, deploys.Options{Credentials: creds, SecretFields: reg.SecretFields})
	require.NoError(t, err)
	t.Cleanup(func() { store.Close() })
	e, h := newTestServerWith(t, routerOptions{Audit: log, Deploys: store, Credentials: creds, OpenAgent: func(o fleet.AgentOptions) *fleet.Agent { return open(data, creds, o) }})
	e.SetDeployLog(store)
	return e, h, log, store
}

const (
	lineBroker = `{"id":"b","type":"mqtt-broker","name":"Broker","config":{"url":"tcp://127.0.0.1:1"PASSWORD}}`
	lineFlow   = `{"nodes":{"d":{"id":"d","type":"debug","name":"NAME","config":{}},"s":{"id":"s","type":"subflow:scale","config":{}},"c":{"id":"c","type":"mqtt in","name":"In","config":{"broker":"b","topic":"x"}}},"connections":[]}`
)

type jsonText = json.RawMessage

func TestInstallerPutsEverythingBack(t *testing.T) {
	var x fleet.Installer
	e, h, _, store := edgeServer(t, func(_ state.DataDir, _ *state.CredentialStore, o fleet.AgentOptions) *fleet.Agent {
		x = o.Installer
		return nil
	})
	call := func(method, target, body string) *httptest.ResponseRecorder {
		t.Helper()
		w := serve(h, withBody(request(method, target, nil), body))
		require.Less(t, w.Code, 300, "%s %s: %s", method, target, w.Body.String())
		return w
	}
	flow := func(name string) string { return strings.ReplaceAll(lineFlow, "NAME", name) }
	name := func() string {
		f, err := e.GetFlow("line")
		require.NoError(t, err)
		return f.Nodes["d"].Name
	}
	password := func() any {
		state, err := e.DraftState(engine.SharedFlowID)
		require.NoError(t, err)
		return state.Flow.Nodes["b"].Config["password"]
	}
	runs := func() string {
		_, id, err := store.List("line")
		require.NoError(t, err)
		_, state, err := store.Get("line", id)
		require.NoError(t, err)
		return state.Flow.Nodes["d"].Name
	}
	content := func(flowName, subflow, url string) jsonText {
		files := map[string]any{
			"flows/line.json":     jsonText(strings.ReplaceAll(flow(flowName), `{"nodes"`, `{"id":"line","name":"Line","nodes"`)),
			"subflows/scale.json": jsonText(`{"id":"scale","name":"` + subflow + `","nodes":{},"connections":[],"inputs":[],"outputs":[]}`),
			"nodes/b.json":        jsonText(`{"id":"_shared","name":"","nodes":{"b":{"id":"b","type":"mqtt-broker","name":"Broker","config":{"url":"` + url + `"}}},"connections":[]}`),
		}
		data, err := json.Marshal(map[string]any{"files": files})
		require.NoError(t, err)
		return data
	}
	offer := fleet.Offer{ID: "r.1", By: "anna", MaxErrors: 0}

	// On a server that has none of it.
	record, err := x.Prepare(offer, content("one", "Scale", "tcp://127.0.0.1:1"), nil)
	require.NoError(t, err)
	record, err = x.Install(offer, content("one", "Scale", "tcp://127.0.0.1:1"), record)
	require.NoError(t, err)
	assert.Equal(t, "one", name())
	assert.True(t, e.IsDeployed("line"))
	assert.Empty(t, x.Trouble(offer, record))
	entries, _, err := store.List("line")
	require.NoError(t, err)
	assert.Equal(t, []any{engine.KindRollout, "anna (hub)"}, []any{entries[0].Kind, entries[0].By})
	after, err := x.Undo(offer, record)
	require.NoError(t, err)
	_, err = e.GetFlow("line")
	assert.ErrorIs(t, err, engine.ErrFlowNotFound)
	_, err = e.GetSubflow("scale")
	assert.ErrorIs(t, err, engine.ErrSubflowNotFound)

	// Again; then the server gets a password and its own edit.
	record, err = x.Prepare(offer, content("one", "Scale", "tcp://127.0.0.1:1"), after)
	require.NoError(t, err)
	record, err = x.Install(offer, content("one", "Scale", "tcp://127.0.0.1:1"), record)
	require.NoError(t, err)
	call("PUT", "/api/flows/_shared", `{"nodes":{"b":`+strings.ReplaceAll(lineBroker, "PASSWORD", `,"password":"pw"`)+`}}`)
	next := fleet.Offer{ID: "s.1", MaxErrors: -1}
	two := content("two", "Scale 2", "tcp://127.0.0.1:2")
	installed, err := x.Prepare(next, two, record)
	require.NoError(t, err, "a password is no change of the flows")
	installed, err = x.Install(next, two, installed)
	require.NoError(t, err)
	assert.Equal(t, []any{"two", "two", "pw"}, []any{name(), runs(), password()})
	back, err := x.Undo(next, installed)
	require.NoError(t, err)
	assert.Equal(t, []any{"one", "one", "pw"}, []any{name(), runs(), password()})
	sf, err := e.GetSubflow("scale")
	require.NoError(t, err)
	assert.Equal(t, "Scale", sf.Name)

	time.Sleep(time.Millisecond)
	call("PUT", "/api/flows/line", flow("mine"))
	var why *fleet.Refusal
	_, err = x.Prepare(next, two, back)
	require.ErrorAs(t, err, &why)
	assert.Equal(t, fleet.Refusal{Reason: fleet.ReasonChanged, Text: "Line"}, *why)
	next.Overwrite = true
	installed, err = x.Prepare(next, two, back)
	require.NoError(t, err)
	installed, err = x.Install(next, two, installed)
	require.NoError(t, err)
	assert.Equal(t, "two", runs())
	require.NoError(t, e.Undeploy("line"))
	assert.Equal(t, "the flow Line does not run", x.Trouble(next, installed))
	_, err = x.Undo(next, installed)
	require.NoError(t, err)
	assert.Equal(t, []any{"mine", "one"}, []any{name(), runs()}, "the edit is there, and runs as little as before")
	assert.True(t, e.IsDeployed("line"))

	// A flow that did not run does not run afterwards.
	require.NoError(t, e.Undeploy("line"))
	installed, err = x.Prepare(next, two, back)
	require.NoError(t, err)
	installed, err = x.Install(next, two, installed)
	require.NoError(t, err)
	_, err = x.Undo(next, installed)
	require.NoError(t, err)
	assert.False(t, e.IsDeployed("line"))
	assert.Equal(t, "mine", name())

	// What cannot run here.
	_, err = x.Prepare(next, jsonText(`{"files":{"flows/z.json":{"name":"Z","nodes":{"a":{"type":"plc 9000","config":{}},"b":{"type":"subflow:gone","config":{}}},"connections":[]}}}`), nil)
	require.ErrorAs(t, err, &why)
	assert.Equal(t, fleet.Refusal{Reason: fleet.ReasonMissing, Text: "plc 9000, subflow:gone"}, *why)
	for _, bad := range []string{`{`, `{"files":{}}`, `{"files":{"flows/../x.json":{}}}`, `{"files":{"points/points.json":{}}}`, `{"files":{"flows/_shared.json":{}}}`} {
		_, err = x.Prepare(next, jsonText(bad), nil)
		require.ErrorAs(t, err, &why, bad)
		assert.Equal(t, fleet.ReasonContent, why.Reason)
	}

	// One that does not start leaves everything as it was.
	broken := jsonText(`{"files":{"flows/line.json":{"name":"Line","nodes":{"d":{"type":"debug","name":"broken","config":{"output":"nonsense"}}},"connections":[]}}}`)
	installed, err = x.Prepare(next, broken, nil)
	require.NoError(t, err)
	_, err = x.Install(next, broken, installed)
	require.Error(t, err)
	_, err = x.Undo(next, installed)
	require.NoError(t, err)
	assert.Equal(t, "mine", name())
}

func TestRolloutFromTheHub(t *testing.T) {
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
	opts.Rollouts = openRollouts(data.Base(), opts.Fleet, log)
	t.Cleanup(opts.Rollouts.Close)
	_, h := newTestServerWith(t, opts)
	hubServer := httptest.NewServer(h)
	t.Cleanup(func() { opts.Fleet.Close(); hubServer.Close() })
	call := func(p adminauth.Permission, method, path, body string, out any) *httptest.ResponseRecorder {
		w := serve(h, withBody(request(method, path, bearer(tokens[p])), body))
		if out != nil {
			decodeBody(t, w, out)
		}
		return w
	}
	require.Equal(t, http.StatusCreated, call("*", "POST", "/api/flows", `{"id":"line","name":"Line"}`, nil).Code)
	require.Equal(t, http.StatusOK, call("*", "PUT", "/api/flows/line", `{"nodes":{"d":{"id":"d","type":"debug","name":"one","config":{}},"b":`+strings.ReplaceAll(lineBroker, "PASSWORD", `,"password":"secret-pw"`)+`}}`, nil).Code)
	require.Equal(t, http.StatusCreated, call("*", "POST", "/api/flows", `{"id":"blank","name":"Blank"}`, nil).Code)
	var invitation dto.FleetInvitation
	call("*", "POST", "/api/fleet/invitations", "", &invitation)

	instance.Set(instance.Identity{ID: edgeID, Name: "Linie 1"})
	var agent *fleet.Agent
	e, _, edgeLog, _ := edgeServer(t, func(d state.DataDir, c *state.CredentialStore, o fleet.AgentOptions) *fleet.Agent {
		agent = openAgent(d.Base(), c, o)
		return agent
	})
	t.Cleanup(agent.Close)
	require.NoError(t, agent.Join(t.Context(), hubServer.URL, invitation.Code, ""))
	require.NoError(t, agent.Allow(fleet.Access{Rollout: true}, false))

	const body = `{"name":"July","flows":["line"],"servers":["` + edgeID + `"],"stages":[{"count":1}],"maxErrors":0}`
	assert.Equal(t, http.StatusForbidden, call("read", "POST", "/api/fleet/rollouts", body, nil).Code)
	for bad, status := range map[string]int{
		`{"name":"x","servers":["a"]}`:                                                          http.StatusBadRequest,
		`{"name":" ","flows":["line"]}`:                                                         http.StatusBadRequest,
		`{"name":"x","flows":["blank"],"servers":["` + edgeID + `"]}`:                           http.StatusBadRequest,
		`{"name":"x","flows":["nope"]}`:                                                         http.StatusNotFound,
		`{"name":"x","flows":["line"],"minutes":-1}`:                                            http.StatusBadRequest,
		`{"name":"x","flows":["line"],"maxErrors":-2}`:                                          http.StatusBadRequest,
		`{"name":"x","flows":["line"],"servers":["a"]}`:                                         http.StatusBadRequest,
		`{"name":"x","flows":["line"],"servers":["` + edgeID + `"],"stages":[{"percent":300}]}`: http.StatusBadRequest,
	} {
		assert.Equal(t, status, call("*", "POST", "/api/fleet/rollouts", bad, nil).Code, bad)
	}
	var made dto.Rollout
	w := call("*", "POST", "/api/fleet/rollouts", body, &made)
	require.Equal(t, http.StatusCreated, w.Code)
	assert.Equal(t, []string{"Broker"}, made.Secrets)
	assert.Equal(t, "somebody", made.By)
	find := func() dto.Rollout {
		var list dto.Rollouts
		call("read", "GET", "/api/fleet/rollouts", "", &list)
		require.Len(t, list.Rollouts, 1)
		return list.Rollouts[0]
	}
	require.Eventually(t, func() bool { return find().State == fleet.RolloutDone }, 20*time.Second, 20*time.Millisecond)
	assert.True(t, e.IsDeployed("line"))
	draft, err := e.DraftState("line")
	require.NoError(t, err)
	assert.Nil(t, draft.Flow.Nodes["b"].Config["password"], "secrets stay on the hub")
	assert.Equal(t, http.StatusConflict, call("*", "POST", "/api/fleet/rollouts/"+made.ID+"/retry", "", nil).Code)
	assert.Equal(t, http.StatusNotFound, call("*", "POST", "/api/fleet/rollouts/x/undo", "", nil).Code)
	assert.Equal(t, http.StatusOK, call("*", "POST", "/api/fleet/rollouts/"+made.ID+"/undo", "", nil).Code)
	require.Eventually(t, func() bool { return find().State == fleet.RolloutUndone }, 20*time.Second, 20*time.Millisecond)
	_, err = e.GetFlow("line")
	assert.True(t, errors.Is(err, engine.ErrFlowNotFound))

	// Only servers of the fleet get the flows.
	assert.Equal(t, http.StatusUnauthorized, call("*", "GET", fleet.ContentPath+"?rollout="+made.ID+".1", "", nil).Code)
	actions := func(l *audit.Log) []string {
		entries, err := l.List(t.Context(), audit.Filter{Kind: "fleet"}, 100)
		require.NoError(t, err)
		var out []string
		for _, x := range entries {
			text := x.Action
			if s, ok := x.Details["state"].(string); ok {
				text += " " + s
			}
			out = append(out, text)
		}
		return out
	}
	// The entries come a moment after the state.
	for l, want := range map[*audit.Log][]string{
		log:     {"fleet.rollout", "fleet.rolloutState done", "fleet.rolloutAction", "fleet.rolloutState undone"},
		edgeLog: {"fleet.receive trial", "fleet.receive done", "fleet.receive undone"},
	} {
		assert.EventuallyWithT(t, func(c *assert.CollectT) { assert.Subset(c, actions(l), want) }, 5*time.Second, 20*time.Millisecond)
	}
}
