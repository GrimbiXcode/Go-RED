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
