package function

import (
	"context"
	"testing"
	"time"

	"github.com/GrimbiXcode/Go-RED/internal/nodes/nodetest"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A cancelled context interrupts code that never returns.
func TestCancellationInterruptsARunningLoop(t *testing.T) {
	h := newHarness(t, map[string]any{"code": "while (true) {}"})
	ctx, cancel := context.WithCancel(h.ctx)
	errc := make(chan error, 1)
	go func() { errc <- h.node.Receive(ctx, registry.Msg{}, h.rt) }()
	time.Sleep(20 * time.Millisecond)
	cancel()
	select {
	case err := <-errc:
		require.Error(t, err)
		assert.Contains(t, err.Error(), "cancelled")
	case <-time.After(time.Second):
		t.Fatal("Receive ignored the cancelled context")
	}
}

// A message waiting for the runtime gives up when its context ends.
func TestWaitingForTheRuntimeHonorsTheContext(t *testing.T) {
	h := newHarness(t, map[string]any{"code": "if (msg.block) { while (true) {} } return msg;"})
	blockCtx, stopBlock := context.WithCancel(h.ctx)
	defer stopBlock()
	go func() { _ = h.node.Receive(blockCtx, registry.Msg{"block": true}, h.rt) }()
	time.Sleep(20 * time.Millisecond)

	ctx, cancel := context.WithTimeout(h.ctx, 30*time.Millisecond)
	defer cancel()
	err := h.node.Receive(ctx, registry.Msg{}, h.rt)
	assert.ErrorIs(t, err, context.DeadlineExceeded)
}

// Close stops intervals: nothing is sent once the node closed.
func TestCloseStopsTimers(t *testing.T) {
	h := newHarness(t, map[string]any{"initialize": "setInterval(function () { node.send({payload: 1}); }, 2);", "code": "return msg;"})
	stop := nodetest.Start(t, h.node, h.rt, h.rt)
	h.rec.WaitFor(t, 2, time.Second)
	stop()
	require.NoError(t, h.node.Close())
	n := h.rec.Len()
	time.Sleep(20 * time.Millisecond)
	assert.Equal(t, n, h.rec.Len())
}

// Close interrupts a timer callback that never returns.
func TestCloseInterruptsAStuckTimer(t *testing.T) {
	h := newHarness(t, map[string]any{"initialize": "setTimeout(function () { while (true) {} }, 1);", "code": "return msg;"})
	stop := nodetest.Start(t, h.node, h.rt, h.rt)
	time.Sleep(20 * time.Millisecond)
	stop()
	closed := make(chan struct{})
	go func() { _ = h.node.Close(); close(closed) }()
	select {
	case <-closed:
	case <-time.After(time.Second):
		t.Fatal("Close waited for a stuck timer callback")
	}
}

// On Stop is bounded too.
func TestCloseBoundsOnStop(t *testing.T) {
	h := newHarness(t, map[string]any{"timeout": 0.05, "finalize": "while (true) {}", "code": "return msg;"})
	require.NoError(t, h.receive(registry.Msg{}))
	start := time.Now()
	require.NoError(t, h.node.Close())
	assert.Less(t, time.Since(start), time.Second)
}
