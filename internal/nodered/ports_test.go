package nodered

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/GrimbiXcode/Go-RED/internal/engine"
	_ "github.com/GrimbiXcode/Go-RED/internal/nodes/ask"
	_ "github.com/GrimbiXcode/Go-RED/internal/nodes/junction"
)

// A node with several named outputs keeps what is wired to which.
func TestNamedOutputsSurviveExportAndImport(t *testing.T) {
	flow := engine.NewFlow("f", "F")
	flow.Nodes["k"] = &engine.Node{ID: "k", Type: "ask", Config: map[string]any{}}
	flow.Nodes["a"] = &engine.Node{ID: "a", Type: "junction", Config: map[string]any{}}
	flow.Nodes["b"] = &engine.Node{ID: "b", Type: "junction", Config: map[string]any{}}
	wire := func(source, port, target string) {
		flow.Connections = append(flow.Connections, engine.NodeConnection{ID: source + port, SourceNode: source, SourcePort: port, TargetNode: target, TargetPort: "input"})
	}
	wire("k", "answer", "a")
	wire("k", "timeout", "b")
	raws := Export(flow, nil, nil)
	for _, raw := range raws {
		if raw["id"] == "k" {
			assert.Equal(t, [][]string{{"a"}, {"b"}}, raw["wires"])
		}
	}

	data, err := json.Marshal(raws)
	require.NoError(t, err)
	back, err := Import(data)
	require.NoError(t, err)
	got := map[string]string{}
	for _, c := range back.Flows[0].Connections {
		got[c.SourceNode+" "+c.SourcePort] = c.TargetNode
	}
	assert.Equal(t, map[string]string{"k answer": "a", "k timeout": "b"}, got)
}
