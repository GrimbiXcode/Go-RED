package notifychannel

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A service that does not answer holds neither a flow that stops nor the
// channel itself.
func TestStopsWhileTheServiceIsSilent(t *testing.T) {
	never := make(chan struct{})
	s := newService(t, func(int, string, http.ResponseWriter) { <-never })
	t.Cleanup(func() { close(never) })
	patient := quick
	patient.request = time.Minute
	n := open(t, map[string]any{"url": s.URL}, patient)

	ctx, cancel := context.WithCancel(context.Background())
	first, err := n.Post(ctx, Message{Text: "sent", Time: time.Now()})
	require.NoError(t, err)
	require.Eventually(t, func() bool { return len(s.got()) == 1 }, time.Second, time.Millisecond)
	second, err := n.Post(context.Background(), Message{Text: "waits", Time: time.Now()})
	require.NoError(t, err)
	cancel()
	start := time.Now()
	assert.ErrorIs(t, first(), context.Canceled)
	require.NoError(t, n.Close())
	assert.ErrorIs(t, second(), errStopped)
	assert.Less(t, time.Since(start), time.Second)
	_, err = n.Post(context.Background(), Message{Text: "x"})
	assert.ErrorIs(t, err, errStopped)
}
