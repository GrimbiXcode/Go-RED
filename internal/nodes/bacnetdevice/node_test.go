package bacnetdevice

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/GrimbiXcode/Go-RED/internal/bacnet"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/nodetest"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

func TestConfig(t *testing.T) {
	values := func(fields ...any) map[string]any { return map[string]any{"deviceId": 1.0, "values": fields} }
	for name, config := range map[string]map[string]any{
		"no number":       {},
		"number":          {"deviceId": 4194303.0},
		"by":              {"by": "x"},
		"no host":         {"by": "address"},
		"port":            {"by": "address", "host": "a", "port": 0.0},
		"network":         {"by": "router", "host": "a", "networkNumber": 0.0, "mac": "1"},
		"mac":             {"by": "router", "host": "a", "networkNumber": 1.0},
		"writes":          {"deviceId": 1.0, "writes": "x"},
		"value":           values("x"),
		"value: object":   values(map[string]any{"name": "a"}),
		"value: property": values(map[string]any{"object": "AI 1", "property": "x"}),
		"value: twice":    values(map[string]any{"object": "AI 1", "name": "a"}, map[string]any{"object": "AI 2", "name": "a"}),
	} {
		assert.Error(t, (&Node{}).SetConfig(config), name)
	}
	n := &Node{}
	require.NoError(t, n.SetConfig(map[string]any{"by": "router", "host": " a ", "networkNumber": 5.0, "mac": "12"}))
	assert.Equal(t, bacnet.Place{Address: "a:47808", Network: 5, MAC: "12"}, n.place)
	_, err := n.Tags(nil)
	assert.Error(t, err)
	require.NoError(t, n.SetConfig(values(map[string]any{"object": " AI 1 "}, map[string]any{"object": "AV 1", "name": "b", "property": "units"})))
	assert.Equal(t, bacnet.Place{ByID: true, ID: 1}, n.place)
	tags, err := n.Tags([]string{"b", "AI 1"})
	require.NoError(t, err)
	assert.Len(t, tags, 2)
	_, err = n.Tags([]string{"c"})
	assert.Error(t, err)
	assert.ErrorIs(t, n.Write(t.Context(), nil, 8), ErrReadOnly)
}

func TestFind(t *testing.T) {
	n := &Node{}
	require.NoError(t, n.SetConfig(map[string]any{"deviceId": 1.0}))
	require.NoError(t, n.Open(nil))
	defer n.Close()
	ctx := nodetest.Context(nodetest.Nodes(map[string]registry.Node{"d": n}))
	found, _, err := Find(ctx, "d")
	require.NoError(t, err)
	assert.Equal(t, "255.255.255.255:47808", found.Target())
	again, _, _ := Find(ctx, "d")
	assert.Same(t, found.Device(), again.Device())
	_, _, err = Find(ctx, "x")
	assert.Error(t, err)
}
