package main

import (
	"net/http"
	"testing"

	"github.com/GrimbiXcode/Go-RED/internal/dto"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSubflowREST(t *testing.T) {
	e, h := newTestServer(t)

	w := do(t, h, http.MethodPost, "/api/subflows", map[string]any{"id": "sf1", "name": "Double\x00"})
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var created dto.Subflow
	decodeBody(t, w, &created)
	assert.Equal(t, "Double", created.Name, "NUL bytes are stripped")
	assert.Len(t, created.Inputs, 1, "a bare create gets one input")
	assert.Len(t, created.Outputs, 1, "and one output")

	assert.Equal(t, http.StatusConflict, do(t, h, http.MethodPost, "/api/subflows", map[string]any{"id": "sf1", "name": "x"}).Code)
	assert.Equal(t, http.StatusUnprocessableEntity, do(t, h, http.MethodPost, "/api/subflows", map[string]any{"name": " "}).Code)
	assert.Equal(t, http.StatusBadRequest, do(t, h, http.MethodPost, "/api/subflows", map[string]any{"id": "../x", "name": "x"}).Code)

	// Replace the working copy: $in -> change -> $out.
	created.Nodes = map[string]dto.Node{"c": {ID: "c", Type: "change", Config: map[string]any{}}}
	created.Connections = []dto.Connection{
		{ID: "w1", SourceNode: "$in", TargetNode: "c"},
		{ID: "w2", SourceNode: "c", SourcePort: "output", TargetNode: "$out", TargetPort: "0"},
	}
	created.Env = []dto.EnvVar{{Name: "FACTOR", Value: "2"}}
	w = do(t, h, http.MethodPut, "/api/subflows/sf1", created)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var updated dto.Subflow
	decodeBody(t, w, &updated)
	assert.Len(t, updated.Connections, 2)
	assert.Equal(t, "FACTOR", updated.Env[0].Name)

	// A connection to an output that does not exist is refused.
	bad := updated
	bad.Connections = []dto.Connection{{ID: "w", SourceNode: "c", TargetNode: "$out", TargetPort: "3"}}
	assert.Equal(t, http.StatusUnprocessableEntity, do(t, h, http.MethodPut, "/api/subflows/sf1", bad).Code)
	assert.Equal(t, http.StatusNotFound, do(t, h, http.MethodPut, "/api/subflows/nope", updated).Code)

	w = do(t, h, http.MethodGet, "/api/subflows", nil)
	var list []dto.Subflow
	decodeBody(t, w, &list)
	require.Len(t, list, 1)
	assert.Equal(t, "sf1", list[0].ID)

	// A flow places it; deleting is refused while it does.
	flow, err := e.CreateFlow("f1", "Flow", "")
	require.NoError(t, err)
	name := flow.Name
	w = do(t, h, http.MethodPut, "/api/flows/f1", dto.FlowUpdateRequest{
		Name:   &name,
		Nodes:  map[string]dto.Node{"i": {ID: "i", Type: "subflow:sf1", Config: map[string]any{}}},
		Groups: map[string]dto.Group{"g": {ID: "g", Name: "Frame", Nodes: []string{"i"}, W: 100, H: 50}},
	})
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var gotFlow dto.Flow
	decodeBody(t, w, &gotFlow)
	assert.Equal(t, []string{"i"}, gotFlow.Groups["g"].Nodes)

	assert.Equal(t, http.StatusOK, do(t, h, http.MethodPost, "/api/flows/f1/deploy", nil).Code)
	assert.Equal(t, http.StatusConflict, do(t, h, http.MethodDelete, "/api/subflows/sf1", nil).Code)

	assert.Equal(t, http.StatusOK, do(t, h, http.MethodDelete, "/api/flows/f1", nil).Code)
	assert.Equal(t, http.StatusOK, do(t, h, http.MethodDelete, "/api/subflows/sf1", nil).Code)
	assert.Equal(t, http.StatusNotFound, do(t, h, http.MethodGet, "/api/subflows/sf1", nil).Code)
}
