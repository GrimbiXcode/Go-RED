package openapi

import (
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/GrimbiXcode/Go-RED/internal/msgschema"
)

const shop = `
openapi: 3.0.3
info: {title: Orders, description: Of the plant, version: 1.0.0}
servers:
  - url: https://{host}/erp/{version}/
    variables: {host: {default: example.com}, version: {default: v2}}
security: [{key: []}]
paths:
  /orders:
    parameters:
      - {name: tenant, in: header, required: true, schema: {type: string}}
    get:
      summary: All orders
      security: []
      parameters:
        - $ref: '#/components/parameters/limit'
      responses:
        200:
          description: ok
          content:
            application/json:
              example: [{id: 1, day: 2027-01-04}]
    post:
      operationId: createOrder
      description: Makes one.
      requestBody:
        content:
          application/json; charset=utf-8:
            schema: {$ref: '#/components/schemas/Order'}
      responses:
        '201':
          description: made
          content:
            application/hal+json:
              schema: {$ref: '#/components/schemas/Order'}
        '400': {description: no}
  /orders/{id}:
    delete:
      security: [{key: []}, {}]
      responses: {'204': {description: gone}}
    trace: {responses: {}}
  /orders/{id}/drawing:
    put:
      requestBody:
        content:
          multipart/form-data: {schema: {type: object}}
      responses: {default: {description: x}}
  /files/{name}.pdf:
    get: {responses: {}}
components:
  parameters:
    limit: {name: limit, in: query, description: "How many\n at most", schema: {type: integer}}
  schemas:
    Order:
      type: object
      required: [id, article, amount]
      example: {id: 7}
      properties:
        id: {type: integer, readOnly: true}
        article: {type: string, nullable: true, enum: [a, b]}
        amount: {type: number, minimum: 0, exclusiveMinimum: true}
        note: {type: string, pattern: '^(?!x)'}
        parts:
          type: array
          items: {$ref: '#/components/schemas/Order', description: ignored in 3.0}
`

func read(t *testing.T, text string) *Spec {
	t.Helper()
	doc, ok := Decode([]byte(text))
	require.True(t, ok)
	spec, err := Read(doc)
	require.NoError(t, err)
	return spec
}

func TestRead(t *testing.T) {
	spec := read(t, shop)
	assert.Equal(t, "Orders", spec.Title)
	require.Len(t, spec.Operations, 4)

	list := spec.Operations[0]
	assert.Equal(t, "GET /erp/v2/orders", list.Method+" "+list.Path)
	assert.Equal(t, "GET /erp/v2/orders", list.Name)
	assert.False(t, list.Secured)
	assert.Equal(t, "Parameters:\n\n- `tenant` (header, required)\n- `limit` (query): How many at most", list.Description)
	assert.Equal(t, 200, list.Status)
	example, err := json.Marshal(list.Example)
	require.NoError(t, err)
	assert.JSONEq(t, `[{"id":1,"day":"2027-01-04"}]`, string(example))

	create := spec.Operations[1]
	assert.Equal(t, "createOrder", create.Name)
	assert.True(t, create.Secured)
	assert.Equal(t, 201, create.Status)
	assert.Equal(t, map[string]any{"id": 7}, create.Example)
	body, err := msgschema.Compile(create.Body)
	require.NoError(t, err)
	for text, problems := range map[string]int{
		`{"article":"a","amount":1}`: 0, `{"article":null,"amount":1,"parts":[{"article":"b","amount":2}]}`: 0,
		`{"article":"a","amount":0}`: 1, `{"article":"c","amount":1}`: 1, `{"amount":1}`: 1, `{"article":"a","amount":1,"parts":[{}]}`: 1,
	} {
		found, err := body.CheckJSON([]byte(text))
		require.NoError(t, err)
		assert.Equal(t, problems > 0, len(found) > 0, "%s %v", text, found)
	}
	answer, err := msgschema.Compile(create.Answer)
	require.NoError(t, err)
	found, err := answer.CheckJSON([]byte(`{"article":"a","amount":1}`))
	require.NoError(t, err)
	assert.NotEmpty(t, found, "an answer has its id")

	remove := spec.Operations[2]
	assert.Equal(t, "/erp/v2/orders/:id", remove.Path)
	assert.False(t, remove.Secured, "also possible without")
	assert.Equal(t, 204, remove.Status)
	assert.True(t, remove.HasExample)
	assert.True(t, spec.Operations[3].Upload)
	assert.False(t, spec.Operations[3].HasExample)
	assert.Equal(t, []string{
		"/files/{name}.pdf was left out: a parameter must be a whole part of the path",
		"POST /erp/v2/orders: the pattern \"^(?!x)\" cannot be used here and is not checked",
		"/orders/{id}: TRACE is not possible",
	}, spec.Warnings)
}

func TestReadMistakes(t *testing.T) {
	for want, doc := range map[string]string{
		"Swagger 2.0":  `{"swagger":"2.0"}`,
		"OpenAPI 4.0":  `{"openapi":"4.0.0"}`,
		"no endpoints": `{"openapi":"3.1.0","paths":{"/a":7,"b":{"$ref":"#/x"},"/c":{"$ref":"other.yaml"},"/:x":{"get":{}}}}`,
	} {
		d, ok := Decode([]byte(doc))
		require.True(t, ok)
		_, err := Read(d)
		assert.ErrorContains(t, err, want)
	}
	for _, text := range []string{"", "[]", "name: x", "a: [", `"openapi"`} {
		_, ok := Decode([]byte(text))
		assert.False(t, ok, text)
	}
	spec := read(t, `{"openapi":"3.1.0","paths":{"/a":{"post":{"requestBody":{"content":{"application/json":{"schema":{"type":"object","properties":{"a":{"$ref":"x.json"},"b":{"type":"wrong"}}}}}}}},
		"/b":{"$ref":"#/components/pathItems/b"},"/c":{"post":{"requestBody":{"content":{"application/json":{"schema":{"$ref":"#/components/schemas/C","minProperties":2}}}}}}},
		"components":{"pathItems":{"b":{"get":{"responses":{"2XX":{"$ref":"#/components/responses/gone"}}}}},"schemas":{"C":{"$ref":"#/components/schemas/C~1x"},"C/x":{"type":"object"}}}}`)
	require.Len(t, spec.Operations, 3)
	assert.Empty(t, spec.Operations[0].Body)
	assert.Equal(t, 200, spec.Operations[1].Status)
	c, err := msgschema.Compile(spec.Operations[2].Body)
	require.NoError(t, err)
	found, err := c.CheckJSON([]byte(`{"a":1}`))
	require.NoError(t, err)
	assert.Len(t, found, 1, "3.1 counts what is beside a reference")
	assert.Len(t, spec.Warnings, 3)

	// Two schemas that are nothing but each other.
	spec = read(t, `{"openapi":"3.1.0","paths":{"/a":{"post":{"requestBody":{"content":{"application/json":{"schema":{"$ref":"#/components/schemas/A"}}}}}}},"components":{"schemas":{"A":{"$ref":"#/components/schemas/B"},"B":{"$ref":"#/components/schemas/A"}}}}`)
	assert.Len(t, spec.Operations, 1)

	many := strings.Repeat(`"/%":{"get":{},"put":{}},`, 251)
	for i := range 251 {
		many = strings.Replace(many, "%", strings.Repeat("x", i+1), 1)
	}
	d, _ := Decode([]byte(`{"openapi":"3.1.0","paths":{` + strings.TrimSuffix(many, ",") + `}}`))
	_, err = Read(d)
	assert.ErrorContains(t, err, "more than 500")
}

func TestDescribe(t *testing.T) {
	schema := `{"type":"object","properties":{"next":{"$ref":"#"},"kind":{"$ref":"#/$defs/kind"},"default":{"const":{"$ref":"#/x"}}},"$defs":{"kind":{"enum":["a"]}}}`
	doc := Describe(Info{Title: "Plant", Version: "2", Description: "d", Server: "https://x"}, []Endpoint{
		{Method: "POST", Path: "/m/:id/state", Summary: "New state", Body: schema, Answer: `{"type":"boolean"}`, Access: &Access{Scheme: SchemeKey, Header: "X-API-Key", Roles: []string{"write"}}},
		{Method: "GET", Path: "/m/:id/state", Description: "Now", Access: &Access{Scheme: SchemeKey, Header: "X-Other"}},
		{Method: "GET", Path: "/m-id/:state"},
		{Method: "GET", Path: "/files/:path/*", Access: &Access{Scheme: SchemeJWT}},
		{Method: "PUT", Path: "/up", Upload: true, Access: &Access{Scheme: SchemeKey, Header: "X-API-Key"}},
	})
	text, err := json.MarshalIndent(doc, "", "  ")
	require.NoError(t, err)
	if dir := os.Getenv("GORED_TEST_OPENAPI_OUT"); dir != "" { // to try other tools on it
		require.NoError(t, os.WriteFile(dir, text, 0o600))
	}
	var got map[string]any
	require.NoError(t, json.Unmarshal(text, &got))
	paths := got["paths"].(map[string]any)
	assert.Len(t, paths, 4)
	both := paths["/m/{id}/state"].(map[string]any)
	post := both["post"].(map[string]any)
	assert.Equal(t, "postMIdState", post["operationId"])
	assert.Equal(t, []any{map[string]any{"key2": []any{"write"}}}, post["security"])
	assert.Contains(t, post["responses"], "200")
	assert.Contains(t, post["responses"], "422")
	assert.Equal(t, []any{map[string]any{"key": []any{}}}, both["get"].(map[string]any)["security"])
	assert.NotContains(t, paths["/m-id/{state}"].(map[string]any)["get"], "security")
	assert.Equal(t, "getMIdState2", both["get"].(map[string]any)["operationId"])
	assert.Contains(t, paths, "/files/{path}/{path_}")
	components := got["components"].(map[string]any)
	body := components["schemas"].(map[string]any)["postMIdStateBody"].(map[string]any)
	properties := body["properties"].(map[string]any)
	assert.Equal(t, map[string]any{"$ref": "#/components/schemas/postMIdStateBody"}, properties["next"])
	assert.Equal(t, map[string]any{"$ref": "#/components/schemas/postMIdStateBody/$defs/kind"}, properties["kind"])
	assert.Equal(t, map[string]any{"const": map[string]any{"$ref": "#/x"}}, properties["default"])
	assert.Len(t, components["securitySchemes"], 3)

	// What was written can be read again.
	spec := read(t, string(text))
	assert.Empty(t, spec.Warnings)
	require.Len(t, spec.Operations, 5)
	for _, op := range spec.Operations {
		if op.Body != "" {
			_, err := msgschema.Compile(op.Body)
			require.NoError(t, err)
		}
	}
}
