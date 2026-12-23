package nodered

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/GrimbiXcode/Go-RED/internal/engine"
	_ "github.com/GrimbiXcode/Go-RED/internal/nodes/ask"
	_ "github.com/GrimbiXcode/Go-RED/internal/nodes/junction"
	_ "github.com/GrimbiXcode/Go-RED/internal/nodes/queuenode"
)

// A node with several named outputs keeps what is wired to which.
func TestNamedOutputsSurviveExportAndImport(t *testing.T) {
	flow := engine.NewFlow("f", "F")
	config := map[string]any{"confirm": "nodes", "nodes": []any{"a"}, "parallel": 3.0, "full": "oldest", "maxAgeMs": 60000.0}
	flow.Nodes["q"] = &engine.Node{ID: "q", Type: "queue", Config: config}
	flow.Nodes["k"] = &engine.Node{ID: "k", Type: "ask", Config: map[string]any{}}
	flow.Nodes["a"] = &engine.Node{ID: "a", Type: "junction", Config: map[string]any{}}
	flow.Nodes["b"] = &engine.Node{ID: "b", Type: "junction", Config: map[string]any{}}
	wire := func(source, port, target string) {
		flow.Connections = append(flow.Connections, engine.NodeConnection{ID: source + port, SourceNode: source, SourcePort: port, TargetNode: target, TargetPort: "input"})
	}
	wire("q", "output", "a")
	wire("q", "refused", "b")
	wire("k", "timeout", "b")
	raws := Export(flow, nil, nil)
	for _, raw := range raws {
		switch raw["id"] {
		case "q":
			assert.Equal(t, [][]string{{"a"}, {"b"}}, raw["wires"])
		case "k":
			assert.Equal(t, [][]string{{}, {"b"}}, raw["wires"])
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
	assert.Equal(t, map[string]string{"q output": "a", "q refused": "b", "k timeout": "b"}, got)
	for key, value := range config {
		assert.Equal(t, value, back.Flows[0].Nodes["q"].Config[key], key)
	}
}
