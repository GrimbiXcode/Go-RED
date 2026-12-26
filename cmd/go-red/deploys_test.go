package main

import (
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/GrimbiXcode/Go-RED/internal/adminauth"
	"github.com/GrimbiXcode/Go-RED/internal/audit"
	"github.com/GrimbiXcode/Go-RED/internal/deploys"
	"github.com/GrimbiXcode/Go-RED/internal/dto"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
	"github.com/GrimbiXcode/Go-RED/internal/state"
)

// deployServer keeps deployed states, versions and a log.
func deployServer(t *testing.T) (http.Handler, map[adminauth.Permission]string, *audit.Log) {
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

	_, _, tokens, opts := accessServer(t, adminauth.PermissionAll, adminauth.PermissionRead)
	opts.Audit, opts.Deploys, opts.Credentials, opts.Project = log, store, creds, newProject(data.Project())
	e, h := newTestServerWith(t, opts)
	e.SetDeployLog(store)
	return h, tokens, log
}

func TestDeploysAndRollback(t *testing.T) {
	h, tokens, log := deployServer(t)
	admin := bearer(tokens[adminauth.PermissionAll])
	call := func(method, target, body string, status int, out any) {
		t.Helper()
		w := serve(h, withBody(request(method, target, admin), body))
		require.Equal(t, status, w.Code, "%s %s: %s", method, target, w.Body.String())
		if out != nil {
			decodeBody(t, w, out)
		}
	}
	put := func(text string) {
		t.Helper()
		time.Sleep(time.Millisecond)
		call("PUT", "/api/flows/f", fmt.Sprintf(`{"nodes":{"b":{"id":"b","type":"mqtt-broker","name":%q,"config":{"url":"tcp://127.0.0.1:1","username":"u","password":"hidden-pw"}}}}`, text), http.StatusOK, nil)
	}
	call("POST", "/api/flows", `{"id":"f","name":"Line 1"}`, http.StatusCreated, nil)
	put("one")
	call("POST", "/api/project/versions", `{"message":"First version"}`, http.StatusCreated, nil)
	call("POST", "/api/flows/f/deploy", "", http.StatusOK, nil)
	put("two")
	call("POST", "/api/deploy", `{"mode":"flows"}`, http.StatusOK, nil)

	var list []dto.FlowDeploy
	call("GET", "/api/flows/f/deploys", "", http.StatusOK, &list)
	require.Len(t, list, 2)
	assert.True(t, list[0].Running)
	assert.False(t, list[1].Running)
	assert.NotEmpty(t, list[1].By)
	assert.Nil(t, list[0].Version)
	require.NotNil(t, list[1].Version, "the same as a saved version")
	assert.Equal(t, "First version", list[1].Version.Message)

	w := serve(h, request("GET", fmt.Sprintf("/api/flows/f/deploys/%d", list[1].ID), admin))
	require.Equal(t, http.StatusOK, w.Code)
	assert.NotContains(t, w.Body.String(), "hidden-pw")
	var kept dto.FlowDeployState
	decodeBody(t, w, &kept)
	assert.Equal(t, "one", kept.Flow.Nodes["b"].Name)
	assert.Equal(t, registry.SecretPlaceholder, kept.Flow.Nodes["b"].Config["password"])
	assert.Empty(t, kept.Dependencies)

	back := fmt.Sprintf(`{"deploy":%d}`, list[1].ID)
	assert.Equal(t, http.StatusForbidden, serve(h, withBody(request("POST", "/api/flows/f/rollback", bearer(tokens[adminauth.PermissionRead])), back)).Code)
	var answer dto.DeployResponse
	call("POST", "/api/flows/f/rollback", back, http.StatusOK, &answer)
	assert.Equal(t, dto.FlowStatusRunning, answer.Status)
	var flow dto.Flow
	call("GET", "/api/flows/f", "", http.StatusOK, &flow)
	assert.Equal(t, "one", flow.Nodes["b"].Name)
	call("GET", "/api/flows/f/deploys", "", http.StatusOK, &list)
	require.Len(t, list, 3)
	assert.Equal(t, "rollback", list[0].Kind)
	assert.Equal(t, list[2].ID, list[0].From)
	require.NotNil(t, list[0].Version)

	call("POST", "/api/flows/f/undeploy", "", http.StatusOK, nil)
	list = nil
	call("GET", "/api/flows/f/deploys", "", http.StatusOK, &list)
	assert.False(t, list[0].Running, "a stopped flow runs with nothing")

	call("GET", "/api/flows/f/deploys/999", "", http.StatusNotFound, nil)
	call("GET", "/api/flows/f/deploys/x", "", http.StatusBadRequest, nil)
	call("GET", "/api/flows/nope/deploys", "", http.StatusNotFound, nil)
	call("POST", "/api/flows/f/rollback", `{"deploy":999}`, http.StatusNotFound, nil)
	call("POST", "/api/flows/f/rollback", `{"deploy":1,"mode":"other"}`, http.StatusUnprocessableEntity, nil)

	entries, err := log.List(t.Context(), audit.Filter{Kind: "flow", Target: "f"}, 100)
	require.NoError(t, err)
	var ok *audit.Entry
	for i := range entries {
		if entries[i].Result == audit.OK && entries[i].Action == "flow.rollback" {
			ok = &entries[i]
		}
	}
	require.NotNil(t, ok)
	assert.Equal(t, "f", ok.Target)
	assert.Equal(t, "deploy", ok.Details["kind"])
	assert.NotEmpty(t, ok.Details["to"])
}

func TestNoKeptDeploys(t *testing.T) {
	_, h := newTestServer(t)
	require.Equal(t, http.StatusCreated, do(t, h, "POST", "/api/flows", map[string]any{"id": "f", "name": "F"}).Code)
	assert.Equal(t, http.StatusNotFound, do(t, h, "GET", "/api/flows/f/deploys", nil).Code)
	assert.Equal(t, http.StatusNotFound, do(t, h, "POST", "/api/flows/f/rollback", map[string]any{"deploy": 1}).Code)
}
