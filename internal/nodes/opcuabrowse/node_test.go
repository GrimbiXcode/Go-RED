package opcuabrowse

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/GrimbiXcode/Go-RED/internal/nodes/nodetest"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/opcuaendpoint/endpointtest"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

func TestBrowse(t *testing.T) {
	f := endpointtest.New(t, nil)
	browse := func(config map[string]any, msg registry.Msg) (map[string]map[string]any, error) {
		n := &Node{}
		config["endpoint"] = "plc"
		require.NoError(t, n.SetConfig(config))
		msg, err := nodetest.Single(t, f.Context(), n, msg)
		if err != nil {
			return nil, err
		}
		byPath := map[string]map[string]any{}
		for _, item := range msg["payload"].([]any) {
			byPath[item.(map[string]any)["path"].(string)] = item.(map[string]any)
		}
		return byPath, nil
	}
	top, err := browse(map[string]any{}, registry.Msg{})
	require.NoError(t, err)
	assert.Equal(t, map[string]any{"nodeId": endpointtest.ID("Line"), "name": "Line", "path": "Line", "class": "object"}, top["Line"])
	assert.NotContains(t, top, "Line/Speed")

	two, err := browse(map[string]any{"levels": 2.0, "variables": true}, registry.Msg{})
	require.NoError(t, err)
	assert.Equal(t, map[string]any{"nodeId": endpointtest.ID("Speed"), "name": "Speed", "path": "Line/Speed", "class": "variable", "type": "Float", "writable": true}, two["Line/Speed"])
	assert.NotContains(t, two, "Line")
	assert.NotContains(t, two, "Line/Add")

	line, err := browse(map[string]any{}, registry.Msg{"nodeId": endpointtest.ID("Line")})
	require.NoError(t, err)
	assert.Contains(t, line, "Add")
	_, err = browse(map[string]any{}, registry.Msg{"nodeId": 5.0})
	assert.ErrorContains(t, err, "msg.nodeId")
	_, err = browse(map[string]any{"nodeId": endpointtest.ID("Nobody")}, registry.Msg{})
	assert.ErrorContains(t, err, "BadNodeIdUnknown")
	assert.Error(t, (&Node{}).SetConfig(map[string]any{"endpoint": "p", "levels": 0.0}))
}
