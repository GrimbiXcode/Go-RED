package nodered

import (
	"encoding/json"
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

const contribFlow = `[
 {"id":"t","type":"tab","label":"T"},
 {"id":"n1","type":"ui_button","z":"t","name":"b","group":"g1","x":100,"y":80,"wires":[["n2"],[],["n2"]]},
 {"id":"n2","type":"debug","z":"t","name":"","active":true,"complete":"payload","x":300,"y":80,"wires":[]},
 {"id":"g1","type":"ui_group","name":"Group","tab":"p1"},
 {"id":"p1","type":"ui_tab","name":"Page","icon":"home"},
 {"id":"other","type":"ui_group","name":"Unused"}
]`

func TestUnknownTypesSurviveARoundTrip(t *testing.T) {
	result, err := Import([]byte(contribFlow))
	require.NoError(t, err)
	flow := result.Flows[0]
	assert.Len(t, flow.Nodes, 2)
	assert.Len(t, result.Shared, 3)
	assert.NotContains(t, strings.Join(result.Warnings, "\n"), "wires from output")

	var ports []string
	for _, c := range flow.Connections {
		ports = append(ports, c.SourcePort)
	}
	assert.ElementsMatch(t, []string{"output", "2"}, ports)

	data, err := json.Marshal(Export(flow, nil, slices.Collect(maps.Values(result.Shared))))
	require.NoError(t, err)
	var raws []map[string]any
	require.NoError(t, json.Unmarshal(data, &raws))
	out := map[string]map[string]any{}
	for _, raw := range raws {
		out[raw["id"].(string)] = raw
	}
	assert.Equal(t, []any{[]any{"n2"}, []any{}, []any{"n2"}}, out["n1"]["wires"])
	assert.Equal(t, "g1", out["n1"]["group"])
	assert.Equal(t, map[string]any{"id": "g1", "type": "ui_group", "name": "Group", "tab": "p1"}, out["g1"], "still a config node")
}

func TestUnknownConfigNodesMayReferToEachOther(t *testing.T) {
	result, err := Import([]byte(`[{"id":"t","type":"tab"},{"id":"n","type":"x-in","z":"t","cfg":"a","wires":[[]]},{"id":"a","type":"x-a","z":"u","b":"b"},{"id":"b","type":"x-b","z":"u","a":"a"}]`))
	require.NoError(t, err)
	assert.Len(t, result.Flows[0].Nodes, 3, "those of another tab come along")
}

func TestExtensionTypesImportWithTheirCredentials(t *testing.T) {
	require.NoError(t, registry.GetGlobalRegistry().RegisterFactory("ext-test", func() registry.Node { return nil }, registry.NodeMetadata{
		Type: "ext-test", ConfigSchema: registry.Schema{Properties: map[string]registry.Property{"token": {Widget: registry.WidgetCredential}}},
	}))
	result, err := Import([]byte(`[{"id":"t","type":"tab"},{"id":"n","type":"ext-test","z":"t","url":"u","credentials":{"token":"s","other":"x"},"wires":[[]]}]`))
	require.NoError(t, err)
	assert.Empty(t, result.Warnings)
	assert.Equal(t, map[string]any{"url": "u", "token": "s"}, result.Flows[0].Nodes["n"].Config)
}
