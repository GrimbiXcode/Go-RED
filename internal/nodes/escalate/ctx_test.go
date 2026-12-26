package escalate

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/GrimbiXcode/Go-RED/internal/nodes/nodetest"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

// A flow that stops while it has no room for the message: Start returns, and
// the steps have their turn again after the restart.
func TestAStepThatWasNotSentComesAgain(t *testing.T) {
	store := registry.NewMemoryContext()
	config := steps(object{}, object{})
	n := &Node{}
	require.NoError(t, n.SetConfig(config))
	rt := nodetest.Runtime(&nodetest.Recorder{}, registry.RuntimeOptions{NodeContext: store})
	require.NoError(t, n.Open(rt))
	ctx, cancel := context.WithCancel(registry.WithRuntime(context.Background(), rt))
	full := nodetest.NewFullFlow()
	done := make(chan error, 1)
	go func() { done <- n.Start(ctx, full) }()
	require.NoError(t, n.Receive(ctx, registry.Msg{"topic": "a", "payload": "x"}, full))
	require.Eventually(t, func() bool {
		n.mu.Lock()
		defer n.mu.Unlock()
		return len(n.open["a"].Done) == 2
	}, time.Second, time.Millisecond)
	cancel()
	select {
	case err := <-done:
		require.NoError(t, err)
	case <-time.After(time.Second):
		t.Fatal("Start did not return")
	}

	b := newBench(t, config, store, 0)
	b.time = time.Now()
	assert.Empty(t, b.n.open["a"].Done)
	assert.Empty(t, b.n.open["a"].Told)
}
