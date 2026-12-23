package nodered

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/GrimbiXcode/Go-RED/internal/engine"
)

func TestAdminID(t *testing.T) {
	assert.Equal(t, "f1a2b3c4d5e6f708", AdminID("f1a2b3c4d5e6f708"))
	assert.Equal(t, "1a2b3c4d-5e6f7", AdminID("1a2b3c4d.5e6f7"))
	assert.Equal(t, AdminID("1a2b3c4d.5e6f7"), AdminID("1a2b3c4d.5e6f7"), "the same every time")
	assert.Equal(t, "x_tab", AdminID("_tab"))
	assert.Len(t, AdminID(string(make([]byte, 300))), 128)
	assert.Equal(t, "", AdminID(""))
}

func adminFlows() ([]*engine.Flow, []*engine.Subflow) {
	broker := func() *engine.Node {
		return &engine.Node{ID: "b", Type: "mqtt-broker", Config: map[string]any{"broker": "localhost", "username": "u"}}
	}
	f1 := engine.NewFlow("f1", "One")
	f1.Nodes["n1"] = &engine.Node{ID: "n1", Type: "mqtt in", Config: map[string]any{"broker": "b", "topic": "a"}}
	f1.Nodes["b"] = broker()
	f2 := engine.NewFlow("f2", "Two")
	f2.Nodes["n2"] = &engine.Node{ID: "n2", Type: "mqtt out", Config: map[string]any{"broker": "b"}}
	f2.Nodes["b"] = broker()
	f2.Nodes["s"] = &engine.Node{ID: "s", Type: "subflow:sf1"}
	sf := &engine.Subflow{ID: "sf1", Name: "Sub", Nodes: map[string]*engine.Node{}, Outputs: []engine.SubflowPort{{}}}
	return []*engine.Flow{f1, f2}, []*engine.Subflow{sf}
}

func TestExportAll(t *testing.T) {
	flows, subflows := adminFlows()
	raws := ExportAll(flows, subflows, nil, func(id string) bool { return id == "f2" })
	ids := []string{}
	for _, raw := range raws {
		ids = append(ids, str(raw["id"]))
	}
	assert.Equal(t, []string{"sf1", "f1", "b", "n1", "f2", "n2", "s"}, ids, "the shared broker once, subflows first")
	assert.Equal(t, false, raws[1]["disabled"])
	assert.Equal(t, true, raws[4]["disabled"], "a stopped flow is a disabled tab")
	assert.Equal(t, []interface{}{[]string{}}, toInterfaceWires(raws[6]["wires"]), "subflow outputs known")

	assert.Equal(t, Revision(raws), Revision(ExportAll(flows, subflows, nil, func(id string) bool { return id == "f2" })))
	assert.NotEqual(t, Revision(raws), Revision(ExportAll(flows, subflows, nil, nil)))
	assert.Equal(t, []Raw{}, ExportAll(nil, nil, nil, nil))
}

// toInterfaceWires normalizes wires through JSON for comparison.
func toInterfaceWires(v any) []interface{} {
	data, _ := json.Marshal(v)
	var out []interface{}
	_ = json.Unmarshal(data, &out)
	for i, w := range out {
		if list, ok := w.([]interface{}); ok && len(list) == 0 {
			out[i] = []string{}
		}
	}
	return out
}

func TestMarkCredentials(t *testing.T) {
	raws := []Raw{
		{"id": "b", "type": "mqtt-broker", "credentials": map[string]interface{}{"user": "u"}},
		{"id": "t", "type": "tls-config"},
		{"id": "n", "type": "debug"},
	}
	MarkCredentials(raws, map[string][]string{"b": {"password"}, "t": {"keyPem", "passphrase"}})
	assert.Equal(t, map[string]interface{}{"user": "u", "has_password": true}, raws[0]["credentials"])
	assert.Equal(t, map[string]interface{}{"has_keydata": true, "has_passphrase": true}, raws[1]["credentials"])
	assert.NotContains(t, raws[2], "credentials")
}

func TestImportStopsDisabledTabsAndIgnoresMarkers(t *testing.T) {
	data := `[
 {"id":"t1","type":"tab","label":"A","disabled":true},
 {"id":"n1","type":"debug","z":"t1","wires":[]},
 {"id":"n2","type":"debug","z":"t1","d":true,"wires":[]},
 {"id":"b","type":"mqtt-broker","broker":"h","credentials":{"user":"u","has_password":true}},
 {"id":"n3","type":"mqtt in","z":"t1","broker":"b","topic":"x","wires":[[]]}
]`
	result, err := ImportWithOptions([]byte(data), Options{StopDisabledTabs: true})
	require.NoError(t, err)
	assert.Equal(t, map[string]bool{"t1": true}, result.Stopped)
	flow := result.Flows[0]
	assert.False(t, flow.Nodes["n1"].Disabled, "the tab stops, the node stays enabled")
	assert.True(t, flow.Nodes["n2"].Disabled)
	assert.Empty(t, result.Warnings, "has_password is no unknown credential")
	assert.NotContains(t, result.Shared["b"].Config, "password")

	plain, err := Import([]byte(data))
	require.NoError(t, err)
	assert.True(t, plain.Flows[0].Nodes["n1"].Disabled, "the editor import still disables the nodes")
	assert.Nil(t, plain.Stopped)
}

func TestRenameIDs(t *testing.T) {
	data := `[
 {"id":"1a.2b","type":"tab","label":"A","disabled":true},
 {"id":"s.1","type":"subflow","name":"S","in":[],"out":[]},
 {"id":"i","type":"subflow:s.1","z":"1a.2b","wires":[]},
 {"id":"lo","type":"link out","z":"1a.2b","mode":"link","links":["li"],"wires":[]},
 {"id":"t2","type":"tab","label":"B"},
 {"id":"li","type":"link in","z":"t2","wires":[[]]}
]`
	result, err := ImportWithOptions([]byte(data), Options{StopDisabledTabs: true})
	require.NoError(t, err)
	rename := map[string]string{}
	for _, f := range result.Flows {
		rename[f.ID] = AdminID(f.ID)
	}
	for _, sf := range result.Subflows {
		rename[sf.ID] = AdminID(sf.ID)
	}
	result.RenameIDs(rename)
	assert.Equal(t, "1a-2b", result.Flows[0].ID)
	assert.Equal(t, "s-1", result.Subflows[0].ID)
	assert.Equal(t, "subflow:s-1", result.Flows[0].Nodes["i"].Type)
	assert.Equal(t, map[string]bool{"1a-2b": true}, result.Stopped)
	assert.Equal(t, []interface{}{"t2:li"}, result.Flows[0].Nodes["lo"].Config["links"])
}

// A config node of a tab stays there on the way through Node-RED's format,
// one of no tab stays shared, and one that several tabs have becomes shared,
// because Node-RED cannot say anything else.
func TestConfigNodesKeepTheirScope(t *testing.T) {
	node := func(id string) *engine.Node {
		return &engine.Node{ID: id, Type: "mqtt-broker", Disabled: id == "own", Config: map[string]any{"url": "tcp://" + id + ":1883"}}
	}
	one, two := engine.NewFlow("one", "One"), engine.NewFlow("two", "Two")
	one.Nodes = map[string]*engine.Node{"own": node("own"), "both": node("both")}
	two.Nodes = map[string]*engine.Node{"both": node("both")}
	data, err := json.Marshal(ExportAll([]*engine.Flow{one, two}, nil, []*engine.Node{node("shared")}, nil))
	require.NoError(t, err)
	result, err := Import(data)
	require.NoError(t, err)
	require.Len(t, result.Flows, 2)
	assert.Equal(t, []string{"own"}, sortedNodeIDsOf(result.Flows[0].Nodes))
	assert.True(t, result.Flows[0].Nodes["own"].Disabled)
	assert.Empty(t, result.Flows[1].Nodes)
	assert.Equal(t, []string{"both", "shared"}, sortedNodeIDsOf(result.Shared))
}

func TestImportGlobalConfigNode(t *testing.T) {
	result, err := Import([]byte(`[{"id":"g","type":"global-config","env":[{"name":"A","value":"1","type":"str"}]},{"id":"b","type":"mqtt-broker"}]`))
	require.NoError(t, err)
	assert.Empty(t, result.Flows)
	assert.Equal(t, []string{"b"}, sortedNodeIDsOf(result.Shared))
	assert.Len(t, result.Warnings, 1)
}
