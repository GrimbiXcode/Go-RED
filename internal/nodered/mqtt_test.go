package nodered

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/GrimbiXcode/Go-RED/internal/engine"
)

func TestMQTTBrokerBothWays(t *testing.T) {
	config := map[string]any{
		"url": "tcp://broker:1883", "clientId": "line1", "protocolVersion": "5", "cleanSession": false, "sessionExpirySec": 3600.0,
		"birthTopic": "state", "birthPayload": "on", "birthQos": 1.0, "birthRetain": true,
		"willTopic": "state", "willPayload": "lost", "willQos": 2.0, "willRetain": false,
	}
	flow := &engine.Flow{ID: "t", Name: "T", Nodes: map[string]*engine.Node{"i": {ID: "i", Type: "mqtt in", Config: map[string]any{"broker": "b", "topic": "a"}}}}
	data, err := json.Marshal(Export(flow, nil, []*engine.Node{{ID: "b", Type: "mqtt-broker", Config: config}}))
	require.NoError(t, err)
	assert.Contains(t, string(data), `"willRetain":"false"`)
	result, err := Import(data)
	require.NoError(t, err)
	assert.Empty(t, result.Warnings)
	got := result.Shared["b"].Config
	for name, want := range config {
		assert.Equal(t, want, got[name], name)
	}
	assert.NotContains(t, got, "closeTopic")
}

func TestMQTT_WarnsOfWhatIsMissing(t *testing.T) {
	result, err := Import([]byte(`[{"id":"t","type":"tab"},
 {"id":"b","type":"mqtt-broker","broker":"h","port":"1883","protocolVersion":"4","autoConnect":false,"sessionExpiry":"5"},
 {"id":"i","type":"mqtt in","z":"t","broker":"b","topic":"","inputs":1,"nl":true},
 {"id":"o","type":"mqtt out","z":"t","broker":"b","topic":"x","respTopic":"r"}]`))
	require.NoError(t, err)
	assert.Len(t, result.Warnings, 4)
	assert.Equal(t, "3.1.1", result.Shared["b"].Config["protocolVersion"])
}
