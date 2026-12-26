package opcuasubscribe

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/GrimbiXcode/Go-RED/internal/nodes/nodetest"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/opcuaendpoint/endpointtest"
)

// Neither a server that does not answer nor a flow that is full may hold up
// the end of the node; nodetest.Start checks the time.
func TestCancellation(t *testing.T) {
	config := map[string]any{"endpoint": "plc", "intervalMs": 20.0}
	n := &Node{}
	require.NoError(t, n.SetConfig(config))
	stop := nodetest.Start(t, n, endpointtest.Silent(t).RT, &nodetest.Recorder{})
	time.Sleep(20 * time.Millisecond)
	stop()

	f := endpointtest.New(t, nil)
	full := nodetest.NewFullFlow()
	stop = nodetest.Start(t, n, f.RT, full)
	require.Eventually(t, func() bool { return len(f.Statuses()) > 0 }, 5*time.Second, 5*time.Millisecond)
	stop()
}
