package httpresponse

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/GrimbiXcode/Go-RED/internal/registry"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A client that reads slowly does not keep a flow from stopping.
func TestNode_Receive_StopsWaitingForTheClient(t *testing.T) {
	n := configured(t, nil)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	entered, returned := make(chan struct{}), make(chan error, 1)
	address, _ := endpoint(t, 1000, func(_ context.Context, msg registry.Msg) {
		msg["payload"] = make([]byte, 50<<20)
		close(entered)
		returned <- n.Receive(ctx, msg, discard)
	})
	resp, err := http.Get(address) // never read
	require.NoError(t, err)
	defer resp.Body.Close()
	<-entered
	select {
	case <-returned:
		t.Fatal("did not wait for the client")
	case <-time.After(50 * time.Millisecond):
	}
	cancel()
	select {
	case err := <-returned:
		assert.NoError(t, err)
	case <-time.After(time.Second):
		t.Fatal("Receive did not return within 1s of cancellation")
	}
}
