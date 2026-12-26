package opcuabrowse

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/GrimbiXcode/Go-RED/internal/nodes/nodetest"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/opcuaendpoint/endpointtest"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

// A server that does not answer must not hold up a flow that is stopped.
func TestCancellation(t *testing.T) {
	f := endpointtest.Silent(t)
	n := &Node{}
	require.NoError(t, n.SetConfig(map[string]any{"endpoint": "plc", "nodeId": endpointtest.ID("Line")}))
	ctx, cancel := context.WithTimeout(f.Context(), 50*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, err := nodetest.Run(ctx, n, registry.Msg{"payload": map[string]any{"speed": 1.0}})
	assert.ErrorIs(t, err, context.DeadlineExceeded)
	assert.Less(t, time.Since(start), 2*time.Second)
}
