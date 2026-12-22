package main

import (
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/GrimbiXcode/Go-RED/internal/dto"
)

func TestMergeOvertakenFlow(t *testing.T) {
	_, h := newTestServer(t)
	require.Equal(t, http.StatusCreated, do(t, h, http.MethodPost, "/api/flows", dto.FlowCreateRequest{ID: "m", Name: "M"}).Code)
	node := func(id, name, code string) dto.Node {
		return dto.Node{ID: id, Type: "function", Name: name, Config: map[string]any{"func": code}}
	}
	put := func(nodes map[string]dto.Node) (f dto.Flow) {
		w := do(t, h, http.MethodPut, "/api/flows/m", map[string]any{"nodes": nodes})
		require.Equal(t, http.StatusOK, w.Code, w.Body.String())
		decodeBody(t, w, &f)
		return f
	}
	merge := func(request map[string]any) (r dto.FlowMergeResult) {
		w := do(t, h, http.MethodPost, "/api/flows/m/merge", request)
		require.Equal(t, http.StatusOK, w.Code, w.Body.String())
		decodeBody(t, w, &r)
		return r
	}

	base := put(map[string]dto.Node{"a": node("a", "A", "1\n2\n3\n4\n5\n"), "b": node("b", "B", "x")})
	theirs := put(map[string]dto.Node{"a": node("a", "A", "1\n2\n3\n4\nfive\n"), "b": node("b", "Theirs", "x")})

	// Without groups and environment, as an editor may send it.
	ours := map[string]any{"name": "M", "nodes": map[string]dto.Node{"a": node("a", "A", "one\n2\n3\n4\n5\n"), "b": node("b", "B", "x")}, "connections": []any{}}
	r := merge(map[string]any{"base": base, "ours": ours})
	assert.Empty(t, r.Conflicts)
	assert.NotNil(t, r.Conflicts)
	assert.Equal(t, "one\n2\n3\n4\nfive\n", r.Merged.Nodes["a"].Config["func"])
	assert.Equal(t, "Theirs", r.Merged.Nodes["b"].Name)
	assert.Equal(t, theirs.Revision, r.Merged.Revision)
	assert.Equal(t, theirs.Nodes, r.Current.Nodes)

	ours["nodes"] = map[string]dto.Node{"a": base.Nodes["a"], "b": node("b", "Mine", "x")}
	r = merge(map[string]any{"base": base, "ours": ours})
	require.Len(t, r.Conflicts, 1)
	c := r.Conflicts[0]
	assert.Equal(t, []any{"b", "name", "Mine", "Theirs"}, []any{c.ItemID, c.Property, c.Ours, c.Theirs})
	assert.Equal(t, "Mine", r.Merged.Nodes["b"].Name)

	r = merge(map[string]any{"base": base, "ours": ours, "resolutions": map[string]any{c.Key: map[string]any{"use": "theirs"}}})
	assert.Empty(t, r.Conflicts)
	assert.Equal(t, "Theirs", r.Merged.Nodes["b"].Name)

	// Merging saves nothing.
	var now dto.Flow
	decodeBody(t, do(t, h, http.MethodGet, "/api/flows/m", nil), &now)
	assert.Equal(t, theirs.Revision, now.Revision)

	assert.Equal(t, http.StatusNotFound, do(t, h, http.MethodPost, "/api/flows/none/merge", map[string]any{}).Code)
	bad := map[string]any{"base": base, "ours": ours, "resolutions": map[string]any{c.Key: map[string]any{"use": "?"}}}
	assert.Equal(t, http.StatusUnprocessableEntity, do(t, h, http.MethodPost, "/api/flows/m/merge", bad).Code)
}

func TestMergeKeepsSecretsMasked(t *testing.T) {
	_, h := newTestServer(t)
	require.Equal(t, http.StatusCreated, do(t, h, http.MethodPost, "/api/flows", dto.FlowCreateRequest{ID: "s", Name: "S"}).Code)
	node := map[string]any{"id": "b", "type": "mqtt-broker", "name": "B", "config": map[string]any{"broker": "tcp://x", "password": "hunter2"}}
	var base dto.Flow
	decodeBody(t, do(t, h, http.MethodPut, "/api/flows/s", map[string]any{"nodes": map[string]any{"b": node}}), &base)
	w := do(t, h, http.MethodPost, "/api/flows/s/merge", map[string]any{"base": base, "ours": base})
	require.Equal(t, http.StatusOK, w.Code)
	assert.NotContains(t, w.Body.String(), "hunter2")
}

func TestMergeOvertakenSubflow(t *testing.T) {
	_, h := newTestServer(t)
	var base, theirs dto.Subflow
	decodeBody(t, do(t, h, http.MethodPost, "/api/subflows", map[string]any{"name": "Sub"}), &base)
	path := "/api/subflows/" + base.ID

	edit := base
	edit.Description = "theirs"
	w := do(t, h, http.MethodPut, path, edit)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	decodeBody(t, w, &theirs)
	require.NotEqual(t, base.Revision, theirs.Revision)

	ours := base
	ours.Name = "Mine"
	assert.Equal(t, http.StatusConflict, do(t, h, http.MethodPut, path, ours).Code)
	var r dto.SubflowMergeResult
	w = do(t, h, http.MethodPost, path+"/merge", dto.SubflowMergeRequest{Base: base, Ours: ours})
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	decodeBody(t, w, &r)
	assert.Empty(t, r.Conflicts)
	assert.Equal(t, []string{"Mine", "theirs", theirs.Revision}, []string{r.Merged.Name, r.Merged.Description, r.Merged.Revision})
	assert.Equal(t, http.StatusOK, do(t, h, http.MethodPut, path, r.Merged).Code)

	ours.Revision = ""
	assert.Equal(t, http.StatusOK, do(t, h, http.MethodPut, path, ours).Code, "without a revision there is no check")
}
