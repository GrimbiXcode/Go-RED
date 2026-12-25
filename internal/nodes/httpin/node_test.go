package httpin

import (
	"context"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/GrimbiXcode/Go-RED/internal/nodes/httpserver"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestNode_Validate(t *testing.T) {
	assert.Error(t, (&Node{}).Validate())
	assert.Error(t, (&Node{Path: "no-leading-slash"}).Validate())
	assert.NoError(t, (&Node{Method: "GET", Path: "/ok"}).Validate())
}

func TestNode_ConfigRoundTrip(t *testing.T) {
	n := &Node{}
	require.NoError(t, n.SetConfig(map[string]interface{}{"method": "post", "path": "/api/x", "responseTimeoutMs": float64(5000)}))
	assert.Equal(t, "POST", n.Method)
	assert.Equal(t, "/api/x", n.Path)
	assert.Equal(t, int64(5000), n.ResponseTimeoutMs)
}

// outputFunc adapts a function to registry.Output.
type outputFunc func(port int, msg registry.Msg)

func (f outputFunc) Send(port int, msg registry.Msg) { f(port, msg) }

func TestMain(m *testing.M) {
	os.Setenv("GORED_HTTP_NODE_PORT", "0")
	_ = httpserver.SetPolicy(httpserver.Policy{AllowAnonymous: []string{"*"}})
	os.Exit(m.Run())
}

// testAddr returns httpserver.DefaultAddr() with a 0.0.0.0 bind address rewritten to
// 127.0.0.1, since 0.0.0.0 is a valid bind address but not always a valid
// client-connect destination.
func testAddr() string {
	return strings.Replace(httpserver.DefaultAddr(), "0.0.0.0", "127.0.0.1", 1)
}

func TestNode_Start_EndToEnd(t *testing.T) {
	n := &Node{Method: "POST", Path: "/api/echo/:name", ResponseTimeoutMs: 2000}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	var received map[string]interface{}
	done := make(chan struct{})
	go func() {
		_ = n.Start(ctx, outputFunc(func(_ int, payload registry.Msg) {
			received = payload
			close(done)
		}))
	}()

	require.Eventually(t, func() bool { return httpserver.DefaultAddr() != "" }, 2*time.Second, 5*time.Millisecond)
	// Route registration happens synchronously right after Start begins, on
	// its own goroutine - give it a moment to run before the client dials.
	time.Sleep(50 * time.Millisecond)

	// The POST blocks until this node's own handler completes the response
	// (via handle.Put below), so it must run concurrently with the code
	// that reads "done" and calls Put - not sequentially before it.
	type postResult struct {
		resp *http.Response
		err  error
	}
	resultCh := make(chan postResult, 1)
	go func() {
		resp, err := http.Post("http://"+testAddr()+"/api/echo/world", "application/json", strings.NewReader(`{"a":1}`))
		resultCh <- postResult{resp, err}
	}()

	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("Send was never called")
	}
	require.NotNil(t, received)
	payload, ok := received["payload"].(map[string]interface{})
	require.True(t, ok, "JSON content-type body should decode to a map")
	assert.Equal(t, float64(1), payload["a"])
	req := received["req"].(map[string]interface{})
	params := req["params"].(map[string]interface{})
	assert.Equal(t, "world", params["name"])

	handle := received[KeyResponseHandle].(*ResponseHandle)
	handle.Put(Reply{Status: http.StatusCreated, Header: http.Header{"X-Test": {"yes"}}, Body: []byte("created")})

	select {
	case result := <-resultCh:
		require.NoError(t, result.err)
		require.NoError(t, result.resp.Body.Close())
		assert.Equal(t, http.StatusCreated, result.resp.StatusCode)
	case <-time.After(2 * time.Second):
		t.Fatal("POST never completed after handle.Put")
	}
}

func TestNode_Start_TimesOutWithoutResponse(t *testing.T) {
	n := &Node{Method: "GET", Path: "/api/hang", ResponseTimeoutMs: 50}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	go func() {
		_ = n.Start(ctx, outputFunc(func(_ int, payload registry.Msg) {
			// deliberately never completes the response
		}))
	}()

	require.Eventually(t, func() bool { return httpserver.DefaultAddr() != "" }, 2*time.Second, 5*time.Millisecond)

	var resp *http.Response
	require.Eventually(t, func() bool {
		var err error
		resp, err = http.Get("http://" + testAddr() + "/api/hang")
		return err == nil
	}, 2*time.Second, 10*time.Millisecond)
	defer resp.Body.Close()

	assert.Equal(t, http.StatusGatewayTimeout, resp.StatusCode)
}
