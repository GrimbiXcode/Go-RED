package main

import (
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"github.com/GrimbiXcode/Go-RED/internal/adminauth"
	"github.com/GrimbiXcode/Go-RED/internal/dto"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestProjectVersions(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "project")
	e, h := newTestServerWith(t, routerOptions{Project: newProject(dir)})
	request := func(url, password string) map[string]any {
		return map[string]any{"req": map[string]any{"id": "req", "type": "http request",
			"config": map[string]any{"url": map[string]any{"type": "str", "value": url}, "authType": "basic", "username": "u", "password": password}}}
	}
	save := func(message string) dto.ProjectVersion {
		w := do(t, h, http.MethodPost, "/api/project/versions", dto.SaveVersionRequest{Message: message})
		require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
		var v dto.ProjectVersion
		decodeBody(t, w, &v)
		return v
	}
	assert.JSONEq(t, "[]", do(t, h, http.MethodGet, "/api/project/versions", nil).Body.String())

	createFlow(t, h, "one", "One")
	putFlow(t, h, "one", request("http://a.test/<x>", "hunter2"))
	w := do(t, h, http.MethodPost, "/api/subflows", map[string]any{"id": "sf", "name": "Sub"})
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	first := save("first")
	assert.Equal(t, "Go-RED", first.Author)
	assert.Equal(t, http.StatusConflict, do(t, h, http.MethodPost, "/api/project/versions", dto.SaveVersionRequest{Message: "again"}).Code)
	assert.Equal(t, http.StatusBadRequest, do(t, h, http.MethodPost, "/api/project/versions", dto.SaveVersionRequest{Message: " "}).Code)
	file, err := os.ReadFile(filepath.Join(dir, "flows", "one.json"))
	require.NoError(t, err)
	assert.Contains(t, string(file), "http://a.test/<x>")
	assert.NotContains(t, string(file), "hunter2")
	assert.NotContains(t, string(file), "updatedAt")

	// Deploying is no edit.
	require.NoError(t, e.DeployFlow("one"))
	assert.Equal(t, http.StatusConflict, do(t, h, http.MethodPost, "/api/project/versions", dto.SaveVersionRequest{Message: "deployed"}).Code)

	putFlow(t, h, "one", request("http://b.test", "changed"))
	second := save("second")
	assert.Equal(t, first.Hash, second.Parent)

	var content dto.ProjectContent
	decodeBody(t, do(t, h, http.MethodGet, "/api/project/versions/"+first.Hash, nil), &content)
	require.Len(t, content.Flows, 1)
	require.Len(t, content.Subflows, 1)
	assert.Equal(t, "One", content.Flows[0].Name)
	content = dto.ProjectContent{}
	decodeBody(t, do(t, h, http.MethodGet, "/api/project/versions/current", nil), &content)
	assert.Nil(t, content.Version)
	assert.Equal(t, "http://b.test", content.Flows[0].Nodes["req"].Config["url"].(map[string]any)["value"])

	restore := func(kind, id string) int {
		return do(t, h, http.MethodPost, "/api/project/restore", dto.RestoreRequest{Version: first.Hash, Kind: kind, ID: id}).Code
	}
	// Restoring keeps the password the node has now.
	require.Equal(t, http.StatusNoContent, restore("flow", "one"))
	stored := e.GetAllFlows()[0].Nodes["req"].Config
	assert.Equal(t, "http://a.test/<x>", stored["url"].(map[string]any)["value"])
	var deployed dto.DeployedFlow
	decodeBody(t, do(t, h, http.MethodGet, "/api/flows/one/deployed", nil), &deployed)
	assert.Equal(t, []string{"password"}, deployed.ChangedSecrets["req"], "changed, not lost")
	assert.Equal(t, "__PWRD__", stored["password"])

	// Deleted things come back.
	require.Equal(t, http.StatusOK, do(t, h, http.MethodDelete, "/api/flows/one", nil).Code)
	require.Equal(t, http.StatusOK, do(t, h, http.MethodDelete, "/api/subflows/sf", nil).Code)
	require.Equal(t, http.StatusNoContent, restore("flow", "one"))
	require.Equal(t, http.StatusNoContent, restore("subflow", "sf"))
	assert.Equal(t, http.StatusOK, do(t, h, http.MethodGet, "/api/flows/one", nil).Code)
	assert.Equal(t, http.StatusOK, do(t, h, http.MethodGet, "/api/subflows/sf", nil).Code)

	assert.Equal(t, http.StatusNotFound, restore("flow", "nope"))
	assert.Equal(t, http.StatusBadRequest, restore("other", "one"))
	assert.Equal(t, http.StatusNotFound, do(t, h, http.MethodGet, "/api/project/versions/HEAD", nil).Code)
}

func TestProjectAuthorAndPermission(t *testing.T) {
	_, none := newTestServer(t)
	assert.Equal(t, http.StatusNotFound, do(t, none, http.MethodGet, "/api/project/versions", nil).Code)

	h := usersServer(t, adminauth.PermissionNone)
	reader := bearer(loginAs(t, h, "reader", "reader-pw"))
	assert.Equal(t, http.StatusUnauthorized, serve(h, adminRequest(http.MethodGet, "/api/project/versions", "", nil)).Code)
	assert.Equal(t, http.StatusForbidden, serve(h, adminRequest(http.MethodPost, "/api/project/versions", `{"message":"x"}`, reader)).Code)
	assert.Equal(t, http.StatusForbidden, serve(h, adminRequest(http.MethodPost, "/api/project/restore", `{}`, reader)).Code)
}
