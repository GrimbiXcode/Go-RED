package remotelinkcall

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/GrimbiXcode/Go-RED/internal/nodes/mqttbroker"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/nodetest"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

// silent is a broker over which no answer comes.
type silent struct{ ended chan struct{} }

func (b *silent) SetConfig(map[string]any) error { return nil }
func (b *silent) Refused() error                 { return nil }
func (b *silent) Publish(_ context.Context, _ mqttbroker.Publication, sent func()) error {
	sent()
	return nil
}
func (b *silent) Subscribe(s mqttbroker.Subscription) func() {
	s.Connected(true)
	return func() { close(b.ended) }
}

// A stop ends the wait for an answer and the subscription.
func TestNode_CancelEndsTheCall(t *testing.T) {
	b := &silent{ended: make(chan struct{})}
	n := &Node{}
	require.NoError(t, n.SetConfig(map[string]any{"broker": "b", "link": "l", "server": map[string]any{"type": "str", "value": "s"}, "timeout": 3600.0}))
	require.NoError(t, n.Open(nil))
	ctx, cancel := context.WithCancel(registry.WithRuntime(t.Context(), nodetest.Nodes(map[string]registry.Node{"b": b})))
	started, called := make(chan error, 1), make(chan error, 1)
	go func() { started <- n.Start(ctx, nil) }()
	go func() { called <- n.Receive(ctx, registry.Msg{}, nil) }()
	require.Eventually(t, func() bool { n.mu.Lock(); defer n.mu.Unlock(); return len(n.waiting) == 1 }, time.Second, time.Millisecond)
	cancel()
	for _, end := range []chan error{started, called} {
		select {
		case err := <-end:
			if end == called {
				assert.ErrorIs(t, err, context.Canceled)
			} else {
				assert.NoError(t, err)
			}
		case <-time.After(time.Second):
			t.Fatal("the node did not stop")
		}
	}
	<-b.ended
	assert.Empty(t, n.waiting)
}
