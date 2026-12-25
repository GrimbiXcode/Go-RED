package nodered

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const expressionFlow = `[
 {"id":"tab1","type":"tab","label":"Expressions"},
 {"id":"inj","type":"inject","z":"tab1","props":[
   {"p":"payload"},{"p":"topic","vt":"str"},
   {"p":"stamp","v":"iso","vt":"date"},
   {"p":"calc","v":"$flowContext('n') + 1","vt":"jsonata"},
   {"p":"cfg","v":"{\"a\":1}","vt":"json"},
   {"p":"raw","v":"[1,2]","vt":"bin"}],
  "repeat":"","crontab":"","once":false,"topic":"t","payload":"","payloadType":"date","x":1,"y":1,"wires":[["sw"]]},
 {"id":"sw","type":"switch","z":"tab1","property":"$count(payload.items)","propertyType":"jsonata",
  "rules":[{"t":"gt","v":"2","vt":"num"},{"t":"jsonata_exp","v":"topic = 't'","vt":"jsonata"}],"checkall":"true","outputs":2,"x":1,"y":1,"wires":[["ch"],["jn"]]},
 {"id":"ch","type":"change","z":"tab1","rules":[{"t":"set","p":"payload.items[0]","pt":"msg","to":"$sum(payload.items)","tot":"jsonata"}],"x":1,"y":1,"wires":[[]]},
 {"id":"jn","type":"join","z":"tab1","mode":"reduce","reduceRight":false,"reduceExp":"$A + payload","reduceInit":"0","reduceInitType":"num","reduceFixup":"$A / $N","x":1,"y":1,"wires":[["so"]]},
 {"id":"so","type":"sort","z":"tab1","order":"descending","as_num":false,"target":"","targetType":"seq","seqKey":"payload.price * payload.qty","seqKeyType":"jsonata","x":1,"y":1,"wires":[[]]}
]`

func TestImportExpressions(t *testing.T) {
	result, err := Import([]byte(expressionFlow))
	require.NoError(t, err)
	assert.Empty(t, result.Warnings)
	nodes := result.Flows[0].Nodes

	inj := nodes["inj"].Config
	assert.Equal(t, map[string]interface{}{"cfg": map[string]interface{}{"a": 1.0}}, inj["payload"])
	assert.Equal(t, "t", inj["topic"])
	assert.Equal(t, []interface{}{
		map[string]interface{}{"property": "payload", "value": map[string]interface{}{"type": "date", "value": ""}},
		map[string]interface{}{"property": "stamp", "value": map[string]interface{}{"type": "date", "value": "iso"}},
		map[string]interface{}{"property": "calc", "value": map[string]interface{}{"type": "jsonata", "value": "$flowContext('n') + 1"}},
		map[string]interface{}{"property": "raw", "value": map[string]interface{}{"type": "bin", "value": "[1,2]"}},
	}, inj["props"])

	sw := nodes["sw"].Config
	assert.Equal(t, map[string]interface{}{"type": "jsonata", "value": "$count(payload.items)"}, sw["property"])
	rules := sw["rules"].([]interface{})
	assert.Equal(t, "jsonata_exp", rules[1].(map[string]interface{})["operator"])

	ch := nodes["ch"].Config["rules"].([]interface{})[0].(map[string]interface{})
	assert.Equal(t, map[string]interface{}{"type": "jsonata", "value": "$sum(payload.items)"}, ch["value"])

	jn := nodes["jn"].Config
	assert.Equal(t, "reduce", jn["mode"])
	assert.Equal(t, "$A + payload", jn["reduceExp"])
	assert.Equal(t, map[string]interface{}{"type": "num", "value": "0"}, jn["reduceInit"])
	assert.Equal(t, "$A / $N", jn["reduceFixup"])

	so := nodes["so"].Config
	assert.Equal(t, map[string]interface{}{"type": "jsonata", "value": "payload.price * payload.qty"}, so["property"])
	assert.Equal(t, true, so["descending"])
}

func TestExpressionsRoundTrip(t *testing.T) {
	first, err := Import([]byte(expressionFlow))
	require.NoError(t, err)
	exported := Export(first.Flows[0], nil, nil)

	byID := map[string]Raw{}
	for _, raw := range exported {
		byID[str(raw["id"])] = raw
	}
	inj := byID["inj"]
	assert.Equal(t, "date", inj["payloadType"])
	assert.Equal(t, "t", inj["topic"])
	assert.Equal(t, "jsonata", byID["sw"]["propertyType"])
	assert.Equal(t, "$count(payload.items)", byID["sw"]["property"])
	assert.Equal(t, "reduce", byID["jn"]["mode"])
	assert.Equal(t, "jsonata", byID["so"]["seqKeyType"])

	// Importing the export gives the same configuration again.
	data, err := json.Marshal(exported)
	require.NoError(t, err)
	second, err := Import(data)
	require.NoError(t, err)
	assert.Empty(t, second.Warnings)
	for id, node := range first.Flows[0].Nodes {
		assert.Equal(t, node.Config, second.Flows[0].Nodes[id].Config, id)
	}
}

func TestLegacyInjectWithoutProps(t *testing.T) {
	result, err := Import([]byte(`[{"id":"i","type":"inject","z":"t","payload":"{\"a\":[1]}","payloadType":"json","topic":"x","x":1,"y":1,"wires":[[]]}]`))
	require.NoError(t, err)
	cfg := result.Flows[0].Nodes["i"].Config
	assert.Equal(t, map[string]interface{}{"payload": map[string]interface{}{"a": []interface{}{1.0}}}, cfg["payload"])
	assert.Equal(t, "x", cfg["topic"])
	assert.NotContains(t, cfg, "props")
}

func TestChangeWithTypedSearchWarns(t *testing.T) {
	result, err := Import([]byte(`[{"id":"c","type":"change","z":"t","rules":[{"t":"change","p":"payload","pt":"msg","from":"x","fromt":"msg","to":"y","tot":"flow"}],"x":1,"y":1,"wires":[[]]}]`))
	require.NoError(t, err)
	require.Len(t, result.Warnings, 2)
	assert.Contains(t, result.Warnings[0], "searching for a msg value")
}

// The nodes read \n in a setting as a line break themselves; the import and
// the export must not do it a second time or change what comes back.
func TestSplitSeparatorRoundTrip(t *testing.T) {
	const flows = `[{"id":"t","type":"tab"},{"id":"s","type":"split","z":"t","splt":"\\n","spltType":"str","x":1,"y":1,"wires":[[]]},{"id":"c","type":"csv","z":"t","sep":"\\t","x":1,"y":1,"wires":[[]]}]`
	result, err := Import([]byte(flows))
	require.NoError(t, err)
	flow := result.Flows[0]
	assert.Equal(t, "\n", flow.Nodes["s"].Config["separator"])
	assert.Equal(t, `\t`, flow.Nodes["c"].Config["delimiter"])
	for _, raw := range Export(flow, nil, nil) {
		switch raw["id"] {
		case "s":
			assert.Equal(t, `\n`, raw["splt"])
		case "c":
			assert.Equal(t, `\t`, raw["sep"])
		}
	}
}

func TestSplitAtBytes(t *testing.T) {
	for _, c := range []struct{ kind, at, want, warning string }{
		{"bin", "[13,10]", "\r\n", ""},
		{"bin", "[255]", "\n", "bytes that are no text"},
		{"len", "4", "", "fixed length"},
	} {
		result, err := Import([]byte(`[{"id":"t","type":"tab"},{"id":"s","type":"split","z":"t","splt":"` + c.at + `","spltType":"` + c.kind + `"}]`))
		require.NoError(t, err)
		got, _ := result.Flows[0].Nodes["s"].Config["separator"].(string)
		assert.Equal(t, c.want, got)
		assert.Contains(t, strings.Join(result.Warnings, "\n"), c.warning)
	}
}
