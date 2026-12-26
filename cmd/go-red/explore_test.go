//go:build !core || with_opcua

package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/GrimbiXcode/Go-RED/internal/adminauth"
	"github.com/GrimbiXcode/Go-RED/internal/audit"
	"github.com/GrimbiXcode/Go-RED/internal/opcua/opcuatest"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

func TestExplore(t *testing.T) {
	h, tokens, entries := auditedServer(t)
	send := func(perm adminauth.Permission, method, path string, body any) *httptest.ResponseRecorder {
		data, err := json.Marshal(body)
		require.NoError(t, err)
		return serve(h, withBody(request(method, path, bearer(tokens[perm])), string(data)))
	}
	s := opcuatest.New(t, nil)
	ask := func(perm adminauth.Permission, node string, body map[string]any) (int, registry.ExploreResult, string) {
		w := send(perm, http.MethodPost, "/api/flows/f/nodes/"+node+"/explore", body)
		var out registry.ExploreResult
		if w.Code == http.StatusOK {
			decodeBody(t, w, &out)
		}
		return w.Code, out, w.Body.String()
	}
	set := func(method, path string, body any) {
		w := send(adminauth.PermissionAll, method, path, body)
		require.Less(t, w.Code, 300, w.Body.String())
	}
	set(http.MethodPost, "/api/flows", map[string]any{"id": "f", "name": "Press"})
	set(http.MethodPut, "/api/flows/f", map[string]any{"nodes": map[string]any{
		"plc": map[string]any{"id": "plc", "type": "opcua-endpoint", "config": map[string]any{"url": s.URL(), "security": "none"}},
		"dbg": map[string]any{"id": "dbg", "type": "debug"},
	}, "connections": []any{}})
	entries()

	items := map[string]any{"kind": "items"}
	code, out, _ := ask(adminauth.PermissionAll, "plc", items)
	require.Equal(t, http.StatusOK, code)
	line := registry.ExploreItem{ID: "nsu=" + opcuatest.Namespace + ";s=Line", Name: "Line", Kind: "object"}
	assert.Contains(t, out.Items, line)
	code, out, _ = ask(adminauth.PermissionAll, "plc", map[string]any{"kind": "items", "parent": line.ID})
	require.Equal(t, http.StatusOK, code)
	assert.Len(t, out.Items, 10)
	log := entries()
	require.Len(t, log, 1, "the connection counts, not every click")
	assert.Equal(t, []any{"flow.explore", "f", "Press", audit.OK}, []any{log[0].Action, log[0].Target, log[0].Name, log[0].Result})
	assert.Equal(t, "plc", log[0].Details["node"])

	// Whoever may only look at flows may not make this server connect.
	code, _, _ = ask(adminauth.PermissionRead, "plc", items)
	assert.Equal(t, http.StatusForbidden, code)

	code, _, _ = ask(adminauth.PermissionAll, "plc", map[string]any{"kind": "x"})
	assert.Equal(t, http.StatusBadRequest, code)
	code, _, _ = ask(adminauth.PermissionAll, "nobody", items)
	assert.Equal(t, http.StatusNotFound, code)
	code, _, _ = ask(adminauth.PermissionAll, "dbg", items)
	assert.Equal(t, http.StatusUnprocessableEntity, code)
	code, _, text := ask(adminauth.PermissionAll, "plc", map[string]any{"kind": "items", "config": map[string]any{"url": "http://x"}})
	assert.Equal(t, http.StatusUnprocessableEntity, code)
	assert.Contains(t, text, "opc.tcp://")
	s.Stop()
	code, _, text = ask(adminauth.PermissionAll, "plc", map[string]any{"kind": "peer", "config": map[string]any{"url": s.URL(), "security": "none"}})
	assert.Equal(t, http.StatusBadGateway, code)
	assert.Contains(t, text, "refused")
}
