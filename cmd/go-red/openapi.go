package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"

	"github.com/google/uuid"

	"github.com/GrimbiXcode/Go-RED/internal/engine"
	"github.com/GrimbiXcode/Go-RED/internal/nodered"
	"github.com/GrimbiXcode/Go-RED/internal/openapi"
)

// openAPIDocument returns the OpenAPI document an import has: as JSON, as
// YAML, or as a JSON string with either.
func openAPIDocument(body []byte) (map[string]any, bool) {
	var decoded any
	if json.Unmarshal(body, &decoded) == nil {
		switch v := decoded.(type) {
		case map[string]any:
			return v, openapi.Is(v)
		case string:
			return openapi.Decode([]byte(v))
		}
		return nil, false
	}
	return openapi.Decode(body)
}

// flowOfOpenAPI makes a flow with an endpoint for each operation. Until
// somebody builds what is between, it answers with the example of the
// description or says that it is not made yet.
func flowOfOpenAPI(doc map[string]any) (*nodered.ImportResult, error) {
	spec, err := openapi.Read(doc)
	if err != nil {
		return nil, err
	}
	name := spec.Title
	if name == "" {
		name = "OpenAPI"
	}
	flow := engine.NewFlow("openapi", name)
	flow.Description = spec.Description
	secured, examples := 0, 0
	for i, op := range spec.Operations {
		y := float64(60 + 80*i)
		config := map[string]any{"method": op.Method, "path": op.Path, "summary": op.Summary, "details": op.Description}
		if op.Upload {
			config["upload"] = true
		}
		if op.Body != "" {
			config["schema"] = op.Body
		}
		if op.Answer != "" {
			config["answerSchema"] = op.Answer
		}
		status, payload, between := http.StatusNotImplemented, any(map[string]any{"error": "not implemented"}), "not implemented"
		if op.HasExample {
			status, payload, between = op.Status, op.Example, "example"
			if op.Example == nil {
				payload = ""
			} else {
				examples++
			}
		}
		text, err := json.Marshal(payload)
		if err != nil {
			return nil, fmt.Errorf("the example of %s %s cannot be read", op.Method, op.Path)
		}
		if op.Secured {
			secured++
		}
		in := &engine.Node{ID: uuid.NewString(), Type: "http in", Name: op.Name, X: 60, Y: y, Config: config}
		set := &engine.Node{ID: uuid.NewString(), Type: "change", Name: between, X: 360, Y: y, Config: map[string]any{"rules": []any{map[string]any{
			"action": "set", "target": map[string]any{"type": "msg", "path": "payload"}, "value": map[string]any{"type": "json", "value": string(text)}}}}}
		out := &engine.Node{ID: uuid.NewString(), Type: "http response", X: 660, Y: y, Config: map[string]any{"statusCode": float64(status)}}
		for _, n := range []*engine.Node{in, set, out} {
			if err := flow.AddNode(n); err != nil {
				return nil, err
			}
		}
		flow.Connections = append(flow.Connections,
			engine.NodeConnection{ID: uuid.NewString(), SourceNode: in.ID, SourcePort: "output", TargetNode: set.ID, TargetPort: "input"},
			engine.NodeConnection{ID: uuid.NewString(), SourceNode: set.ID, SourcePort: "output", TargetNode: out.ID, TargetPort: "input"})
	}
	warnings := spec.Warnings
	if secured > 0 {
		warnings = append([]string{fmt.Sprintf("choose an access profile for %s that need credentials; until then they are closed", endpoints(secured))}, warnings...)
	}
	if examples > 0 {
		warnings = append(warnings, fmt.Sprintf("until you replace it, the example of the description is the answer of %s", endpoints(examples)))
	}
	return &nodered.ImportResult{Flows: []*engine.Flow{flow}, Warnings: warnings}, nil
}

func endpoints(n int) string {
	return strings.Replace(fmt.Sprintf("%d endpoint(s)", n), "(s)", map[bool]string{false: "s"}[n == 1], 1)
}
