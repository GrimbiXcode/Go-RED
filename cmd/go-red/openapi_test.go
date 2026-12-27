package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const orderAPI = `openapi: 3.0.3
info: {title: Orders}
security: [{key: []}]
paths:
  /orders/{id}:
    get:
      operationId: getOrder
      responses: {'200': {description: ok, content: {application/json: {example: {id: 1}}}}}
    delete: {responses: {'204': {description: gone}}}
    put:
      security: []
      requestBody: {content: {application/json: {schema: {type: object}}}}
      responses: {}
`

func TestImportOpenAPI(t *testing.T) {
	eng, h := newTestServer(t)
	text, err := json.Marshal(orderAPI)
	require.NoError(t, err)
	for _, body := range []string{orderAPI, string(text)} { // as a file, and as the editor sends it
		r := httptest.NewRequest(http.MethodPost, "/api/flows/import", strings.NewReader(body))
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
		var result struct {
			Format, FlowID, Name string
			Warnings             []string
		}
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &result))
		assert.Equal(t, "openapi", result.Format)
		assert.Equal(t, "Orders", result.Name)
		assert.Equal(t, []string{"choose an access profile for 2 endpoints that need credentials; until then they are closed",
			"until you replace it, the example of the description is the answer of 1 endpoint"}, result.Warnings)
		flow, err := eng.GetFlow(result.FlowID)
		require.NoError(t, err)
		assert.Len(t, flow.Nodes, 9)
		assert.Len(t, flow.Connections, 6)
		status := map[string]any{}
		for _, c := range flow.Connections {
			if in := flow.Nodes[c.SourceNode]; in.Type == "http in" {
				for _, next := range flow.Connections {
					if next.SourceNode == c.TargetNode {
						status[in.Config["method"].(string)] = flow.Nodes[next.TargetNode].Config["statusCode"]
					}
				}
				assert.Equal(t, "/orders/:id", in.Config["path"])
			}
		}
		assert.Equal(t, map[string]any{"GET": 200.0, "DELETE": 204.0, "PUT": 501.0}, status)
	}
	w := do(t, h, http.MethodPost, "/api/flows/import", map[string]any{"swagger": "2.0"})
	assert.Equal(t, http.StatusBadRequest, w.Code)
	assert.Contains(t, w.Body.String(), "Swagger 2.0")
	for _, bad := range []string{"name: x", `"x"`, "7", ""} {
		r := httptest.NewRequest(http.MethodPost, "/api/flows/import", strings.NewReader(bad))
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		assert.Equal(t, http.StatusBadRequest, w.Code, bad)
	}
}
