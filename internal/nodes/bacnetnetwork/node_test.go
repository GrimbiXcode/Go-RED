package bacnetnetwork

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/GrimbiXcode/Go-RED/internal/bacnet"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/nodetest"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

func TestConfig(t *testing.T) {
	for _, bad := range []map[string]any{{"port": -1.0}, {"port": 70000.0}, {"timeoutMs": 0.0}, {"retries": -1.0}, {"retries": 11.0}} {
		assert.Error(t, (&Node{}).SetConfig(bad), "%v", bad)
	}
	n := &Node{}
	require.NoError(t, n.SetConfig(map[string]any{}))
	assert.Equal(t, defaults, n.settings, "an empty one is like none")
	require.NoError(t, n.SetConfig(map[string]any{"port": 0.0, "bbmd": " 10.0.0.1 ", "bbmdPort": 47809.0, "timeoutMs": 500.0, "retries": 0.0}))
	assert.Equal(t, bacnet.Settings{BBMD: "10.0.0.1:47809", Timeout: 500 * time.Millisecond}, n.settings)
}

func TestSharing(t *testing.T) {
	open := func(port float64) *Node {
		n := &Node{}
		require.NoError(t, n.SetConfig(map[string]any{"port": port}))
		require.NoError(t, n.Open(nil))
		t.Cleanup(func() { _ = n.Close() })
		return n
	}
	a, b, usual := open(47808), open(47809), Use{}
	usual.Open()
	assert.Same(t, a.client, usual.client, "one port can be open once only")
	assert.NotSame(t, a.client, b.client)
	_, broadcast, err := usual.Get(nil)
	require.NoError(t, err)
	assert.Equal(t, "255.255.255.255:47808", broadcast)
	require.NoError(t, a.Close())
	require.NoError(t, a.Close())
	assert.Len(t, clients, 2)
	usual.Close()
	usual.Close()
	assert.Len(t, clients, 1)

	rt := nodetest.Nodes(map[string]registry.Node{"b": b})
	client, broadcast, err := (&Use{ID: "b"}).Get(rt)
	require.NoError(t, err)
	assert.Same(t, b.client, client)
	assert.Equal(t, "255.255.255.255:47809", broadcast)
	_, _, err = (&Use{ID: "x"}).Get(rt)
	assert.Error(t, err)
}
