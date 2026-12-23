package main

import (
	"encoding/json"
	"net/http"
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/GrimbiXcode/Go-RED/internal/adminauth"
	"github.com/GrimbiXcode/Go-RED/internal/engine"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

// nodeREDFlows is a flows.json as Node-RED writes it: two tabs (the second
// disabled), an inject wired to a debug, and an http request using a proxy
// config node with credentials.
const nodeREDFlows = `[
 {"id":"t1","type":"tab","label":"First","disabled":false,"info":""},
 {"id":"t2","type":"tab","label":"Second","disabled":true,"info":""},
 {"id":"n1","type":"inject","z":"t1","name":"tick","props":[{"p":"payload"}],"repeat":"","once":false,"payload":"hi","payloadType":"str","x":100,"y":80,"wires":[["n2"]]},
 {"id":"n2","type":"debug","z":"t1","name":"out","active":true,"x":300,"y":80,"wires":[]},
 {"id":"n3","type":"debug","z":"t2","name":"idle","active":true,"x":100,"y":80,"wires":[]},
 {"id":"p1","type":"http proxy","name":"proxy","url":"http://proxy:3128","noproxy":[],"credentials":{"username":"pu","password":"proxy-s3cret"}},
 {"id":"n4","type":"http request","z":"t1","name":"get","method":"GET","url":"http://example.invalid","proxy":"p1","x":100,"y":160,"wires":[[]]}
]`

// adminRequest builds an admin API request with the headers Node-RED
// clients send.
func adminRequest(method, target, body string, headers map[string]string) *http.Request {
	req := request(method, target, headers)
	req.Header.Set("Accept", "application/json")
	if body != "" {
		req = withBody(req, body)
	}
	return req
}

func v2() map[string]string { return map[string]string{"Node-RED-API-Version": "v2"} }

func postFlows(t *testing.T, h http.Handler, body string, headers map[string]string) *http.Response {
	t.Helper()
	w := serve(h, adminRequest(http.MethodPost, "/flows", body, headers))
	return w.Result()
}

func getFlowsV2(t *testing.T, h http.Handler) ([]map[string]any, string) {
	t.Helper()
	w := serve(h, adminRequest(http.MethodGet, "/flows", "", v2()))
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var body struct {
		Flows []map[string]any `json:"flows"`
		Rev   string           `json:"rev"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body))
	return body.Flows, body.Rev
}

func byID(raws []map[string]any) map[string]map[string]any {
	out := map[string]map[string]any{}
	for _, raw := range raws {
		out[raw["id"].(string)] = raw
	}
	return out
}

func TestAdminPostAndGetFlows(t *testing.T) {
	e, h := newTestServerWith(t, routerOptions{})

	res := postFlows(t, h, nodeREDFlows, nil)
	require.Equal(t, http.StatusNoContent, res.StatusCode)
	assert.True(t, e.IsDeployed("t1"), "a full deploy runs the enabled tab")
	assert.False(t, e.IsDeployed("t2"), "a disabled tab does not run")
	second, err := e.GetFlow("t2")
	require.NoError(t, err)
	assert.False(t, second.Nodes["n3"].Disabled, "its nodes stay enabled")
	first, err := e.GetFlow("t1")
	require.NoError(t, err)
	assert.Equal(t, "First", first.Name)
	assert.NotContains(t, first.Nodes, "p1")
	shared, err := e.GetFlow(engine.SharedFlowID)
	require.NoError(t, err)
	assert.Equal(t, registry.SecretPlaceholder, shared.Nodes["p1"].Config["password"], "the proxy password is stored")

	// v1: the plain array.
	w := serve(h, adminRequest(http.MethodGet, "/flows", "", nil))
	require.Equal(t, http.StatusOK, w.Code)
	assert.NotContains(t, w.Body.String(), "proxy-s3cret")
	assert.NotContains(t, w.Body.String(), registry.SecretPlaceholder)
	var v1 []map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &v1))
	raws := byID(v1)
	assert.Equal(t, false, raws["t1"]["disabled"])
	assert.Equal(t, true, raws["t2"]["disabled"])
	assert.Equal(t, map[string]any{"username": "pu", "has_password": true}, raws["p1"]["credentials"])
	assert.Equal(t, []any{[]any{"n2"}}, raws["n1"]["wires"])

	// v2: {flows, rev}; posting back what was read keeps everything.
	flows, rev := getFlowsV2(t, h)
	assert.Len(t, rev, 32)
	body, _ := json.Marshal(map[string]any{"flows": flows, "rev": rev})
	w = serve(h, adminRequest(http.MethodPost, "/flows", string(body), v2()))
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var posted map[string]string
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &posted))
	assert.Equal(t, rev, posted["rev"], "the same flows, the same rev")
	shared, _ = e.GetFlow(engine.SharedFlowID)
	assert.Equal(t, registry.SecretPlaceholder, shared.Nodes["p1"].Config["password"], "has_password keeps the stored secret")

	// A stale rev is refused.
	body, _ = json.Marshal(map[string]any{"flows": flows, "rev": "0123456789abcdef0123456789abcdef"})
	w = serve(h, adminRequest(http.MethodPost, "/flows", string(body), v2()))
	assert.Equal(t, http.StatusConflict, w.Code)
	assert.JSONEq(t, `{"code":"version_mismatch","message":"the flows changed since they were read"}`, w.Body.String())

	// What the body leaves out is deleted.
	only := []map[string]any{}
	for _, raw := range flows {
		if raw["id"] != "t2" && raw["z"] != "t2" {
			only = append(only, raw)
		}
	}
	body, _ = json.Marshal(only)
	require.Equal(t, http.StatusNoContent, postFlows(t, h, string(body), nil).StatusCode)
	_, err = e.GetFlow("t2")
	assert.ErrorIs(t, err, engine.ErrFlowNotFound)
}

func TestAdminDeploymentTypes(t *testing.T) {
	e, h := newTestServerWith(t, routerOptions{})
	require.Equal(t, http.StatusNoContent, postFlows(t, h, nodeREDFlows, nil).StatusCode)
	deployedAt := func(id string) any {
		f, err := e.GetFlow(id)
		require.NoError(t, err)
		return f.DeployedAt
	}
	before := deployedAt("t1")

	flows, _ := getFlowsV2(t, h)
	body, _ := json.Marshal(flows)
	require.Equal(t, http.StatusNoContent, postFlows(t, h, string(body), map[string]string{"Node-RED-Deployment-Type": "flows"}).StatusCode)
	assert.Equal(t, before, deployedAt("t1"), "flows: an unchanged flow keeps running as it is")

	for _, raw := range flows {
		if raw["id"] == "n2" {
			raw["name"] = "renamed"
		}
	}
	body, _ = json.Marshal(flows)
	require.Equal(t, http.StatusNoContent, postFlows(t, h, string(body), map[string]string{"Node-RED-Deployment-Type": "nodes"}).StatusCode)
	assert.NotEqual(t, before, deployedAt("t1"), "nodes: the changed flow redeploys")
	assert.True(t, e.IsDeployed("t1"))

	before = deployedAt("t1")
	require.Equal(t, http.StatusNoContent, postFlows(t, h, "", map[string]string{"Node-RED-Deployment-Type": "reload"}).StatusCode)
	assert.NotEqual(t, before, deployedAt("t1"), "reload restarts the running flows")

	res := postFlows(t, h, string(body), map[string]string{"Node-RED-Deployment-Type": "partial"})
	assert.Equal(t, http.StatusBadRequest, res.StatusCode)
	res = postFlows(t, h, `{"no":"flows"}`, nil)
	assert.Equal(t, http.StatusBadRequest, res.StatusCode)
}

func TestAdminOldStyleIDs(t *testing.T) {
	e, h := newTestServerWith(t, routerOptions{})
	flows := `[
 {"id":"1a2b3c4d.5e6f7","type":"tab","label":"Old"},
 {"id":"aa.1","type":"debug","z":"1a2b3c4d.5e6f7","wires":[]}
]`
	require.Equal(t, http.StatusNoContent, postFlows(t, h, flows, nil).StatusCode)
	f, err := e.GetFlow("1a2b3c4d-5e6f7")
	require.NoError(t, err)
	assert.Contains(t, f.Nodes, "aa.1", "node IDs stay")
	require.Equal(t, http.StatusNoContent, postFlows(t, h, flows, nil).StatusCode)
	assert.Len(t, e.GetAllFlows(), 1, "posting again updates the same flow")
	w := serve(h, adminRequest(http.MethodGet, "/flow/1a2b3c4d.5e6f7", "", nil))
	assert.Equal(t, http.StatusOK, w.Code, "the old ID finds the flow")

	clash := `[{"id":"a.b","type":"tab"},{"id":"a-b","type":"tab"}]`
	assert.Equal(t, http.StatusBadRequest, postFlows(t, h, clash, nil).StatusCode)
}

func TestAdminSingleFlow(t *testing.T) {
	e, h := newTestServerWith(t, routerOptions{})
	ofTab := strings.Replace(nodeREDFlows, `"id":"p1",`, `"id":"p1","z":"t1",`, 1)
	require.Equal(t, http.StatusNoContent, postFlows(t, h, ofTab, nil).StatusCode)

	w := serve(h, adminRequest(http.MethodGet, "/flow/t1", "", nil))
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var flow map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &flow))
	assert.Equal(t, "t1", flow["id"])
	assert.Equal(t, "First", flow["label"])
	assert.Len(t, flow["nodes"], 3)
	configs := flow["configs"].([]any)
	require.Len(t, configs, 1)
	assert.Equal(t, "p1", configs[0].(map[string]any)["id"])
	assert.Equal(t, "t1", configs[0].(map[string]any)["z"])

	// PUT replaces and redeploys.
	flow["label"] = "First, renamed"
	body, _ := json.Marshal(flow)
	w = serve(h, adminRequest(http.MethodPut, "/flow/t1", string(body), nil))
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.JSONEq(t, `{"id":"t1"}`, w.Body.String())
	got, _ := e.GetFlow("t1")
	assert.Equal(t, "First, renamed", got.Name)
	assert.Equal(t, registry.SecretPlaceholder, got.Nodes["p1"].Config["password"])
	assert.True(t, e.IsDeployed("t1"))
	assert.Equal(t, http.StatusNotFound, serve(h, adminRequest(http.MethodPut, "/flow/nope", string(body), nil)).Code)

	// POST adds a flow under a new ID and deploys it.
	w = serve(h, adminRequest(http.MethodPost, "/flow", `{"id":"ignored","label":"Added","nodes":[{"id":"x1","type":"debug","x":10,"y":10,"wires":[]}]}`, nil))
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var added map[string]string
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &added))
	assert.Regexp(t, regexp.MustCompile(`^[0-9a-f]{16}$`), added["id"])
	assert.True(t, e.IsDeployed(added["id"]))

	// DELETE.
	assert.Equal(t, http.StatusNoContent, serve(h, adminRequest(http.MethodDelete, "/flow/"+added["id"], "", nil)).Code)
	assert.Equal(t, http.StatusNotFound, serve(h, adminRequest(http.MethodDelete, "/flow/"+added["id"], "", nil)).Code)

	w = serve(h, adminRequest(http.MethodGet, "/flow/global", "", nil))
	require.Equal(t, http.StatusOK, w.Code)
	assert.JSONEq(t, `{"id":"global","configs":[],"subflows":[]}`, w.Body.String())
}

// A config node of no tab is shared. Its secret follows when a client moves it
// between a tab and all of them, though it never sees the value.
func TestAdminSharedConfigNodes(t *testing.T) {
	e, h := newTestServerWith(t, routerOptions{})
	ofTab := strings.Replace(nodeREDFlows, `"id":"p1",`, `"id":"p1","z":"t1",`, 1)
	require.Equal(t, http.StatusNoContent, postFlows(t, h, ofTab, nil).StatusCode)
	without := strings.Replace(nodeREDFlows, `,"password":"proxy-s3cret"`, "", 1)
	password := func(flowID string) any {
		flow, err := e.GetFlow(flowID)
		require.NoError(t, err)
		if flow.Nodes["p1"] == nil {
			return "no node"
		}
		return flow.Nodes["p1"].Config["password"]
	}
	require.Equal(t, http.StatusNoContent, postFlows(t, h, without, map[string]string{"Node-RED-Deployment-Type": "nodes"}).StatusCode)
	assert.Equal(t, registry.SecretPlaceholder, password(engine.SharedFlowID))
	assert.Equal(t, "no node", password("t1"))
	require.Len(t, e.ConfigNodes(), 1)
	assert.False(t, e.ConfigNodes()[0].Changed, "deployed")

	w := serve(h, adminRequest(http.MethodGet, "/flow/global", "", nil))
	var global struct{ Configs []map[string]any }
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &global))
	require.Len(t, global.Configs, 1)
	assert.Equal(t, map[string]any{"username": "pu", "has_password": true}, global.Configs[0]["credentials"])
	assert.NotContains(t, global.Configs[0], "z")

	require.Equal(t, http.StatusNoContent, postFlows(t, h, strings.Replace(without, `"id":"p1",`, `"id":"p1","z":"t1",`, 1), nil).StatusCode)
	assert.Equal(t, registry.SecretPlaceholder, password("t1"))
	assert.Equal(t, "no node", password(engine.SharedFlowID))

	assert.Equal(t, http.StatusBadRequest, postFlows(t, h, `[{"id":"_shared","type":"tab"}]`, nil).StatusCode)
}

func TestAdminNodesAndSettings(t *testing.T) {
	_, h := newTestServerWith(t, routerOptions{})
	w := serve(h, adminRequest(http.MethodGet, "/nodes", "", nil))
	require.Equal(t, http.StatusOK, w.Code)
	var sets []map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &sets))
	found := false
	for _, set := range sets {
		if set["id"] == "go-red/inject" {
			found = true
			assert.Equal(t, []any{"inject"}, set["types"])
			assert.Equal(t, true, set["enabled"])
		}
	}
	assert.True(t, found)
	assert.Equal(t, http.StatusOK, serve(h, adminRequest(http.MethodGet, "/nodes/go-red/inject", "", nil)).Code)
	assert.Equal(t, http.StatusOK, serve(h, adminRequest(http.MethodGet, "/nodes/go-red", "", nil)).Code)
	assert.Equal(t, http.StatusNotFound, serve(h, adminRequest(http.MethodGet, "/nodes/node-red-contrib-x", "", nil)).Code)
	w = serve(h, adminRequest(http.MethodPost, "/nodes", `{"module":"node-red-contrib-x"}`, nil))
	assert.Equal(t, http.StatusBadRequest, w.Code)
	assert.Contains(t, w.Body.String(), "not_supported")

	w = serve(h, adminRequest(http.MethodGet, "/settings", "", nil))
	require.Equal(t, http.StatusOK, w.Code)
	var settings map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &settings))
	assert.Equal(t, "default", settings["context"].(map[string]any)["default"])
	assert.NotContains(t, settings, "user")
}

func TestAdminAPIIsGuarded(t *testing.T) {
	h := usersServer(t, adminauth.PermissionNone)
	assert.Equal(t, http.StatusUnauthorized, serve(h, adminRequest(http.MethodGet, "/flows", "", nil)).Code)
	assert.Equal(t, http.StatusUnauthorized, serve(h, adminRequest(http.MethodGet, "/settings", "", nil)).Code)
	assert.Equal(t, http.StatusUnauthorized, serve(h, adminRequest(http.MethodGet, "/flow/t1", "", nil)).Code)
	page := serve(h, request(http.MethodGet, "/flow/t1", map[string]string{"Accept": "text/html"}))
	assert.NotEqual(t, http.StatusUnauthorized, page.Code, "the editor page itself is public")

	reader := loginAs(t, h, "reader", "reader-pw")
	headers := bearer(reader)
	assert.Equal(t, http.StatusOK, serve(h, adminRequest(http.MethodGet, "/flows", "", headers)).Code)
	assert.Equal(t, http.StatusForbidden, serve(h, adminRequest(http.MethodPost, "/flows", nodeREDFlows, headers)).Code)

	w := serve(h, adminRequest(http.MethodGet, "/settings", "", headers))
	var settings map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &settings))
	assert.Equal(t, map[string]any{"username": "reader", "permissions": "read"}, settings["user"])

	admin := loginAs(t, h, "admin", "admin-pw")
	assert.Equal(t, http.StatusNoContent, serve(h, adminRequest(http.MethodPost, "/flows", nodeREDFlows, bearer(admin))).Code)
}
