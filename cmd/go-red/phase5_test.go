package main

import (
	"net/http"
	"testing"

	"github.com/GrimbiXcode/Go-RED/internal/dto"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestGetLinks(t *testing.T) {
	_, h := newTestServer(t)

	w := do(t, h, http.MethodGet, "/api/links", nil)
	require.Equal(t, http.StatusOK, w.Code)
	assert.JSONEq(t, "[]", w.Body.String(), "an empty list, not null")

	require.Equal(t, http.StatusCreated, do(t, h, http.MethodPost, "/api/flows", dto.FlowCreateRequest{ID: "lib", Name: "Library"}).Code)
	w = do(t, h, http.MethodPut, "/api/flows/lib", map[string]any{
		"nodes": map[string]any{
			"in1": map[string]any{"id": "in1", "type": "link in", "name": "double"},
			"dbg": map[string]any{"id": "dbg", "type": "debug"},
		},
	})
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())

	w = do(t, h, http.MethodGet, "/api/links", nil)
	require.Equal(t, http.StatusOK, w.Code)
	var got []dto.LinkTarget
	decodeBody(t, w, &got)
	assert.Equal(t, []dto.LinkTarget{{FlowID: "lib", FlowName: "Library", NodeID: "in1", Name: "double"}}, got)
}

func TestImportNodeREDLinksFollowNewFlowIDs(t *testing.T) {
	e, h := newTestServer(t)
	export := []map[string]any{
		{"id": "tab.a", "type": "tab", "label": "A"},
		{"id": "tab.b", "type": "tab", "label": "B"},
		{"id": "call", "type": "link call", "z": "tab.a", "links": []any{"in.b"}, "linkType": "static", "timeout": "5", "x": 1, "y": 1, "wires": []any{[]any{}}},
		{"id": "in.b", "type": "link in", "z": "tab.b", "x": 1, "y": 1, "wires": []any{[]any{"ret"}}},
		{"id": "ret", "type": "link out", "z": "tab.b", "mode": "return", "links": []any{}, "x": 1, "y": 1, "wires": []any{}},
	}
	w := do(t, h, http.MethodPost, "/api/flows/import", export)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var resp struct {
		Flows []struct {
			FlowID     string `json:"flowId"`
			OriginalID string `json:"originalId"`
		} `json:"flows"`
	}
	decodeBody(t, w, &resp)
	require.Len(t, resp.Flows, 2)
	ids := map[string]string{}
	for _, f := range resp.Flows {
		ids[f.OriginalID] = f.FlowID
	}

	a, err := e.GetFlow(ids["tab.a"])
	require.NoError(t, err)
	assert.Equal(t, ids["tab.b"]+":in.b", a.Nodes["call"].Config["links"])
	require.NoError(t, e.DeployFlow(ids["tab.b"]))
	require.NoError(t, e.DeployFlow(ids["tab.a"]))
}

func TestDeployModesREST(t *testing.T) {
	e, h := newTestServer(t)
	for _, id := range []string{"one", "two"} {
		require.Equal(t, http.StatusCreated, do(t, h, http.MethodPost, "/api/flows", dto.FlowCreateRequest{ID: id, Name: id}).Code)
		w := do(t, h, http.MethodPut, "/api/flows/"+id, map[string]any{
			"nodes": map[string]any{"n": map[string]any{"id": "n", "type": "debug"}},
		})
		require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	}
	w := do(t, h, http.MethodPost, "/api/flows/one/deploy?mode=nodes", nil)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.Equal(t, http.StatusUnprocessableEntity, do(t, h, http.MethodPost, "/api/flows/one/deploy?mode=bogus", nil).Code)

	w = do(t, h, http.MethodPut, "/api/flows/one", map[string]any{
		"nodes": map[string]any{"n": map[string]any{"id": "n", "type": "debug", "name": "renamed"}},
	})
	require.Equal(t, http.StatusOK, w.Code)
	w = do(t, h, http.MethodPost, "/api/deploy", dto.DeployRequest{Mode: "nodes"})
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var resp dto.DeployAllResponse
	decodeBody(t, w, &resp)
	require.Len(t, resp.Results, 1, "only the changed running flow")
	assert.Equal(t, "one", resp.Results[0].FlowID)
	assert.Equal(t, dto.FlowStatusRunning, resp.Results[0].Status)
	assert.False(t, e.IsDeployed("two"), "drafts stay drafts")

	assert.Equal(t, http.StatusBadRequest, do(t, h, http.MethodPost, "/api/deploy", dto.DeployRequest{Mode: "everything"}).Code)
}

func TestUpdateFlowRefusesStaleRevision(t *testing.T) {
	_, h := newTestServer(t)
	w := do(t, h, http.MethodPost, "/api/flows", dto.FlowCreateRequest{ID: "rev", Name: "Rev"})
	require.Equal(t, http.StatusCreated, w.Code)
	var created dto.Flow
	decodeBody(t, w, &created)
	require.NotEmpty(t, created.Revision)

	first := created.Revision
	w = do(t, h, http.MethodPut, "/api/flows/rev", map[string]any{"name": "Mine", "baseRevision": first})
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var saved dto.Flow
	decodeBody(t, w, &saved)
	assert.NotEqual(t, first, saved.Revision)

	w = do(t, h, http.MethodPut, "/api/flows/rev", map[string]any{"name": "Theirs", "baseRevision": first})
	assert.Equal(t, http.StatusConflict, w.Code, "based on an older revision")
	w = do(t, h, http.MethodGet, "/api/flows/rev", nil)
	var current dto.Flow
	decodeBody(t, w, &current)
	assert.Equal(t, "Mine", current.Name)

	w = do(t, h, http.MethodPut, "/api/flows/rev", map[string]any{"name": "Forced"})
	assert.Equal(t, http.StatusOK, w.Code, "without baseRevision there is no check")

	// Moving the tab is no edit.
	w = do(t, h, http.MethodGet, "/api/flows/rev", nil)
	decodeBody(t, w, &current)
	w = do(t, h, http.MethodPut, "/api/flows/rev", map[string]any{"order": 7})
	require.Equal(t, http.StatusOK, w.Code)
	var moved dto.Flow
	decodeBody(t, w, &moved)
	assert.Equal(t, 7, moved.Order)
	assert.Equal(t, current.Revision, moved.Revision)
}
