package mqttbroker

import (
	"context"
	"net"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestReady_BridgesAShortOutageAndThenFailsAtOnce(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	n, _ := open(t, "tcp://"+ln.Addr().String()) // nobody answers yet

	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	assert.ErrorIs(t, n.Ready(ctx), context.DeadlineExceeded, "still hoping")

	got := make(chan error, 1)
	go func() { got <- n.Ready(context.Background()) }()
	serve(t, ln)
	select {
	case err := <-got:
		assert.NoError(t, err)
	case <-time.After(5 * time.Second):
		t.Fatal("the connection was not noticed")
	}

	require.NoError(t, n.Close())
	n.mu.Lock()
	n.down = time.Now().Add(-maxOutage - time.Second)
	n.mu.Unlock()
	start := time.Now()
	assert.ErrorIs(t, n.Ready(context.Background()), ErrNotConnected)
	assert.Less(t, time.Since(start), time.Second)
}

func TestLost_CountsFromNow(t *testing.T) {
	n := &Node{}
	n.lost(nil, nil)
	assert.WithinDuration(t, time.Now(), n.down, time.Second)
	assert.ErrorIs(t, n.Ready(context.Background()), ErrNotConnected, "no client at all")
}
