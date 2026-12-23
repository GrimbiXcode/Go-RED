package nodered

import (
	"encoding/json"
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestTLSOfConnections_BothWays(t *testing.T) {
	result, err := Import([]byte(`[
 {"id":"t","type":"tab","label":"T"},
 {"id":"p12","type":"tls-config","certType":"pfx","p12":"/certs/a.p12","cert":"","key":"","ca":"","credentials":{"passphrase":"pp"}},
 {"id":"env","type":"tls-config","certType":"env","certEnv":"CERT","keyEnv":"${KEY}","caEnv":"CA"},
 {"id":"up","type":"tls-config","certType":"pfx","p12":"","p12name":"a.p12"},
 {"id":"b","type":"mqtt-broker","broker":"broker.example","port":"8883","usetls":true,"tls":"p12"},
 {"id":"b2","type":"mqtt-broker","broker":"broker.example","port":"1883","usetls":false,"tls":"p12"},
 {"id":"ws","type":"websocket-client","path":"wss://x/y","tls":"env"},
 {"id":"m","type":"mqtt in","z":"t","topic":"a","broker":"b","wires":[[]]},
 {"id":"m2","type":"mqtt in","z":"t","topic":"a","broker":"b2","wires":[[]]},
 {"id":"w","type":"websocket in","z":"t","server":"","client":"ws","wires":[[]]},
 {"id":"i","type":"tcp in","z":"t","server":"server","port":"9000","datatype":"utf8","tls":"up","wires":[[]]},
 {"id":"o","type":"tcp out","z":"t","host":"h","port":"9001","beserver":"client","tls":"env","wires":[]},
 {"id":"r","type":"tcp request","z":"t","server":"h","port":"9002","out":"time","tls":"env","wires":[[]]}
]`))
	require.NoError(t, err)
	assert.Contains(t, strings.Join(result.Warnings, "\n"), "uploaded PKCS#12")
	nodes := maps.Clone(result.Flows[0].Nodes)
	maps.Copy(nodes, result.Shared)
	for _, id := range []string{"p12", "env", "up"} {
		assert.Contains(t, nodes, id, "a config node of all flows")
	}
	assert.Equal(t, "p12", nodes["p12"].Config["certType"])
	assert.Equal(t, "/certs/a.p12", nodes["p12"].Config["p12"])
	assert.Equal(t, "pp", nodes["p12"].Config["passphrase"])
	assert.Equal(t, []any{"env", "CERT", "KEY", "CA"}, []any{nodes["env"].Config["certType"], nodes["env"].Config["cert"], nodes["env"].Config["key"], nodes["env"].Config["ca"]})
	assert.Equal(t, "mqtts://broker.example:8883", nodes["b"].Config["url"])
	assert.Equal(t, "p12", nodes["b"].Config["tls"])
	assert.Equal(t, "tcp://broker.example:1883", nodes["b2"].Config["url"])
	assert.Nil(t, nodes["b2"].Config["tls"])

	nodes["i"].Config["clientCerts"] = "required"
	raw, err := json.Marshal(Export(result.Flows[0], nil, slices.Collect(maps.Values(result.Shared))))
	require.NoError(t, err)
	var out []map[string]any
	require.NoError(t, json.Unmarshal(raw, &out))
	byID := map[string]map[string]any{}
	for _, n := range out {
		byID[n["id"].(string)] = n
	}
	assert.Equal(t, "pfx", byID["p12"]["certType"])
	assert.Equal(t, "/certs/a.p12", byID["p12"]["p12"])
	assert.Equal(t, []any{"env", "CERT", "KEY", "CA"}, []any{byID["env"]["certType"], byID["env"]["certEnv"], byID["env"]["keyEnv"], byID["env"]["caEnv"]})
	assert.Equal(t, true, byID["b"]["usetls"])
	assert.Equal(t, "broker.example", byID["b"]["broker"])
	for id, tls := range map[string]string{"b": "p12", "ws": "env", "i": "up", "o": "env", "r": "env"} {
		assert.Equal(t, tls, byID[id]["tls"], id)
	}
	again, err := Import(raw)
	require.NoError(t, err)
	assert.Equal(t, "required", again.Flows[0].Nodes["i"].Config["clientCerts"])
}
