package httpin

import (
	"bufio"
	"context"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/GrimbiXcode/Go-RED/internal/nodes/httpauth"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/httpserver"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/nodetest"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// expiring lets another profile say that the credentials have ended.
type expiring struct {
	*httpauth.Node
	ended chan struct{}
}

func (e *expiring) Recheck(context.Context, *httpserver.Request) error {
	select {
	case <-e.ended:
		return httpserver.Denied("ended")
	default:
		return nil
	}
}

// served starts n and answers with the handles of its requests.
func served(t *testing.T, n *Node, profile registry.Node) <-chan *ResponseHandle {
	t.Helper()
	listening := make(chan struct{})
	rt := nodetest.Runtime(&nodetest.Recorder{}, registry.RuntimeOptions{FlowID: "f", NodeID: "in",
		Status:  func(registry.Status) { close(listening) },
		GetNode: func(id string) (registry.Node, bool) { return profile, id == "p" }})
	handles := make(chan *ResponseHandle, 10)
	nodetest.Start(t, n, rt, outputFunc(func(_ int, msg registry.Msg) { handles <- msg[KeyResponseHandle].(*ResponseHandle) }))
	<-listening
	return handles
}

func request(t *testing.T, path string) *http.Response {
	t.Helper()
	req, err := http.NewRequest(http.MethodGet, "http://"+testAddr()+path, nil)
	require.NoError(t, err)
	req.SetBasicAuth("ada", "one")
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	t.Cleanup(func() { resp.Body.Close() })
	return resp
}

func put(t *testing.T, h *ResponseHandle, r Reply) {
	t.Helper()
	_, ok := h.Put(r)
	require.True(t, ok)
}

func TestOpenStream_EndsWithTheCredentials(t *testing.T) {
	auth := &httpauth.Node{}
	require.NoError(t, auth.SetConfig(map[string]any{"method": "basic", "users": "ada:one"}))
	profile := &expiring{Node: auth, ended: make(chan struct{})}
	handles := served(t, &Node{Method: "GET", Path: "/handle/expires", Auth: "p", timing: timing{write: time.Second, beat: 5 * time.Millisecond, recheck: 5 * time.Millisecond}}, profile)
	go func() { put(t, <-handles, Reply{Status: 200, More: true, Events: true, Body: []byte("data: 1\n\n")}) }()
	lines := bufio.NewReader(request(t, "/handle/expires").Body)
	for _, want := range []string{"data: 1\n", "\n", ":\n", "\n", ":\n"} { // signs of life
		line, err := lines.ReadString('\n')
		require.NoError(t, err)
		assert.Equal(t, want, line)
	}
	close(profile.ended)
	_, err := io.Copy(io.Discard, lines)
	assert.ErrorIs(t, err, io.ErrUnexpectedEOF)
}

// A client that takes nothing does not keep the answer, nor who waits for it.
func TestWrite_GivesUpOnAClientThatTakesNothing(t *testing.T) {
	handles := served(t, &Node{Method: "GET", Path: "/handle/slow", timing: timing{write: 50 * time.Millisecond, beat: time.Minute, recheck: time.Minute}}, nil)
	written := make(chan (<-chan struct{}), 1)
	go func() {
		w, _ := (<-handles).Put(Reply{Status: 200, Body: make([]byte, 50<<20)})
		written <- w
	}()
	resp := request(t, "/handle/slow")
	select {
	case <-<-written:
	case <-time.After(5 * time.Second):
		t.Fatal("still waiting for the client")
	}
	_, err := io.Copy(io.Discard, resp.Body)
	assert.Error(t, err)
}

func TestPut_AfterTheAnswer(t *testing.T) {
	handles := served(t, &Node{Method: "GET", Path: "/handle/twice"}, nil)
	h := make(chan *ResponseHandle, 1)
	go func() {
		handle := <-handles
		put(t, handle, Reply{Status: 201, Body: []byte("first")})
		h <- handle
	}()
	resp := request(t, "/handle/twice")
	body, _ := io.ReadAll(resp.Body)
	assert.Equal(t, "first", string(body))
	handle := <-h
	file := &closing{Reader: strings.NewReader("x")}
	_, ok := handle.Put(Reply{Status: 200, File: &File{Content: file}})
	assert.False(t, ok)
	assert.True(t, file.closed)
	<-handle.Done()
	called := false
	handle.OnDone(func() { called = true })
	assert.True(t, called)
}

type closing struct {
	*strings.Reader
	closed bool
}

func (c *closing) Close() error { c.closed = true; return nil }

func TestHead_OfAStream(t *testing.T) {
	handles := served(t, &Node{Method: "GET", Path: "/handle/head"}, nil)
	go func() {
		put(t, <-handles, Reply{Status: 200, More: true, Events: true, Header: http.Header{"X-A": {"1"}}})
	}()
	client := http.Client{Timeout: 2 * time.Second}
	resp, err := client.Head("http://" + testAddr() + "/handle/head")
	require.NoError(t, err)
	resp.Body.Close()
	assert.Equal(t, "1", resp.Header.Get("X-A"))
}
