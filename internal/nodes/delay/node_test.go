package delay

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/GrimbiXcode/Go-RED/internal/nodes/nodetest"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestNode_ConfigRoundTrip(t *testing.T) {
	n := &Node{}
	require.NoError(t, n.SetConfig(map[string]interface{}{
		"mode": "rate", "rateLimit": float64(5), "rateIntervalMs": float64(2000), "dropIntermediate": true,
	}))
	assert.Equal(t, "rate", n.Mode)
	assert.Equal(t, 5, n.RateLimit)
	assert.Equal(t, int64(2000), n.RateIntervalMs)
	assert.True(t, n.DropIntermediate)
}

func TestNode_SetConfig_Defaults(t *testing.T) {
	n := &Node{}
	require.NoError(t, n.SetConfig(map[string]interface{}{}))
	assert.Equal(t, "delay", n.Mode)
	assert.Equal(t, int64(5000), n.DelayMs)
	assert.Equal(t, 1, n.RateLimit)
}

func TestNode_Validate(t *testing.T) {
	assert.Error(t, (&Node{Mode: "bogus"}).Validate())
	assert.Error(t, (&Node{DelayMs: -1}).Validate())
	assert.Error(t, (&Node{RateLimit: -1}).Validate())
	assert.NoError(t, (&Node{Mode: "delay", DelayMs: 100}).Validate())
}

// deferred returns a Receive context whose Defer completion records into
// the returned channel.
func deferred() (context.Context, chan error) {
	done := make(chan error, 16)
	ctx := registry.WithExecution(context.Background(), registry.Execution{Defer: func() func(error) {
		return func(err error) { done <- err }
	}})
	return ctx, done
}

func TestNode_DelayMode_SendsAfterTheDelayAndCompletes(t *testing.T) {
	n := &Node{Mode: "delay", DelayMs: 30}
	ctx, done := deferred()
	rec := &nodetest.Recorder{}

	start := time.Now()
	require.NoError(t, n.Receive(ctx, registry.Msg{"payload": 1.0}, rec))
	assert.Less(t, time.Since(start), 20*time.Millisecond, "Receive does not block for the delay")
	assert.Zero(t, rec.Len())
	assert.Equal(t, 1, n.Pending())

	sent := rec.WaitFor(t, 1, time.Second)
	assert.GreaterOrEqual(t, time.Since(start), 30*time.Millisecond)
	assert.Equal(t, registry.Msg{"payload": 1.0}, sent[0].Msg)
	assert.NoError(t, <-done)
	assert.Zero(t, n.Pending())
}

func TestNode_DelayMode_LongerThanAnyExecutionTimeout(t *testing.T) {
	// The old synchronous delay failed once the delay exceeded the engine's
	// per-execution timeout; the timer does not depend on ctx at all.
	n := &Node{Mode: "delay", DelayMs: 20}
	ctx, cancel := context.WithCancel(context.Background())
	rec := &nodetest.Recorder{}
	require.NoError(t, n.Receive(ctx, registry.Msg{"payload": 1.0}, rec))
	cancel()
	rec.WaitFor(t, 1, time.Second)
}

func TestNode_DelayMode_CloseDropsPending(t *testing.T) {
	n := &Node{Mode: "delay", DelayMs: 10_000}
	ctx, done := deferred()
	rec := &nodetest.Recorder{}
	require.NoError(t, n.Receive(ctx, registry.Msg{"payload": 1.0}, rec))

	require.NoError(t, n.Close())
	assert.True(t, errors.Is(<-done, errStopped))
	assert.Zero(t, n.Pending())
	assert.Zero(t, rec.Len())
	assert.ErrorIs(t, n.Receive(context.Background(), registry.Msg{}, rec), errStopped, "a closed node refuses messages")
}

func TestNode_RateMode_QueuesAndReleases(t *testing.T) {
	n := &Node{Mode: "rate", RateLimit: 1, RateIntervalMs: 10}
	rec := &nodetest.Recorder{}
	ctx, done := deferred()
	for i := 0; i < 3; i++ {
		require.NoError(t, n.Receive(ctx, registry.Msg{"payload": float64(i)}, rec))
	}
	assert.Equal(t, 3, n.Pending())

	startCtx, cancel := context.WithCancel(context.Background())
	stopped := make(chan struct{})
	go func() { _ = n.Start(startCtx, rec); close(stopped) }()

	sent := rec.WaitFor(t, 3, time.Second)
	for i := range sent {
		assert.Equal(t, float64(i), sent[i].Msg["payload"], "FIFO order")
		assert.NoError(t, <-done)
	}
	cancel()
	select {
	case <-stopped:
	case <-time.After(time.Second):
		t.Fatal("Start did not return after cancel")
	}
}

func TestNode_RateMode_DropIntermediate(t *testing.T) {
	n := &Node{Mode: "rate", RateLimit: 1, RateIntervalMs: 1000, DropIntermediate: true}
	ctx, done := deferred()
	rec := &nodetest.Recorder{}
	require.NoError(t, n.Receive(ctx, registry.Msg{"payload": "old"}, rec))
	require.NoError(t, n.Receive(ctx, registry.Msg{"payload": "new"}, rec))

	assert.Equal(t, 1, n.Pending())
	assert.NoError(t, <-done, "the replaced message is completed")
	next, ok := n.dequeue()
	require.True(t, ok)
	assert.Equal(t, "new", next.msg["payload"])
}

func TestNode_DelayMode_StartReturnsAtOnce(t *testing.T) {
	n := &Node{Mode: "delay"}
	assert.NoError(t, n.Start(context.Background(), &nodetest.Recorder{}))
}

func TestNode_ConcurrentReceiveIsSafe(t *testing.T) {
	n := &Node{Mode: "rate", RateLimit: 1, RateIntervalMs: 1000}
	rec := &nodetest.Recorder{}
	var wg sync.WaitGroup
	for i := 0; i < 50; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_ = n.Receive(context.Background(), registry.Msg{}, rec)
		}()
	}
	wg.Wait()
	assert.Equal(t, 50, n.Pending())
	require.NoError(t, n.Close())
	assert.Zero(t, n.Pending())
}
