package opcuasubscribe

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/GrimbiXcode/Go-RED/internal/nodes/nodetest"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/opcuaendpoint/endpointtest"
)

func TestSubscribe(t *testing.T) {
	f := endpointtest.New(t, nil)
	n := &Node{}
	require.NoError(t, n.SetConfig(map[string]any{"endpoint": "plc", "names": []any{"speed"}, "intervalMs": 20.0}))
	rec := &nodetest.Recorder{}
	stop := nodetest.Start(t, n, f.RT, rec)
	rec.WaitFor(t, 1, 5*time.Second)
	assert.Equal(t, []any{"speed", 1.5, "m/s", "good"}, []any{rec.Last()["topic"], rec.Last()["payload"], rec.Last()["unit"], rec.Last()["quality"]})
	f.Set("Speed", float32(2))
	rec.WaitFor(t, 2, 5*time.Second)
	assert.Equal(t, 2.0, rec.Last()["payload"])

	// A bad value is one error, and the good one after it a message.
	f.Set("Speed", nil)
	require.Eventually(t, func() bool { return len(f.Errors()) == 1 }, 5*time.Second, 5*time.Millisecond)
	assert.Contains(t, f.Errors()[0], "opcua subscribe: speed: ")
	f.Set("Speed", float32(3))
	rec.WaitFor(t, 3, 5*time.Second)
	assert.Equal(t, 3.0, rec.Last()["payload"])
	assert.Contains(t, f.Statuses(), "green subscribed")
	stop()
}

func TestConfig(t *testing.T) {
	for text, config := range map[string]map[string]any{
		"endpoint is required": {}, "at least": {"endpoint": "p", "intervalMs": 1.0}, "1 to 10000 changes": {"endpoint": "p", "queue": 0.0},
		"not be negative": {"endpoint": "p", "deadband": -1.0}, "for bad values": {"endpoint": "p", "bad": "x"},
	} {
		assert.ErrorContains(t, (&Node{}).SetConfig(config), text)
	}
}
