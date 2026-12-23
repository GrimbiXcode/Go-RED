package nodered

import (
	"testing"

	"github.com/GrimbiXcode/Go-RED/internal/engine"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const linkFlow = `[
 {"id":"tabA","type":"tab","label":"A"},
 {"id":"tabB","type":"tab","label":"B"},
 {"id":"outA","type":"link out","z":"tabA","mode":"link","links":["inA","inB","gone"],"x":1,"y":1,"wires":[]},
 {"id":"inA","type":"link in","z":"tabA","links":["outA"],"x":1,"y":1,"wires":[[]]},
 {"id":"call","type":"link call","z":"tabA","links":["inB"],"linkType":"static","timeout":"5","x":1,"y":1,"wires":[[]]},
 {"id":"dyn","type":"link call","z":"tabA","links":[],"linkType":"dynamic","timeout":"","x":1,"y":1,"wires":[[]]},
 {"id":"inB","type":"link in","z":"tabB","name":"lib","links":["outA","call"],"x":1,"y":1,"wires":[["ret"]]},
 {"id":"ret","type":"link out","z":"tabB","mode":"return","links":[],"x":1,"y":1,"wires":[]}
]`

func TestImportLinksAcrossTabs(t *testing.T) {
	result, err := Import([]byte(linkFlow))
	require.NoError(t, err)
	require.Len(t, result.Flows, 2)
	assert.Equal(t, []string{`link out "outA" links to "gone", which is not part of the export`}, result.Warnings)
	a, b := result.Flows[0].Nodes, result.Flows[1].Nodes

	assert.Equal(t, []interface{}{"inA", "tabB:inB", "gone"}, a["outA"].Config["links"], "targets on another tab name their flow")
	assert.Equal(t, "link", a["outA"].Config["mode"])
	assert.Equal(t, map[string]interface{}{"links": "tabB:inB", "linkType": "static", "timeout": 5.0}, a["call"].Config)
	assert.Equal(t, map[string]interface{}{"links": "", "linkType": "dynamic", "timeout": 30.0}, a["dyn"].Config)
	assert.Equal(t, "return", b["ret"].Config["mode"])

	RenameLinkFlows(a, map[string]string{"tabB": "flow-b"})
	assert.Equal(t, []interface{}{"inA", "flow-b:inB", "gone"}, a["outA"].Config["links"])
	assert.Equal(t, "flow-b:inB", a["call"].Config["links"])
}

func TestExportLinksDropsTheFlow(t *testing.T) {
	flow := engine.NewFlow("a", "A")
	flow.Nodes["out"] = &engine.Node{ID: "out", Type: "link out", Config: map[string]interface{}{"links": []interface{}{"x", "b:y"}, "mode": "return"}}
	flow.Nodes["call"] = &engine.Node{ID: "call", Type: "link call", Config: map[string]interface{}{"links": "b:y", "linkType": "static", "timeout": 2.5}}
	byID := map[string]Raw{}
	for _, raw := range Export(flow, nil, nil) {
		byID[str(raw["id"])] = raw
	}
	assert.Equal(t, []interface{}{"x", "y"}, byID["out"]["links"])
	assert.Equal(t, "return", byID["out"]["mode"])
	assert.Equal(t, []interface{}{"y"}, byID["call"]["links"])
	assert.Equal(t, "2.5", byID["call"]["timeout"])
	assert.Equal(t, [][]string{{}}, byID["call"]["wires"])
}
