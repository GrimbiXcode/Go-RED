package idempotency

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/GrimbiXcode/Go-RED/internal/nodes/httpin"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/httpresponse"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/httpserver"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/nodetest"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

var paths atomic.Int64

func TestMain(m *testing.M) {
	os.Setenv("GORED_HTTP_NODE_PORT", "0")
	_ = httpserver.SetPolicy(httpserver.Policy{AllowAnonymous: []string{"*"}})
	os.Exit(m.Run())
}

type output func(int, registry.Msg)

func (f output) Send(port int, msg registry.Msg) { f(port, msg) }

// flow is http in, the node, some work and http response.
type flow struct {
	t       *testing.T
	node    *Node
	rt      *registry.NodeRuntime
	address string
	work    func(msg registry.Msg) // sets the answer
	done    atomic.Int64           // how often the work was done
	repeats atomic.Int64

	mu    sync.Mutex
	clock time.Time
}

func run(t *testing.T, store registry.ContextStore, config map[string]any, work func(registry.Msg)) *flow {
	t.Helper()
	f := &flow{t: t, work: work, clock: time.UnixMilli(1_000_000)}
	f.node = &Node{now: func() time.Time { f.mu.Lock(); defer f.mu.Unlock(); return f.clock }}
	require.NoError(t, f.node.SetConfig(config))
	respond := &httpresponse.Node{}
	f.rt = registry.NewNodeRuntime(registry.RuntimeOptions{NodeID: "i", NodeContext: store, Send: func(port int, msg registry.Msg) {
		if port == portRepeated {
			f.repeats.Add(1)
			return
		}
		go func() {
			n := f.done.Add(1)
			msg["payload"] = fmt.Sprintf("booked %d", n)
			f.work(msg)
			assert.NoError(t, respond.Receive(context.Background(), msg, output(func(int, registry.Msg) {})))
		}()
	}})
	require.NoError(t, f.node.Open(f.rt))

	path := fmt.Sprintf("/orders/%d", paths.Add(1))
	listening := make(chan struct{})
	rt := nodetest.Runtime(&nodetest.Recorder{}, registry.RuntimeOptions{Status: func(registry.Status) { close(listening) }})
	in := &httpin.Node{Method: "POST", Path: path, ResponseTimeoutMs: 5000}
	nodetest.Start(t, in, rt, output(func(_ int, msg registry.Msg) {
		assert.NoError(t, f.node.Receive(nodetest.Context(f.rt), msg, nil))
	}))
	<-listening
	f.address = "http://" + strings.Replace(httpserver.DefaultAddr(), "0.0.0.0", "127.0.0.1", 1) + path
	return f
}

func (f *flow) post(key, body string) (int, string, http.Header) {
	req, _ := http.NewRequest(http.MethodPost, f.address, strings.NewReader(body))
	if key != "" {
		req.Header.Set("Idempotency-Key", key)
	}
	resp, err := http.DefaultClient.Do(req)
	if !assert.NoError(f.t, err) {
		return 0, "", nil
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(data), resp.Header
}

func created(msg registry.Msg) {
	msg["statusCode"], msg["headers"] = 201.0, map[string]any{"Location": "/orders/7"}
}

func TestIdempotency(t *testing.T) {
	f := run(t, registry.NewMemoryContext(), map[string]any{"windowMs": 10000.0}, created)
	status, body, header := f.post("a", "x")
	assert.Equal(t, 201, status)
	assert.Equal(t, "booked 1", body)
	assert.Empty(t, header.Get("Idempotent-Replayed"))

	status, body, header = f.post("a", "x")
	assert.Equal(t, 201, status)
	assert.Equal(t, "booked 1", body)
	assert.Equal(t, "/orders/7", header.Get("Location"))
	assert.Equal(t, "true", header.Get("Idempotent-Replayed"))
	assert.Eventually(t, func() bool { return f.repeats.Load() == 1 }, time.Second, time.Millisecond)

	status, body, _ = f.post("a", "y")
	assert.Equal(t, 422, status)
	assert.Contains(t, body, "used for another request")

	_, body, _ = f.post("b", "x")
	assert.Equal(t, "booked 2", body)
	_, body, _ = f.post("", "x")
	assert.Equal(t, "booked 3", body)
	_, body, _ = f.post("", "x")
	assert.Equal(t, "booked 4", body)
	status, _, _ = f.post(strings.Repeat("k", 256), "x")
	assert.Equal(t, 400, status)

	f.mu.Lock()
	f.clock = f.clock.Add(10 * time.Second)
	f.mu.Unlock()
	_, body, _ = f.post("a", "x")
	assert.Equal(t, "booked 5", body)
}

func TestIdempotency_Required(t *testing.T) {
	f := run(t, registry.NewMemoryContext(), map[string]any{"required": true}, created)
	status, _, _ := f.post("", "x")
	assert.Equal(t, 400, status)
	assert.Zero(t, f.done.Load())
}

// The client gave up on the first request and asks again while it is under
// way: both belong to one booking.
func TestIdempotency_TheFirstClientIsGone(t *testing.T) {
	begun, proceed := make(chan struct{}), make(chan struct{})
	f := run(t, registry.NewMemoryContext(), nil, func(registry.Msg) { close(begun); <-proceed })
	ctx, cancel := context.WithCancel(context.Background())
	req, _ := http.NewRequestWithContext(ctx, http.MethodPost, f.address, strings.NewReader("x"))
	req.Header.Set("Idempotency-Key", "a")
	gone := make(chan struct{})
	go func() {
		defer close(gone)
		_, err := http.DefaultClient.Do(req) //nolint:bodyclose // there is none
		assert.Error(t, err)
	}()
	<-begun
	cancel()
	<-gone
	var group sync.WaitGroup
	for range 3 {
		group.Go(func() {
			status, body, _ := f.post("a", "x")
			assert.Equal(t, 200, status)
			assert.Equal(t, "booked 1", body)
		})
	}
	require.Eventually(t, func() bool { return f.repeats.Load() == 3 }, 5*time.Second, time.Millisecond)
	close(proceed)
	group.Wait()
	_, body, _ := f.post("a", "x")
	assert.Equal(t, "booked 1", body)
	assert.Equal(t, int64(1), f.done.Load())
}

func TestIdempotency_AFailureIsNotKept(t *testing.T) {
	status := 503.0
	f := run(t, registry.NewMemoryContext(), nil, func(msg registry.Msg) { msg["statusCode"] = status })
	got, _, _ := f.post("a", "x")
	assert.Equal(t, 503, got)
	status = 404
	got, _, _ = f.post("a", "x")
	assert.Equal(t, 404, got)
	got, body, _ := f.post("a", "x")
	assert.Equal(t, 404, got)
	assert.Equal(t, "booked 2", body)
}

func TestIdempotency_LargeAnswer(t *testing.T) {
	f := run(t, registry.NewMemoryContext(), nil, func(msg registry.Msg) { msg["payload"] = make([]byte, maxBody+1) })
	status, body, _ := f.post("a", "x")
	assert.Equal(t, 200, status)
	assert.Len(t, body, maxBody+1)
	status, body, _ = f.post("a", "x")
	assert.Equal(t, 409, status)
	assert.Contains(t, body, "carried out already")
	assert.Equal(t, int64(1), f.done.Load())
}

func TestIdempotency_KeepsTheAnswers(t *testing.T) {
	store := registry.NewMemoryContext()
	f := run(t, store, nil, created)
	stop := nodetest.Start(t, f.node, f.rt, nil)
	f.post("a", "x")
	stop()
	f.post("b", "x") // the last answers, after the stop

	again := run(t, store, nil, created)
	again.address = f.address
	// The same endpoint, as after a restart.
	f.node.mu.Lock()
	f.node.keys, f.node.order, f.node.bytes = again.node.keys, again.node.order, again.node.bytes
	f.node.mu.Unlock()
	for _, key := range []string{"a", "b"} {
		_, body, header := f.post(key, "x")
		assert.Contains(t, body, "booked")
		assert.Equal(t, "true", header.Get("Idempotent-Replayed"))
		assert.Equal(t, "/orders/7", header.Get("Location"))
	}
}

func TestIdempotency_CallersAreApart(t *testing.T) {
	req := map[string]any{"method": "POST", "url": "/orders?x=1"}
	key := func(subject any, address string) string {
		req["url"] = address
		k, _, err := identify("a", registry.Msg{"auth": map[string]any{"subject": subject}}, req)
		require.NoError(t, err)
		return k
	}
	assert.Equal(t, key("anna", "/orders?x=1"), key("anna", "/orders?x=2"))
	assert.NotEqual(t, key("anna", "/orders"), key("ben", "/orders"))
	assert.NotEqual(t, key("anna", "/orders"), key("anna", "/other"))
}

func TestIdempotency_Config(t *testing.T) {
	n := &Node{now: time.Now}
	require.NoError(t, n.SetConfig(map[string]any{"header": " "}))
	assert.Equal(t, defaultHeader, n.Header)
	require.NoError(t, n.Open(nodetest.Runtime(&nodetest.Recorder{}, registry.RuntimeOptions{})))
	assert.ErrorContains(t, n.Receive(context.Background(), registry.Msg{"payload": 1.0}, nil), "no HTTP request")
	assert.NoError(t, n.Receive(context.Background(), registry.Msg{"reset": true}, nil))
	for _, config := range []map[string]any{{"header": "a b"}, {"windowMs": 1.0}, {"workMs": 1.0}, {"limit": 0.0}} {
		assert.Error(t, n.SetConfig(config), "%v", config)
	}
}
