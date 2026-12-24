package nodered

import (
	"encoding/json"
	"maps"
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	_ "github.com/GrimbiXcode/Go-RED/internal/nodes/counter"
	_ "github.com/GrimbiXcode/Go-RED/internal/nodes/emailin"
	_ "github.com/GrimbiXcode/Go-RED/internal/nodes/emailout"
	_ "github.com/GrimbiXcode/Go-RED/internal/nodes/feedparse"
	_ "github.com/GrimbiXcode/Go-RED/internal/nodes/serialin"
	_ "github.com/GrimbiXcode/Go-RED/internal/nodes/serialout"
	_ "github.com/GrimbiXcode/Go-RED/internal/nodes/serialport"
	_ "github.com/GrimbiXcode/Go-RED/internal/nodes/serialrequest"
	_ "github.com/GrimbiXcode/Go-RED/internal/nodes/sqlitedb"
	_ "github.com/GrimbiXcode/Go-RED/internal/nodes/sqlitenode"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

const contribNodesFlow = `[
 {"id":"t","type":"tab","label":"T"},
 {"id":"q","type":"sqlite","z":"t","mydb":"db","sqlquery":"prepared","sql":"SELECT $a","name":"Q","wires":[["mail"]]},
 {"id":"db","type":"sqlitedb","db":"/tmp/x.db","mode":"RO","ext":true},
 {"id":"feed","type":"feedparse","z":"t","name":"F","url":"http://x/f","interval":"5","ignorefirst":true,"wires":[["mail"]]},
 {"id":"mail","type":"e-mail","z":"t","server":"smtp.x","port":"587","authtype":"BASIC","saslformat":true,"token":"t","secure":false,"tls":true,
  "name":"to@x.org","dname":"Notify","credentials":{"userid":"me","password":"pw"},"wires":[]},
 {"id":"in","type":"e-mail in","z":"t","name":"I","protocol":"IMAP","server":"imap.x","useSSL":true,"autotls":"never","port":"993","box":"INBOX",
  "disposition":"Delete","criteria":"ALL","repeat":"60","fetch":"trigger","inputs":1,"credentials":{"userid":"me","password":"pw"},"wires":[["q"]]},
 {"id":"si","type":"serial in","z":"t","name":"","serial":"sp","wires":[["so","sr"]]},
 {"id":"so","type":"serial out","z":"t","name":"","serial":"sp","wires":[]},
 {"id":"sr","type":"serial request","z":"t","name":"","serial":"sp","wires":[[]]},
 {"id":"sp","type":"serial-port","serialport":"/dev/ttyUSB0","serialbaud":"9600","databits":"8","parity":"none","stopbits":"1","waitfor":"",
  "dtr":"high","rts":"none","cts":"low","dsr":"none","newline":"\\n","bin":"false","out":"char","addchar":"","responsetimeout":"5000"}
]`

func TestContribNodesThatAreBuiltIn(t *testing.T) {
	result, err := Import([]byte(contribNodesFlow))
	require.NoError(t, err)
	assert.Len(t, result.Warnings, 2, "%v", result.Warnings) // ext, cts
	flow := result.Flows[0]
	require.Contains(t, result.Shared, "db")
	require.Contains(t, result.Shared, "sp")
	assert.Equal(t, "Notify", flow.Nodes["mail"].Name)
	mail := flow.Nodes["mail"].Config
	assert.Equal(t, "to@x.org", mail["to"])
	assert.Equal(t, 587.0, mail["port"])
	assert.Equal(t, false, mail["secure"])
	assert.Equal(t, "pw", mail["password"])
	assert.Equal(t, "input", flow.Nodes["in"].Config["checkOn"])
	assert.Equal(t, 60.0, flow.Nodes["in"].Config["repeat"])
	assert.Equal(t, 9600.0, result.Shared["sp"].Config["serialbaud"])
	assert.Equal(t, `\n`, result.Shared["sp"].Config["newline"])

	// The config of every node is one its schema accepts.
	for _, node := range flow.Nodes {
		meta, err := registry.GetGlobalRegistry().GetMetadata(node.Type)
		require.NoError(t, err)
		assert.Empty(t, meta.ConfigSchema.Validate(node.Config), node.Type)
	}

	data, err := json.Marshal(Export(flow, nil, slices.Collect(maps.Values(result.Shared))))
	require.NoError(t, err)
	assert.NotContains(t, string(data), "pw")
	var raws []map[string]any
	require.NoError(t, json.Unmarshal(data, &raws))
	byID := map[string]map[string]any{}
	for _, raw := range raws {
		byID[raw["id"].(string)] = raw
	}
	assert.Equal(t, "to@x.org", byID["mail"]["name"])
	assert.Equal(t, "Notify", byID["mail"]["dname"])
	assert.Equal(t, "587", byID["mail"]["port"])
	assert.Equal(t, map[string]any{"userid": "me"}, byID["mail"]["credentials"])
	assert.Equal(t, 1.0, byID["in"]["inputs"])
	assert.NotContains(t, byID["in"], "checkOn")
	assert.NotContains(t, byID["sp"], "z")
	assert.Equal(t, "9600", byID["sp"]["serialbaud"])

	again, err := Import(data)
	require.NoError(t, err)
	for id, node := range flow.Nodes {
		delete(node.Config, "password")
		assert.Equal(t, node.Config, again.Flows[0].Nodes[id].Config, id)
	}
}

// A package for Node-RED has a node "counter" too, which counts messages.
func TestSameNameForSomethingElse(t *testing.T) {
	flow := func(settings string) []byte {
		return []byte(`[{"id":"t","type":"tab","label":"T"},{"id":"c","type":"counter","z":"t","name":"Parts","x":100,"y":80,"wires":[[],[]]` + settings + `}]`)
	}
	result, err := Import(flow(`,"init":"0","step":"1","mode":"increment"`))
	require.NoError(t, err)
	require.Len(t, result.Warnings, 1)
	assert.Contains(t, result.Warnings[0], `"Parts": Go-RED has its own node type "counter"`)

	for _, own := range []string{"", `,"factor":0.001,"size":65536`} {
		result, err = Import(flow(own))
		require.NoError(t, err)
		assert.Empty(t, result.Warnings)
	}
}
