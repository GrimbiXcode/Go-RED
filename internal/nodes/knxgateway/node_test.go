package knxgateway

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/GrimbiXcode/Go-RED/internal/knx"
	"github.com/GrimbiXcode/Go-RED/internal/knx/knxtest"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/nodetest"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

const export = `<GroupAddress-Export><GroupAddress Name="light" Address="0/0/1" DPTs="DPST-1-1"/><GroupAddress Name="light" Address="0/0/2" DPTs="DPST-1-1"/><GroupAddress Name="heating" Address="0/0/3" DPTs="DPST-5-1"/></GroupAddress-Export>`

func TestConfig(t *testing.T) {
	values := func(fields ...any) map[string]any { return map[string]any{"host": "a", "values": fields} }
	for name, config := range map[string]map[string]any{
		"no host":        {},
		"way":            {"host": "a", "way": "x"},
		"port":           {"host": "a", "port": 0.0},
		"source":         {"way": "routing", "source": "x"},
		"no multicast":   {"way": "routing", "multicast": " "},
		"writes":         {"host": "a", "writes": "x"},
		"value":          values("x"),
		"value: address": values(map[string]any{"name": "a"}),
		"value: type":    values(map[string]any{"address": "1/1/1", "type": "x"}),
		"value: name":    values(map[string]any{"address": "1/1/1", "name": "a"}, map[string]any{"address": "1/1/2", "name": "a"}),
		"value: twice":   values(map[string]any{"address": "1/1/1", "name": "a"}, map[string]any{"address": "1/1/1", "name": "b"}),
		"ets":            {"host": "a", "ets": "x"},
	} {
		assert.Error(t, (&Node{}).SetConfig(config), name)
	}
	n := &Node{}
	require.NoError(t, n.SetConfig(map[string]any{"way": "routing", "host": "ignored"}))
	assert.Equal(t, knx.Settings{Way: "routing", Address: "224.0.23.12:3671", Source: 0xfffa}, n.settings)
	_, err := n.Tags(nil)
	assert.Error(t, err)
}

func TestValuesAndETS(t *testing.T) {
	n := &Node{}
	require.NoError(t, n.SetConfig(map[string]any{"host": "a", "ets": export, "values": []any{
		map[string]any{"name": "heating", "address": "0/0/9", "type": "9.001", "unit": "Grad"},
		map[string]any{"address": "0/0/2"},
	}}))
	tags, err := n.Tags(nil)
	require.NoError(t, err)
	assert.Equal(t, []knx.Tag{
		{Name: "heating", Group: 9, Type: knx.Type{Main: 9, Sub: 1}, Unit: "Grad"}, {Name: "0/0/2", Group: 2},
		{Name: "light (0/0/1)", Group: 1, Type: knx.Type{Main: 1, Sub: 1}}, {Name: "heating (0/0/3)", Group: 3, Type: knx.Type{Main: 5, Sub: 1}, Unit: "%"},
	}, tags)
	_, err = n.Tags([]string{"nix"})
	assert.Error(t, err)
	assert.ErrorIs(t, n.MayWrite(), ErrReadOnly)
}

func TestSharing(t *testing.T) {
	g := knxtest.New(t)
	open := func(way string) *Node {
		n := &Node{}
		require.NoError(t, n.SetConfig(map[string]any{"way": way, "host": "127.0.0.1", "port": float64(g.Port())}))
		require.NoError(t, n.Open(nil))
		t.Cleanup(func() { _ = n.Close() })
		return n
	}
	a, b := open("udp"), open("udp")
	assert.Same(t, a.client, b.client, "a gateway has only a few connections")
	require.NoError(t, a.Client().Send(t.Context(), knx.Event{Group: 1, Kind: knx.Read}))
	require.NoError(t, a.Close())
	require.NoError(t, a.Close())
	assert.True(t, g.Connected())
	ctx := nodetest.Context(nodetest.Nodes(map[string]registry.Node{"b": b}))
	found, _, err := Find(ctx, "b")
	require.NoError(t, err)
	assert.Equal(t, g.Addr(), found.Target())
	_, _, err = Find(ctx, "x")
	assert.Error(t, err)
	require.NoError(t, b.Close())
	assert.False(t, g.Connected())
	assert.Empty(t, clients)
}
