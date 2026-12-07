package yamlnode

import (
	"testing"

	"github.com/GrimbiXcode/Go-RED/internal/nodes/nodetest"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestNode_SetConfig(t *testing.T) {
	n := &Node{}
	require.NoError(t, n.SetConfig(map[string]interface{}{}))
}

func TestNode_Receive_ParsesStringPayload(t *testing.T) {
	n := &Node{}
	output, err := nodetest.Single(t, nil, n, registry.Msg{"payload": "a: 1\nb: x\n"})
	require.NoError(t, err)
	parsed, ok := output["payload"].(map[string]interface{})
	require.True(t, ok)
	assert.Equal(t, 1, parsed["a"])
	assert.Equal(t, "x", parsed["b"])
}

func TestNode_Receive_ParsesNestedMapping(t *testing.T) {
	n := &Node{}
	output, err := nodetest.Single(t, nil, n, registry.Msg{"payload": "a:\n  b: 1\n  c: 2\n"})
	require.NoError(t, err)
	parsed, ok := output["payload"].(map[string]interface{})
	require.True(t, ok)
	nested, ok := parsed["a"].(map[string]interface{})
	require.True(t, ok, "nested mapping should be map[string]interface{}, not map[interface{}]interface{}")
	assert.Equal(t, 1, nested["b"])
}

func TestNode_Receive_InvalidYAMLErrors(t *testing.T) {
	n := &Node{}
	output, err := nodetest.Single(t, nil, n, registry.Msg{"payload": "a: [1, 2\n"})
	assert.Error(t, err)
	assert.Nil(t, output, "nothing is sent on error")
}

func TestNode_Receive_StringifiesObjectPayload(t *testing.T) {
	n := &Node{}
	output, err := nodetest.Single(t, nil, n, registry.Msg{"payload": map[string]interface{}{"a": 1}})
	require.NoError(t, err)
	str, ok := output["payload"].(string)
	require.True(t, ok)
	assert.Contains(t, str, "a: 1")
}

func TestNode_Receive_RoundTrip(t *testing.T) {
	n := &Node{}
	original := map[string]interface{}{"a": 1, "b": []interface{}{"x", "y"}, "c": true}

	stringified, err := nodetest.Single(t, nil, n, registry.Msg{"payload": original})
	require.NoError(t, err)

	parsed, err := nodetest.Single(t, nil, n, registry.Msg{"payload": stringified["payload"]})
	require.NoError(t, err)

	assert.Equal(t, original, parsed["payload"])
}
