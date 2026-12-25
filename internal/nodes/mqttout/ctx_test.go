package mqttout

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/GrimbiXcode/Go-RED/internal/nodes/nodetest"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A publish that the broker never acknowledges must not hold Receive for
// long once the per-message context is cancelled:
// Receive returns promptly with an error wrapping context.Canceled.
func TestNode_Receive_CancelledContext_DoesNotWaitForPublish(t *testing.T) {
	ctx, cancel := context.WithCancel(runtimeWithBroker(&fakeBroker{wait: true}))
	defer cancel()

	go func() {
		time.Sleep(30 * time.Millisecond)
		cancel()
	}()

	n := &Node{Broker: "b1", Topic: "t"}
	start := time.Now()
	_, err := nodetest.Single(t, ctx, n, registry.Msg{"payload": "x"})
	elapsed := time.Since(start)

	require.Error(t, err)
	assert.True(t, errors.Is(err, context.Canceled), "error should wrap context.Canceled, got: %v", err)
	assert.Less(t, elapsed, time.Second)
}
