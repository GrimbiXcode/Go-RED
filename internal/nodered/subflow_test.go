package nodered

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/GrimbiXcode/Go-RED/internal/engine"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const subflowSample = `[
 {"id":"sf1","type":"subflow","name":"Double","info":"doubles","category":"util","color":"#DDAA99",
  "in":[{"x":50,"y":30,"wires":[{"id":"c1"}]}],
  "out":[{"x":400,"y":30,"wires":[{"id":"c1","port":0}]},{"x":400,"y":90,"wires":[{"id":"sf1","port":0}]}],
  "env":[{"name":"FACTOR","type":"num","value":"2"},{"name":"SECRET","type":"cred"}],
  "status":{"x":0,"y":0,"wires":[]}},
 {"id":"c1","type":"change","z":"sf1","name":"","rules":[{"t":"set","p":"payload","pt":"msg","to":"FACTOR","tot":"env"}],"x":200,"y":30,"wires":[[]]},
 {"id":"gs","type":"group","z":"sf1","name":"Inner","style":{"label":true},"nodes":["c1"],"x":100,"y":0,"w":200,"h":80},
 {"id":"tab1","type":"tab","label":"Main"},
 {"id":"inj","type":"inject","z":"tab1","payload":"1","payloadType":"num","x":100,"y":100,"wires":[["inst"]]},
 {"id":"inst","type":"subflow:sf1","z":"tab1","name":"Twice","env":[{"name":"FACTOR","type":"num","value":"3"}],"g":"g1","x":300,"y":100,"wires":[["dbg"],[]]},
 {"id":"dbg","type":"debug","z":"tab1","complete":"false","g":"g1","x":500,"y":100,"wires":[]},
 {"id":"g1","type":"group","z":"tab1","name":"Frame","style":{"stroke":"#999"},"nodes":["inst","dbg","ghost"],"env":[{"name":"MODE","value":"x"}],"x":200,"y":60,"w":400,"h":100}
]`

func TestImport_SubflowsInstancesAndGroups(t *testing.T) {
	result, err := Import([]byte(subflowSample))
	require.NoError(t, err)
	require.Len(t, result.Subflows, 1)
	require.Len(t, result.Flows, 1)

	sf := result.Subflows[0]
	assert.Equal(t, "Double", sf.Name)
	assert.Equal(t, "doubles", sf.Description)
	assert.Equal(t, "util", sf.Category)
	assert.Len(t, sf.Inputs, 1)
	assert.Len(t, sf.Outputs, 2)
	assert.Contains(t, sf.Nodes, "c1")
	assert.Equal(t, []engine.EnvVar{{Name: "FACTOR", Type: "num", Value: "2"}, {Name: "SECRET", Type: "str"}}, sf.Env)
	assert.ElementsMatch(t, []engine.NodeConnection{
		{ID: "sf1-in-c1", SourceNode: "$in", TargetNode: "c1", TargetPort: "input"},
		{ID: "sf1-c1-0-out-0", SourceNode: "c1", SourcePort: "output", TargetNode: "$out", TargetPort: "0"},
		{ID: "sf1-sf1-0-out-1", SourceNode: "$in", TargetNode: "$out", TargetPort: "1"},
	}, sf.Connections)
	assert.Equal(t, []string{"c1"}, sf.Groups["gs"].Nodes)
	require.NoError(t, sf.Validate())

	flow := result.Flows[0]
	inst := flow.Nodes["inst"]
	assert.Equal(t, "subflow:sf1", inst.Type)
	assert.Equal(t, []interface{}{map[string]interface{}{"name": "FACTOR", "type": "num", "value": "3"}}, inst.Config["env"])
	assert.Contains(t, flow.Connections, engine.NodeConnection{ID: "inst-0-dbg", SourceNode: "inst", SourcePort: "0", TargetNode: "dbg", TargetPort: "input"})
	g := flow.Groups["g1"]
	assert.Equal(t, []string{"inst", "dbg"}, g.Nodes, "members not on the tab are dropped")
	assert.Equal(t, map[string]interface{}{"stroke": "#999"}, g.Style)
	assert.Equal(t, []engine.EnvVar{{Name: "MODE", Type: "str", Value: "x"}}, g.Env)
	require.NoError(t, flow.Validate())

	joined := strings.Join(result.Warnings, "\n")
	assert.Contains(t, joined, `type "cred" is not supported`)
	assert.Contains(t, joined, "not on the same tab")
	assert.NotContains(t, joined, "not available in Go-RED", "instances are known nodes")
}

func TestExport_SubflowsRoundTrip(t *testing.T) {
	result, err := Import([]byte(subflowSample))
	require.NoError(t, err)

	exported := Export(result.Flows[0], result.Subflows, nil)
	data, err := json.Marshal(exported)
	require.NoError(t, err)
	assert.Equal(t, "subflow", exported[0]["type"], "subflow definitions come first")

	again, err := Import(data)
	require.NoError(t, err)
	require.Len(t, again.Subflows, 1)
	assert.ElementsMatch(t, result.Subflows[0].Connections, again.Subflows[0].Connections)
	assert.Equal(t, result.Subflows[0].Env, again.Subflows[0].Env)
	assert.Equal(t, result.Subflows[0].Groups["gs"].Nodes, again.Subflows[0].Groups["gs"].Nodes)
	assert.Equal(t, result.Flows[0].Groups["g1"].Nodes, again.Flows[0].Groups["g1"].Nodes)
	assert.Equal(t, result.Flows[0].Nodes["inst"].Config, again.Flows[0].Nodes["inst"].Config)
	assert.ElementsMatch(t, result.Flows[0].Connections, again.Flows[0].Connections)

	var inst Raw
	for _, raw := range exported {
		if raw["id"] == "inst" {
			inst = raw
		}
	}
	assert.Equal(t, "g1", inst["g"])
	assert.Len(t, inst["wires"], 2, "one wire list per subflow output")
}
