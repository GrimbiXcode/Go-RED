package main

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/GrimbiXcode/Go-RED/internal/adminauth"
	"github.com/GrimbiXcode/Go-RED/internal/engine"
)

func TestEncodeContextValue(t *testing.T) {
	cases := []struct {
		value   any
		present bool
		msg     string
		format  string
	}{
		{nil, false, "(undefined)", "undefined"},
		{nil, true, "null", "null"},
		{"hi", true, "hi", "string[2]"},
		{"äö", true, "äö", "string[2]"},
		{float64(3.5), true, "3.5", "number"},
		{42, true, "42", "number"},
		{true, true, "true", "boolean"},
		{[]any{1.0, "a"}, true, `[1,"a"]`, "array[2]"},
		{[]string{"x"}, true, `["x"]`, "array[1]"},
		{map[string]any{"a": 1.0}, true, `{"a":1}`, "Object"},
		{[]byte{0xca, 0xfe}, true, "cafe", "buffer[2]"},
		{map[string]any{"raw": []byte{0xca}}, true, `{"raw":{"type":"Buffer","length":1,"base64":"yg=="}}`, "Object"},
	}
	for _, c := range cases {
		got := encodeContextValue(c.value, c.present)
		assert.Equal(t, map[string]any{"msg": c.msg, "format": c.format}, got, "%#v", c.value)
	}

	long := encodeContextValue(strings.Repeat("x", contextMaxLength+5), true)
	assert.Equal(t, "string[1005]", long["format"])
	assert.Len(t, long["msg"], contextMaxLength+3, "cut off with ...")
}

func getJSON(t *testing.T, h http.Handler, target string, headers map[string]string) (int, map[string]any) {
	t.Helper()
	w := serve(h, adminRequest(http.MethodGet, target, "", headers))
	var body map[string]any
	if w.Code == http.StatusOK || w.Header().Get("Content-Type") == "application/json" {
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body), w.Body.String())
	}
	return w.Code, body
}

func TestAdminContext(t *testing.T) {
	e, h := newTestServerWith(t, routerOptions{})
	require.Equal(t, http.StatusNoContent, postFlows(t, h, nodeREDFlows, nil).StatusCode)
	store := e.DefaultContextStore()

	global, err := e.OpenContext("", engine.ContextScopeGlobal, "")
	require.NoError(t, err)
	global.Set("count", 7.0)
	global.Set("name", "box")
	flow, err := e.OpenContext("", engine.ContextScopeFlow, "t1")
	require.NoError(t, err)
	flow.Set("list", []any{1.0, 2.0})
	node, err := e.OpenContext("", engine.ContextScopeNode, "n1")
	require.NoError(t, err)
	node.Set("seen", true)

	code, body := getJSON(t, h, "/context/global", nil)
	require.Equal(t, http.StatusOK, code)
	assert.Equal(t, map[string]any{store: map[string]any{
		"count": map[string]any{"msg": "7", "format": "number"},
		"name":  map[string]any{"msg": "box", "format": "string[3]"},
	}}, body)

	code, body = getJSON(t, h, "/context/global/name", nil)
	require.Equal(t, http.StatusOK, code)
	assert.Equal(t, map[string]any{"msg": "box", "format": "string[3]"}, body)

	_, body = getJSON(t, h, "/context/global/missing", nil)
	assert.Equal(t, map[string]any{"msg": "(undefined)", "format": "undefined"}, body)

	_, body = getJSON(t, h, "/context/flow/t1/list", nil)
	assert.Equal(t, map[string]any{"msg": "[1,2]", "format": "array[2]"}, body)

	_, body = getJSON(t, h, "/context/node/n1?store="+store, nil)
	assert.Equal(t, map[string]any{store: map[string]any{"seen": map[string]any{"msg": "true", "format": "boolean"}}}, body)

	code, _ = getJSON(t, h, "/context/global?store=nope", nil)
	assert.Equal(t, http.StatusBadRequest, code)
	code, _ = getJSON(t, h, "/context/node/missing", nil)
	assert.Equal(t, http.StatusNotFound, code)
	code, _ = getJSON(t, h, "/context/flow/missing", nil)
	assert.Equal(t, http.StatusNotFound, code)
	code, _ = getJSON(t, h, "/context/other/x", nil)
	assert.Equal(t, http.StatusNotFound, code)

	w := serve(h, adminRequest(http.MethodDelete, "/context/global/name", "", nil))
	assert.Equal(t, http.StatusNoContent, w.Code)
	_, ok := global.Get("name")
	assert.False(t, ok)
	w = serve(h, adminRequest(http.MethodDelete, "/context/node/n1/seen", "", nil))
	assert.Equal(t, http.StatusNoContent, w.Code)
	_, ok = node.Get("seen")
	assert.False(t, ok)
}

func TestAdminContextIsGuarded(t *testing.T) {
	h := usersServer(t, adminauth.PermissionNone)
	assert.Equal(t, http.StatusUnauthorized, serve(h, adminRequest(http.MethodGet, "/context/global", "", nil)).Code)

	reader := bearer(loginAs(t, h, "reader", "reader-pw"))
	assert.Equal(t, http.StatusOK, serve(h, adminRequest(http.MethodGet, "/context/global", "", reader)).Code)
	assert.Equal(t, http.StatusForbidden, serve(h, adminRequest(http.MethodDelete, "/context/global/x", "", reader)).Code)

	admin := bearer(loginAs(t, h, "admin", "admin-pw"))
	assert.Equal(t, http.StatusNoContent, serve(h, adminRequest(http.MethodDelete, "/context/global/x", "", admin)).Code)
}
