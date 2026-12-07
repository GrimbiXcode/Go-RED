package jsonnode

import (
	"testing"

	"github.com/GrimbiXcode/Go-RED/internal/nodes/nodetest"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestNode_SetConfig(t *testing.T) {
	n := &Node{}
	require.NoError(t, n.SetConfig(map[string]interface{}{"pretty": true}))
	assert.True(t, n.Pretty)
}

func TestNode_Receive_ParsesStringPayload(t *testing.T) {
	n := &Node{}
	output, err := nodetest.Single(t, nil, n, registry.Msg{"payload": `{"a":1,"b":"x"}`})
	require.NoError(t, err)
	parsed, ok := output["payload"].(map[string]interface{})
	require.True(t, ok)
	assert.Equal(t, float64(1), parsed["a"])
	assert.Equal(t, "x", parsed["b"])
}

func TestNode_Receive_InvalidJSONErrors(t *testing.T) {
	n := &Node{}
	output, err := nodetest.Single(t, nil, n, registry.Msg{"payload": "not json"})
	assert.Error(t, err)
	assert.Nil(t, output, "nothing is sent on error")
}

func TestNode_Receive_StringifiesObjectPayload(t *testing.T) {
	n := &Node{}
	output, err := nodetest.Single(t, nil, n, registry.Msg{"payload": map[string]interface{}{"a": float64(1)}})
	require.NoError(t, err)
	assert.Equal(t, `{"a":1}`, output["payload"])
}

func TestNode_Receive_PrettyStringify(t *testing.T) {
	n := &Node{Pretty: true}
	output, err := nodetest.Single(t, nil, n, registry.Msg{"payload": map[string]interface{}{"a": float64(1)}})
	require.NoError(t, err)
	assert.Equal(t, "{\n  \"a\": 1\n}", output["payload"])
}

func TestNode_Receive_RoundTrip(t *testing.T) {
	n := &Node{}
	original := map[string]interface{}{"a": float64(1), "b": []interface{}{"x", "y"}, "c": true}

	stringified, err := nodetest.Single(t, nil, n, registry.Msg{"payload": original})
	require.NoError(t, err)

	parsed, err := nodetest.Single(t, nil, n, registry.Msg{"payload": stringified["payload"]})
	require.NoError(t, err)

	assert.Equal(t, original, parsed["payload"])
}
