package opcuaread

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/GrimbiXcode/Go-RED/internal/nodes/nodetest"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/opcuaendpoint/endpointtest"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

func node(t *testing.T, config map[string]any) *Node {
	n := &Node{}
	config["endpoint"] = "plc"
	require.NoError(t, n.SetConfig(config))
	return n
}

func TestReadForAMessage(t *testing.T) {
	f := endpointtest.New(t, nil)
	msg, err := nodetest.Single(t, f.Context(), node(t, map[string]any{}), registry.Msg{"payload": "go", "keep": 1.0})
	require.NoError(t, err)
	assert.Equal(t, map[string]any{"speed": 1.5, "count": 7.0}, msg["payload"])
	assert.Equal(t, map[string]any{"speed": "m/s"}, msg["units"])
	assert.Equal(t, 1.0, msg["keep"])
	assert.NotContains(t, msg, "quality")
	assert.Equal(t, []string{"green 2 values"}, f.Statuses())

	rec, err := nodetest.Run(f.Context(), node(t, map[string]any{"output": "each", "names": []any{"speed"}}), registry.Msg{})
	require.NoError(t, err)
	require.Equal(t, 1, rec.Len())
	one := rec.Last()
	assert.Equal(t, []any{"speed", 1.5, "m/s", "good"}, []any{one["topic"], one["payload"], one["unit"], one["quality"]})
	assert.InDelta(t, time.Now().UnixMilli(), one["timestamp"], 60000)

	byID := node(t, map[string]any{"what": "node", "nodeId": endpointtest.ID("Text")})
	msg, err = nodetest.Single(t, f.Context(), byID, registry.Msg{})
	require.NoError(t, err)
	assert.Equal(t, "hello", msg["payload"])
	msg, err = nodetest.Single(t, f.Context(), byID, registry.Msg{"nodeId": []any{endpointtest.ID("On"), endpointtest.ID("Count")}})
	require.NoError(t, err)
	assert.Equal(t, []any{true, 7.0}, msg["payload"])

	// Bad values.
	bad := map[string]any{"what": "node", "nodeId": endpointtest.ID("Fault")}
	_, err = nodetest.Single(t, f.Context(), node(t, bad), registry.Msg{})
	assert.ErrorContains(t, err, "BadSensorFailure")
	bad["bad"] = "null"
	msg, err = nodetest.Single(t, f.Context(), node(t, bad), registry.Msg{})
	require.NoError(t, err)
	assert.Equal(t, []any{nil, "bad", "BadSensorFailure"}, []any{msg["payload"], msg["quality"], msg["status"]})

	_, err = nodetest.Single(t, f.Context(), node(t, map[string]any{"names": []any{"nobody"}}), registry.Msg{})
	assert.EqualError(t, err, `opcua read: the OPC UA endpoint has no value "nobody"`)
	_, err = nodetest.Single(t, f.Context(), node(t, map[string]any{"what": "node"}), registry.Msg{"nodeId": "Speed"})
	assert.ErrorContains(t, err, "is no node ID")
}

func TestReadAtAnInterval(t *testing.T) {
	f := endpointtest.New(t, nil)
	rec := &nodetest.Recorder{}
	n := node(t, map[string]any{"intervalMs": 20.0, "changes": true, "output": "each"})
	stop := nodetest.Start(t, n, f.RT, rec)
	rec.WaitFor(t, 2, 5*time.Second)
	f.Set("Speed", float32(2))
	rec.WaitFor(t, 3, 5*time.Second)
	assert.Equal(t, 2.0, rec.Last()["payload"])

	// One error for an outage, however long it takes.
	f.Stop()
	require.Eventually(t, func() bool { return len(f.Errors()) > 0 }, 10*time.Second, 5*time.Millisecond)
	time.Sleep(100 * time.Millisecond)
	assert.Len(t, f.Errors(), 1)
	assert.Contains(t, f.Errors()[0], "not connected")
	stop()
}

func TestConfig(t *testing.T) {
	for text, config := range map[string]map[string]any{
		"endpoint is required": {}, "unknown choice": {"endpoint": "p", "what": "x"}, "unknown output": {"endpoint": "p", "output": "x"},
		"at least": {"endpoint": "p", "intervalMs": 1.0}, "is no node ID": {"endpoint": "p", "what": "node", "nodeId": "x"}, "for bad values": {"endpoint": "p", "bad": "x"},
	} {
		assert.ErrorContains(t, (&Node{}).SetConfig(config), text)
	}
	require.NoError(t, (&Node{}).SetConfig(map[string]any{"endpoint": "p", "nodeId": "left from before"}), "not used")
}
