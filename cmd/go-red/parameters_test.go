package main

import (
	"fmt"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/GrimbiXcode/Go-RED/internal/adminauth"
	"github.com/GrimbiXcode/Go-RED/internal/audit"
	"github.com/GrimbiXcode/Go-RED/internal/dto"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
	"github.com/GrimbiXcode/Go-RED/internal/state"
)

func TestParameters(t *testing.T) {
	data, err := state.OpenDataDir(t.TempDir())
	require.NoError(t, err)
	log, err := audit.Open(data, audit.Options{})
	require.NoError(t, err)
	t.Cleanup(func() { log.Close() })
	creds, _, err := state.OpenCredentialStore(data, state.CredentialOptions{})
	require.NoError(t, err)
	_, _, tokens, opts := accessServer(t, adminauth.PermissionAll, adminauth.PermissionRead)
	opts.Audit = log
	opts.Parameters, err = state.OpenParameters(data, creds)
	require.NoError(t, err)
	_, h := newTestServerWith(t, opts)
	admin, reader := bearer(tokens[adminauth.PermissionAll]), bearer(tokens[adminauth.PermissionRead])
	call := func(method, target, body string, status int, out any) string {
		t.Helper()
		w := serve(h, withBody(request(method, target, admin), body))
		require.Equal(t, status, w.Code, "%s %s: %s", method, target, w.Body.String())
		if out != nil {
			decodeBody(t, w, out)
		}
		return w.Body.String()
	}

	call("PUT", "/api/flows/f", "", http.StatusBadRequest, nil)
	var created dto.Flow
	call("POST", "/api/flows", `{"name":"Line"}`, http.StatusCreated, &created)
	call("PUT", "/api/flows/"+created.ID, `{"name":"Line","config":{"environment":{}},"connections":[],"nodes":{
		"r":{"id":"r","type":"http request","config":{"method":"GET","url":{"type":"str","value":"${URL}"},"authType":"basic","user":"u","password":"${PASS}"}}}}`, http.StatusOK, nil)

	var got dto.ParametersResponse
	call("GET", "/api/parameters", "", http.StatusOK, &got)
	require.Len(t, got.Missing, 2)
	assert.Equal(t, "URL", got.Missing[1].Name)
	assert.Equal(t, []dto.ConfigNodeUse{{Container: dto.NodeContainer{Kind: "flow", ID: created.ID, Name: "Line"}, Nodes: 1}}, got.Missing[1].UsedIn)
	assert.Contains(t, call("POST", "/api/flows/"+created.ID+"/deploy", "", http.StatusUnprocessableEntity, nil), "no parameter")

	put := func(revision int64, url, pass string) string {
		return fmt.Sprintf(`{"revision":%d,"parameters":[{"name":"URL","kind":"text","value":%q},{"name":"PASS","kind":"secret","value":%q,"description":"For the press"}]}`, revision, url, pass)
	}
	body := call("PUT", "/api/parameters", put(0, "http://127.0.0.1:1/a", "hunter2"), http.StatusOK, &got)
	assert.NotContains(t, body, "hunter2")
	assert.Equal(t, dto.Parameter{Name: "PASS", Kind: "secret", Value: registry.SecretPlaceholder, Description: "For the press"}, got.Parameters[0])
	assert.Empty(t, got.Missing)
	assert.Len(t, got.Uses, 2)
	call("POST", "/api/flows/"+created.ID+"/deploy", "", http.StatusOK, nil)

	call("PUT", "/api/parameters", put(0, "x", "y"), http.StatusConflict, nil)
	call("PUT", "/api/parameters", `{"revision":1,"parameters":[{"name":"1","kind":"text","value":""}]}`, http.StatusUnprocessableEntity, nil)
	call("PUT", "/api/parameters", put(1, "http://127.0.0.1:1/b", registry.SecretPlaceholder), http.StatusOK, &got)
	assert.Equal(t, []dto.NodeContainer{{Kind: "flow", ID: created.ID, Name: "Line"}}, got.Outdated)

	var applied dto.DeployAllResponse
	call("POST", "/api/parameters/apply", "", http.StatusOK, &applied)
	require.Len(t, applied.Results, 1)
	assert.Equal(t, dto.FlowStatusRunning, applied.Results[0].Status)
	got = dto.ParametersResponse{}
	call("GET", "/api/parameters", "", http.StatusOK, &got)
	assert.Empty(t, got.Outdated)

	assert.Equal(t, http.StatusOK, serve(h, request("GET", "/api/parameters", reader)).Code)
	assert.Equal(t, http.StatusForbidden, serve(h, withBody(request("PUT", "/api/parameters", reader), put(2, "x", "y"))).Code)
	assert.Equal(t, http.StatusForbidden, serve(h, request("POST", "/api/parameters/apply", reader)).Code)

	var changes []map[string]any
	require.NoError(t, log.Each(t.Context(), audit.Filter{}, func(e audit.Entry) error {
		if e.Action == "parameter.change" {
			assert.NotContains(t, fmt.Sprint(e.Details), "hunter2")
			if e.Details["added"] != nil || e.Details["changed"] != nil {
				changes = append(changes, e.Details)
			}
		}
		return nil
	}))
	named := func(name string) any { return map[string]any{"id": name, "type": "parameter", "name": name} }
	assert.ElementsMatch(t, []map[string]any{{"added": []any{named("PASS"), named("URL")}}, {"changed": []any{named("URL")}}}, changes)
}
