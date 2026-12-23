package main

import (
	"fmt"
	"net/http"
	"path/filepath"
	"testing"
	"time"

	"github.com/GrimbiXcode/Go-RED/internal/dto"
	"github.com/GrimbiXcode/Go-RED/internal/engine"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/nodetest"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func plantBroker(id, url, password string) map[string]any {
	config := map[string]any{"url": url}
	if password != "" {
		config["password"] = password
	}
	return map[string]any{"id": id, "type": "mqtt-broker", "name": "Plant", "config": config}
}

func mqttInNode(id, broker string) map[string]any {
	return map[string]any{"id": id, "type": "mqtt in", "config": map[string]any{"broker": broker, "topic": "t"}}
}

func sharedDraft(t *testing.T, h http.Handler) dto.Flow {
	t.Helper()
	w := do(t, h, http.MethodGet, "/api/flows/"+engine.SharedFlowID, nil)
	require.Equal(t, http.StatusOK, w.Code)
	var out dto.Flow
	decodeBody(t, w, &out)
	return out
}

func TestMoveConfigNode(t *testing.T) {
	_, h := newTestServer(t)
	createFlow(t, h, "one", "One")
	createFlow(t, h, "two", "Two")
	putFlow(t, h, "one", map[string]any{"b": plantBroker("b", "tcp://127.0.0.1:1", "hunter2"), "in": mqttInNode("in", "b")})
	move := func(method, node string) (int, dto.MoveConfigNodeResponse) {
		w := do(t, h, method, "/api/flows/one/nodes/"+node+"/shared", nil)
		assert.NotContains(t, w.Body.String(), "hunter2")
		var out dto.MoveConfigNodeResponse
		if w.Code == http.StatusOK {
			decodeBody(t, w, &out)
		}
		return w.Code, out
	}
	code, moved := move(http.MethodPost, "b")
	require.Equal(t, http.StatusOK, code)
	assert.NotContains(t, moved.Flow.Nodes, "b")
	assert.Equal(t, registry.SecretPlaceholder, moved.Shared.Nodes["b"].Config["password"])

	putFlow(t, h, "two", map[string]any{"in": mqttInNode("in", "b")})
	var nodes []dto.ConfigNode
	decodeBody(t, do(t, h, http.MethodGet, "/api/config-nodes", nil), &nodes)
	require.Len(t, nodes, 1)
	assert.Equal(t, dto.NodeContainer{Kind: "shared", ID: "_shared"}, nodes[0].Container)
	assert.Len(t, nodes[0].UsedIn, 2)
	assert.True(t, nodes[0].Changed)
	assert.ElementsMatch(t, []string{"one/in", "two/in"}, search(t, h, "uses:b"))

	code, _ = move(http.MethodDelete, "b")
	assert.Equal(t, http.StatusConflict, code, "two uses it")
	putFlow(t, h, "two", map[string]any{})
	code, moved = move(http.MethodDelete, "b")
	require.Equal(t, http.StatusOK, code)
	assert.Contains(t, moved.Flow.Nodes, "b")
	assert.Empty(t, moved.Shared.Nodes)
	code, _ = move(http.MethodPost, "in")
	assert.Equal(t, http.StatusUnprocessableEntity, code)
	code, _ = move(http.MethodPost, "nope")
	assert.Equal(t, http.StatusNotFound, code)
}

func TestSharedNodesAreNoFlow(t *testing.T) {
	_, h := newTestServer(t)
	assert.JSONEq(t, "[]", do(t, h, http.MethodGet, "/api/flows", nil).Body.String())
	assert.Equal(t, http.StatusUnprocessableEntity, do(t, h, http.MethodDelete, "/api/flows/_shared", nil).Code)
	assert.Equal(t, http.StatusUnprocessableEntity, do(t, h, http.MethodPost, "/api/flows/_shared/undeploy", nil).Code)
	assert.Equal(t, http.StatusOK, do(t, h, http.MethodPost, "/api/flows/_shared/deploy", nil).Code)
	w := do(t, h, http.MethodPut, "/api/flows/_shared", map[string]any{"nodes": map[string]any{"in": mqttInNode("in", "b")}})
	assert.Equal(t, http.StatusUnprocessableEntity, w.Code)
	assert.Equal(t, http.StatusConflict, do(t, h, http.MethodPost, "/api/flows", dto.FlowCreateRequest{ID: "_shared", Name: "x"}).Code)
}

func TestExportCarriesSharedNodes(t *testing.T) {
	for _, format := range []string{"", "?format=node-red"} {
		_, from := newTestServer(t)
		createFlow(t, from, "one", "One")
		putFlow(t, from, "_shared", map[string]any{"b": plantBroker("b", "tcp://test:1883", "hunter2"), "unused": plantBroker("unused", "tcp://x:1", "")})
		putFlow(t, from, "one", map[string]any{"in": mqttInNode("in", "b")})
		w := do(t, from, http.MethodGet, "/api/flows/one/export"+format, nil)
		require.Equal(t, http.StatusOK, w.Code)
		assert.NotContains(t, w.Body.String(), "hunter2")
		assert.NotContains(t, w.Body.String(), "unused")
		export := w.Body.String()

		load := func(h http.Handler) (flow dto.Flow, shared sharedImport, warnings []string) {
			w := serve(h, withBody(request(http.MethodPost, "/api/flows/import", nil), export))
			require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
			var resp struct {
				FlowID   string
				Shared   sharedImport
				Warnings []string
			}
			decodeBody(t, w, &resp)
			decodeBody(t, do(t, h, http.MethodGet, "/api/flows/"+resp.FlowID, nil), &flow)
			return flow, resp.Shared, resp.Warnings
		}

		_, empty := newTestServer(t)
		flow, shared, _ := load(empty)
		assert.Equal(t, []string{"b"}, shared.Created, format)
		assert.Equal(t, "b", flow.Nodes["in"].Config["broker"])
		assert.Equal(t, "tcp://test:1883", sharedDraft(t, empty).Nodes["b"].Config["url"])
		_, shared, warnings := load(empty)
		assert.Equal(t, []string{"b"}, shared.Kept, "the same again")
		assert.Empty(t, warnings)
		assert.Len(t, sharedDraft(t, empty).Nodes, 1)

		// Production has its own broker under this ID.
		_, production := newTestServer(t)
		putFlow(t, production, "_shared", map[string]any{"b": plantBroker("b", "tcp://production:1883", "")})
		_, shared, warnings = load(production)
		assert.Equal(t, []string{"b"}, shared.Kept)
		assert.Len(t, warnings, 1)
		assert.Equal(t, "tcp://production:1883", sharedDraft(t, production).Nodes["b"].Config["url"])

		// Something else has the ID.
		_, other := newTestServer(t)
		putFlow(t, other, "_shared", map[string]any{"b": map[string]any{"id": "b", "type": "tls-config", "config": map[string]any{}}})
		flow, shared, _ = load(other)
		require.Len(t, shared.Created, 1)
		assert.NotEqual(t, "b", shared.Created[0])
		assert.Equal(t, shared.Created[0], flow.Nodes["in"].Config["broker"])
	}
}

func TestSharedNodesInTheProject(t *testing.T) {
	p := newProjectServer(t)
	p.flow("a", map[string]any{"f": function("1")})
	p.save("without")
	p.call(201, "POST", "/api/project/branches", dto.ProjectBranchRequest{Name: "with"}, nil)
	putFlow(t, p.h, "_shared", map[string]any{"b": broker("hunter2")})
	p.save("with")
	files, err := filepath.Glob(filepath.Join(p.dir, "flows", "_shared.json"))
	require.NoError(t, err)
	assert.Len(t, files, 1)
	for range 2 {
		p.call(200, "POST", "/api/project/switch", dto.ProjectBranchRequest{Name: "main"}, nil)
		assert.Equal(t, "no node", p.password("_shared", "b"))
		p.call(200, "POST", "/api/project/switch", dto.ProjectBranchRequest{Name: "with"}, nil)
		assert.Equal(t, registry.SecretPlaceholder, p.password("_shared", "b"))
	}
	creds, _, err := openFlowStore(p.config, registry.GetGlobalRegistry())
	require.NoError(t, err)
	assert.Equal(t, "hunter2", creds.Credentials().Flow("_shared")["b"]["password"])
}

// Nobody opens a config node to look at it: the list and /metrics say when
// its certificates end.
func TestConfigNodesShowTheirStatus(t *testing.T) {
	e, h := newTestServer(t)
	end := time.Now().AddDate(0, 0, 10)
	ca := nodetest.NewAuthority(t, end)
	require.Equal(t, http.StatusCreated, do(t, h, http.MethodPost, "/api/flows", dto.FlowCreateRequest{ID: "one", Name: "One"}).Code)
	putFlow(t, h, "one", map[string]any{"certs": map[string]any{"id": "certs", "type": "tls-config", "config": map[string]any{"certType": "pem", "ca": ca.PEM}}})
	list := func() dto.ConfigNode {
		var nodes []dto.ConfigNode
		decodeBody(t, do(t, h, http.MethodGet, "/api/config-nodes", nil), &nodes)
		require.Len(t, nodes, 1)
		return nodes[0]
	}
	assert.Nil(t, list().Status, "it does not run")
	require.Equal(t, http.StatusOK, do(t, h, http.MethodPost, "/api/flows/one/deploy", nil).Code)
	t.Cleanup(func() { _ = e.Undeploy("one") })
	status := list().Status
	require.NotNil(t, status)
	assert.Equal(t, "yellow", status.Fill)
	assert.Equal(t, "CA expires on "+end.UTC().Format(time.DateOnly), status.Text)
	assert.Contains(t, do(t, h, http.MethodGet, "/metrics", nil).Body.String(),
		fmt.Sprintf(`gored_certificate_expiry_timestamp_seconds{flow="one",node="certs",kind="ca"} %d`, end.Unix()))

	require.NoError(t, e.Undeploy("one"))
	assert.Nil(t, list().Status)
	assert.NotContains(t, do(t, h, http.MethodGet, "/metrics", nil).Body.String(), `node="certs"`)
}
