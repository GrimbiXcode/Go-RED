package delay

import (
	"context"
	"testing"
	"time"

	"github.com/GrimbiXcode/Go-RED/internal/nodes/nodetest"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// When the flow context ends, Start must return promptly without releasing
// anything; the engine then calls Close, which drops the queue, so an
// undeployed flow holds nothing.
func TestNode_Start_RateMode_ReturnsOnCancel(t *testing.T) {
	n := &Node{Mode: "rate", RateLimit: 1, RateIntervalMs: 60000} // effectively never releases
	rec := &nodetest.Recorder{}
	require.NoError(t, n.Receive(context.Background(), registry.Msg{"payload": "a"}, rec))
	require.NoError(t, n.Receive(context.Background(), registry.Msg{"payload": "b"}, rec))

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- n.Start(ctx, rec) }()

	cancel()
	select {
	case err := <-done:
		assert.NoError(t, err)
	case <-time.After(time.Second):
		t.Fatal("Start did not return within 1s of cancellation")
	}
	assert.Zero(t, rec.Len(), "nothing should have been released")

	require.NoError(t, n.Close())
	assert.Zero(t, n.Pending())
	require.NoError(t, n.Close(), "Close is idempotent")
}
