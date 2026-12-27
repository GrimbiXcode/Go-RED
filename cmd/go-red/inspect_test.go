package main

import (
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/GrimbiXcode/Go-RED/internal/dto"
	"github.com/GrimbiXcode/Go-RED/internal/engine"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
	"github.com/GrimbiXcode/Go-RED/internal/state"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func putFlow(t *testing.T, h http.Handler, id string, nodes map[string]any) {
	t.Helper()
	w := do(t, h, http.MethodPut, "/api/flows/"+id, map[string]any{"nodes": nodes})
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
}

func createFlow(t *testing.T, h http.Handler, id, name string) {
	t.Helper()
	require.Equal(t, http.StatusCreated, do(t, h, http.MethodPost, "/api/flows", dto.FlowCreateRequest{ID: id, Name: name}).Code)
}

func search(t *testing.T, h http.Handler, query string) []string {
	t.Helper()
	w := do(t, h, http.MethodGet, "/api/search?q="+url.QueryEscape(query), nil)
	require.Equal(t, http.StatusOK, w.Code)
	var got dto.SearchResponse
	decodeBody(t, w, &got)
	ids := []string{}
	for _, hit := range got.Hits {
		ids = append(ids, hit.Container.ID+"/"+hit.NodeID)
	}
	return ids
}

func TestSearchAndConfigNodes(t *testing.T) {
	_, h := newTestServer(t)
	createFlow(t, h, "one", "One")
	createFlow(t, h, "two", "Two")
	putFlow(t, h, "one", map[string]any{
		"Tls1": map[string]any{"id": "Tls1", "type": "tls-config", "name": "Certs", "config": map[string]any{"certType": "pem", "keyPem": "hunter2"}},
		"req":  map[string]any{"id": "req", "type": "http request", "config": map[string]any{"url": "https://Example.test/api", "tls": "Tls1"}},
	})
	putFlow(t, h, "two", map[string]any{
		"dbg":  map[string]any{"id": "dbg", "type": "debug", "name": "Example out", "disabled": true},
		"idle": map[string]any{"id": "idle", "type": "tls-config"},
	})

	assert.Equal(t, []string{"one/req", "two/dbg"}, search(t, h, "example"))
	assert.Equal(t, []string{"one/req"}, search(t, h, "type:http example.TEST"))
	assert.Equal(t, []string{"one/req"}, search(t, h, "uses:Tls1"))
	assert.Equal(t, []string{"two/dbg"}, search(t, h, "is:disabled"))
	assert.Empty(t, search(t, h, "hunter2"), "secrets cannot be searched")
	assert.Empty(t, search(t, h, registry.SecretPlaceholder))
	assert.Empty(t, search(t, h, "  "))
	assert.Equal(t, http.StatusBadRequest, do(t, h, http.MethodGet, "/api/search?q="+strings.Repeat("x", 300), nil).Code)

	w := do(t, h, http.MethodGet, "/api/config-nodes", nil)
	require.Equal(t, http.StatusOK, w.Code)
	var nodes []dto.ConfigNode
	decodeBody(t, w, &nodes)
	assert.Equal(t, []dto.ConfigNode{
		{Container: dto.NodeContainer{Kind: "flow", ID: "one", Name: "One"}, NodeID: "Tls1", Type: "tls-config", Name: "Certs", UsedBy: []string{"req"}},
		{Container: dto.NodeContainer{Kind: "flow", ID: "two", Name: "Two"}, NodeID: "idle", Type: "tls-config", UsedBy: []string{}},
	}, nodes)
}

func TestGetDeployed(t *testing.T) {
	e, h := newTestServer(t)
	createFlow(t, h, "one", "One")
	node := func(url, password string) map[string]any {
		return map[string]any{"req": map[string]any{"id": "req", "type": "http request",
			"config": map[string]any{"url": map[string]any{"type": "str", "value": url}, "authType": "basic", "username": "u", "password": password}}}
	}
	putFlow(t, h, "one", node("http://a.test", "first"))
	assert.Equal(t, http.StatusConflict, do(t, h, http.MethodGet, "/api/flows/one/deployed", nil).Code)
	assert.Equal(t, http.StatusNotFound, do(t, h, http.MethodGet, "/api/flows/none/deployed", nil).Code)
	require.NoError(t, e.DeployFlow("one"))

	get := func() dto.DeployedFlow {
		w := do(t, h, http.MethodGet, "/api/flows/one/deployed", nil)
		require.Equal(t, http.StatusOK, w.Code, w.Body.String())
		assert.NotContains(t, w.Body.String(), "first")
		assert.NotContains(t, w.Body.String(), "second")
		var got dto.DeployedFlow
		decodeBody(t, w, &got)
		return got
	}
	assert.Empty(t, get().ChangedSecrets)

	putFlow(t, h, "one", node("http://b.test", "second"))
	got := get()
	assert.Equal(t, map[string]any{"type": "str", "value": "http://a.test"}, got.Flow.Nodes["req"].Config["url"], "the running version, not the draft")
	assert.Equal(t, map[string][]string{"req": {"password"}}, got.ChangedSecrets)
}

func TestInjectSchedule(t *testing.T) {
	_, h := newTestServer(t)
	get := func(query string) dto.ScheduleResponse {
		w := do(t, h, http.MethodGet, "/api/nodes/inject/schedule?"+query, nil)
		require.Equal(t, http.StatusOK, w.Code)
		var got dto.ScheduleResponse
		decodeBody(t, w, &got)
		return got
	}
	got := get("repeat=time&at=07:30&days=1-5")
	assert.Equal(t, "30 7 * * 1-5", got.Cron)
	require.Len(t, got.Next, 5)
	assert.Contains(t, got.Next[0], "T07:30:00")
	assert.Empty(t, got.Error)

	assert.Len(t, get("repeat=between&betweenEvery=10&betweenStart=8&betweenEnd=10&days=*").Next, 5)
	assert.NotEmpty(t, get("repeat=cron&crontab=61+*+*+*+*").Error)
	assert.Empty(t, get("repeat=cron&crontab=0+0+31+2+*").Next, "never fires")
	assert.Equal(t, []string{}, get("repeat=none").Next)
	assert.Equal(t, http.StatusOK, do(t, h, http.MethodGet, "/api/nodes/inject", nil).Code, "the type itself stays reachable")
}

func TestLibraryREST(t *testing.T) {
	dir := t.TempDir()
	data, err := state.OpenDataDir(dir)
	require.NoError(t, err)
	_, h := newTestServerWith(t, routerOptions{Library: state.NewLibrary(data)})

	assert.JSONEq(t, "[]", do(t, h, http.MethodGet, "/api/library/functions", nil).Body.String())
	item := map[string]any{
		"nodes": []any{
			map[string]any{"id": "a", "type": "http request", "position": map[string]any{"x": 1, "y": 2}, "config": map[string]any{"url": "http://x.test", "password": "hunter2"}},
			map[string]any{"id": "b", "type": "not installed", "config": map[string]any{"token": registry.SecretPlaceholder, "keep": "yes"}},
		},
		"connections": []any{map[string]any{"id": "c", "sourceNode": "a", "targetNode": "b"}},
	}
	w := do(t, h, http.MethodPut, "/api/library/flows/http/get%20it", item)
	require.Equal(t, http.StatusNoContent, w.Code, w.Body.String())
	raw, err := os.ReadFile(filepath.Join(dir, "library", "flows", "http", "get it.json"))
	require.NoError(t, err)
	assert.NotContains(t, string(raw), "hunter2")
	assert.NotContains(t, string(raw), registry.SecretPlaceholder)

	var got dto.LibraryItem
	decodeBody(t, do(t, h, http.MethodGet, "/api/library/flows/http/get%20it", nil), &got)
	require.Len(t, got.Nodes, 2)
	assert.Equal(t, "http://x.test", got.Nodes[0].Config["url"])
	assert.Equal(t, "yes", got.Nodes[1].Config["keep"])
	assert.Len(t, got.Connections, 1)

	require.Equal(t, http.StatusNoContent, do(t, h, http.MethodPut, "/api/library/functions/double", map[string]any{"text": "return msg;"}).Code)
	var entries []dto.LibraryEntry
	decodeBody(t, do(t, h, http.MethodGet, "/api/library/functions", nil), &entries)
	require.Len(t, entries, 1)
	assert.Equal(t, "double", entries[0].Path)

	assert.Equal(t, http.StatusBadRequest, do(t, h, http.MethodPut, "/api/library/flows/empty", map[string]any{}).Code)
	assert.Equal(t, http.StatusNotFound, do(t, h, http.MethodGet, "/api/library/other", nil).Code)
	assert.Equal(t, http.StatusBadRequest, do(t, h, http.MethodPut, "/api/library/functions/..%2f..%2fx", map[string]any{"text": "x"}).Code)
	assert.Equal(t, http.StatusNoContent, do(t, h, http.MethodDelete, "/api/library/functions/double", nil).Code)
	assert.Equal(t, http.StatusNotFound, do(t, h, http.MethodDelete, "/api/library/functions/double", nil).Code)

	_, none := newTestServer(t)
	assert.Equal(t, http.StatusNotFound, do(t, none, http.MethodGet, "/api/library/flows", nil).Code)
}

// The library of flows has the examples, too, except those with nodes that are
// not in this build.
func TestLibraryExamples(t *testing.T) {
	data, err := state.OpenDataDir(t.TempDir())
	require.NoError(t, err)
	reg := registry.NewNodeRegistry()
	for _, id := range []string{"comment", "http-login", "http-client", "inject", "http request", "function", "deduplicate", "debug", "catch"} {
		meta, err := registry.GetGlobalRegistry().GetMetadata(id)
		require.NoError(t, err)
		require.NoError(t, reg.RegisterFactory(id, func() registry.Node { return nil }, meta))
	}
	h := newRouter(engine.NewFlowEngine(engine.EngineConfig{}, reg), reg, nil, routerOptions{Library: state.NewLibrary(data), WebDir: t.TempDir()})
	list := func() map[string]dto.LibraryEntry {
		var entries []dto.LibraryEntry
		decodeBody(t, do(t, h, http.MethodGet, "/api/library/flows", nil), &entries)
		byPath := map[string]dto.LibraryEntry{}
		for _, e := range entries {
			byPath[e.Path] = e
		}
		assert.Len(t, byPath, len(entries))
		return byPath
	}
	const path, address = "Examples/SAP/Production orders", "/api/library/flows/Examples/SAP/Production%20orders"
	assert.Equal(t, dto.LibraryEntry{Path: path, Example: true}, list()[path])
	assert.NotContains(t, list(), "Examples/Grafana/Measurements into PostgreSQL")
	var item dto.LibraryItem
	decodeBody(t, do(t, h, http.MethodGet, address, nil), &item)
	assert.NotEmpty(t, item.Connections)

	assert.Equal(t, http.StatusNotFound, do(t, h, http.MethodDelete, address, nil).Code, "part of the program")
	own := map[string]any{"nodes": []any{map[string]any{"id": "a", "type": "inject"}}}
	require.Equal(t, http.StatusNoContent, do(t, h, http.MethodPut, address, own).Code)
	assert.False(t, list()[path].Example)
	item = dto.LibraryItem{}
	decodeBody(t, do(t, h, http.MethodGet, address, nil), &item)
	assert.Len(t, item.Nodes, 1)
	require.Equal(t, http.StatusNoContent, do(t, h, http.MethodDelete, address, nil).Code)
	assert.True(t, list()[path].Example)
}
