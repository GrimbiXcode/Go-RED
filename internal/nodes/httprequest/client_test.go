package httprequest

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/GrimbiXcode/Go-RED/internal/nodes/httpclient"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/httpclientnode"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/httplogin"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/nodetest"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// shared makes a context with the http-client "api" and the http-login "key".
func shared(t *testing.T, config map[string]any) (ctx context.Context, statuses *[]string) {
	t.Helper()
	statuses = &[]string{}
	login, client := &httplogin.Node{}, &httpclientnode.Node{}
	require.NoError(t, login.SetConfig(map[string]any{"method": "apikey", "key": "secret"}))
	require.NoError(t, client.SetConfig(config))
	rt := nodetest.Runtime(&nodetest.Recorder{}, registry.RuntimeOptions{
		GetNode: func(id string) (registry.Node, bool) {
			node, ok := map[string]registry.Node{"api": client, "key": login}[id]
			return node, ok
		},
		Status: func(s registry.Status) { *statuses = append(*statuses, s.Text) },
	})
	require.NoError(t, client.Open(rt))
	t.Cleanup(func() { client.Close() })
	return nodetest.Context(rt), statuses
}

func through(t *testing.T, config map[string]any) *Node {
	t.Helper()
	config["client"] = "api"
	n := &Node{}
	require.NoError(t, n.SetConfig(config))
	return n
}

func TestClient_AddressLoginAndConnectionsAreShared(t *testing.T) {
	connections := map[string]bool{}
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Empty(t, r.Header.Get("X-Api-Key")+r.Header.Get("X-Tenant"), "not for another server")
		w.WriteHeader(200)
	}))
	defer other.Close()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		connections[r.RemoteAddr] = true
		assert.Equal(t, "secret", r.Header.Get("X-Api-Key"))
		assert.Equal(t, "7", r.Header.Get("X-Tenant"))
		if r.URL.Path == "/v2/away" {
			http.Redirect(w, r, other.URL, http.StatusFound)
			return
		}
		_, _ = w.Write([]byte(r.URL.String() + " " + r.Header.Get("Accept")))
	}))
	defer server.Close()
	ctx, _ := shared(t, map[string]any{"url": server.URL + "/v2/", "login": "key", "headers": map[string]any{"X-Tenant": "7", "Accept": "text/plain"}})

	for range 5 {
		// The login entered here before does not count, nor does the proxy.
		n := through(t, map[string]any{"url": map[string]any{"type": "msg", "value": "topic"}, "authType": "profile", "login": "gone", "proxy": "gone", "headers": map[string]any{"Accept": "text/csv"}})
		msg, err := nodetest.Single(t, ctx, n, registry.Msg{"topic": "/orders?open=1"})
		require.NoError(t, err)
		assert.Equal(t, "/v2/orders?open=1 text/csv", msg["payload"])
	}
	assert.Len(t, connections, 1)

	n := through(t, map[string]any{"url": map[string]any{"type": "msg", "value": "topic"}})
	_, err := nodetest.Single(t, ctx, n, registry.Msg{"topic": "/away"})
	require.NoError(t, err)
	_, err = nodetest.Run(ctx, n, registry.Msg{"topic": "../admin"})
	require.Error(t, err)
	assert.True(t, registry.IsPermanent(err), "a buffer must not send it again")

	n.Client = "other"
	_, err = nodetest.Run(ctx, n, registry.Msg{"topic": "/x"})
	assert.ErrorContains(t, err, `the http-client node "other" does not exist`)
}

func TestClient_PausesWhenTheServerIsDown(t *testing.T) {
	var asked atomic.Int64
	var up atomic.Bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked.Add(1)
		switch {
		case strings.HasSuffix(r.URL.Path, "/bad"):
			w.WriteHeader(http.StatusInternalServerError)
		case !up.Load():
			w.WriteHeader(http.StatusServiceUnavailable)
		}
	}))
	defer server.Close()
	ctx, statuses := shared(t, map[string]any{"url": server.URL, "failures": 3.0, "pauseMs": 100.0})

	bad := through(t, map[string]any{"url": map[string]any{"type": "str", "value": "/bad"}})
	for range 5 { // about the request, not the server
		_, err := nodetest.Run(ctx, bad, registry.Msg{})
		require.NoError(t, err)
	}
	asked.Store(0)
	// Two nodes; repeating counts as well.
	one, two := through(t, map[string]any{"url": map[string]any{"type": "str", "value": "/a"}, "retries": 1.0, "retryDelayMs": 1.0}), through(t, map[string]any{"url": map[string]any{"type": "str", "value": "/b"}})
	_, err := nodetest.Run(ctx, one, registry.Msg{})
	require.NoError(t, err)
	_, err = nodetest.Run(ctx, two, registry.Msg{})
	require.NoError(t, err)
	var paused *httpclient.PausedError
	_, err = nodetest.Run(ctx, one, registry.Msg{})
	require.ErrorAs(t, err, &paused)
	assert.False(t, registry.IsPermanent(err), "a buffer keeps the message")
	assert.EqualValues(t, 3, asked.Load())
	assert.Equal(t, []string{"paused: 503 Service Unavailable"}, *statuses)

	up.Store(true)
	time.Sleep(110 * time.Millisecond)
	_, err = nodetest.Run(ctx, two, registry.Msg{})
	require.NoError(t, err)
	assert.Equal(t, "answers again", (*statuses)[1])
}

func TestClient_NoAnswerIsAFailureAStoppedFlowIsNone(t *testing.T) {
	hold := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-hold:
		case <-r.Context().Done():
		}
	}))
	defer server.Close()
	defer close(hold)
	ctx, statuses := shared(t, map[string]any{"url": server.URL, "failures": 1.0, "pauseMs": 60000.0})
	stopping, cancel := context.WithCancel(ctx)
	time.AfterFunc(20*time.Millisecond, cancel)
	_, err := nodetest.Run(stopping, through(t, map[string]any{"url": map[string]any{"type": "str", "value": "/"}}), registry.Msg{})
	require.Error(t, err)
	assert.Empty(t, *statuses)

	_, err = nodetest.Run(ctx, through(t, map[string]any{"url": map[string]any{"type": "str", "value": "/"}, "timeoutMs": 20.0}), registry.Msg{})
	require.Error(t, err)
	assert.Equal(t, []string{"paused: no answer in time"}, *statuses)
}

// sap is a server that wants a token for changes, as SAP Gateway does.
type sap struct {
	*httptest.Server
	session         atomic.Int32 // the valid one
	fetches, writes atomic.Int32
	state           atomic.Int32 // the status of requests for a token, 0: 200
}

func newSAP(t *testing.T) *sap {
	s := &sap{}
	s.session.Store(1)
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "secret", r.Header.Get("X-Api-Key"))
		now := strconv.Itoa(int(s.session.Load()))
		if r.Method == http.MethodGet {
			assert.Equal(t, "/sap/SRV/", r.URL.Path)
			assert.Equal(t, "Fetch", r.Header.Get("X-Csrf-Token"))
			s.fetches.Add(1)
			if status := s.state.Load(); status != 0 {
				w.WriteHeader(int(status))
				return
			}
			w.Header().Set("X-Csrf-Token", "t"+now)
			http.SetCookie(w, &http.Cookie{Name: "SAP_SESSIONID", Value: "c" + now, Path: "/", HttpOnly: true})
			http.SetCookie(w, &http.Cookie{Name: "old", MaxAge: -1})
			return
		}
		cookie, err := r.Cookie("SAP_SESSIONID")
		if r.Header.Get("X-Csrf-Token") != "t"+now || err != nil || cookie.Value != "c"+now {
			w.Header().Set("X-Csrf-Token", "Required")
			w.WriteHeader(http.StatusForbidden)
			return
		}
		assert.Len(t, r.Cookies(), 1)
		body, _ := io.ReadAll(r.Body)
		s.writes.Add(1)
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write(body)
	}))
	t.Cleanup(s.Close)
	return s
}

func TestClient_TokenForWriting(t *testing.T) {
	server := newSAP(t)
	config := map[string]any{"url": server.URL + "/sap", "login": "key", "csrf": true, "csrfPath": "/SRV/", "failures": 1.0}
	ctx, statuses := shared(t, config)
	post := func() (registry.Msg, error) {
		return nodetest.Single(t, ctx, through(t, map[string]any{"method": "POST", "url": map[string]any{"type": "str", "value": "/SRV/Conf"}}), registry.Msg{"payload": "x"})
	}
	var all sync.WaitGroup
	for range 10 {
		all.Go(func() {
			msg, err := post()
			assert.NoError(t, err)
			assert.Equal(t, "x", msg["payload"])
		})
	}
	all.Wait()
	assert.EqualValues(t, 1, server.fetches.Load(), "one token for all")

	server.session.Add(1) // the old one is no longer good
	msg, err := post()
	require.NoError(t, err)
	assert.EqualValues(t, 201, msg["statusCode"])
	assert.EqualValues(t, 2, server.fetches.Load())
	assert.EqualValues(t, 11, server.writes.Load())

	// The login does not work: that is the answer. A wrong address is an error.
	server.session.Add(1)
	server.state.Store(http.StatusUnauthorized)
	msg, err = post()
	require.NoError(t, err)
	assert.EqualValues(t, 401, msg["statusCode"])
	server.state.Store(http.StatusNotFound)
	_, err = post()
	assert.ErrorContains(t, err, "no CSRF token at "+server.URL+"/sap/SRV/ (404 Not Found)")
	assert.Empty(t, *statuses, "the server is there")
	server.state.Store(0)
	_, err = post()
	assert.NoError(t, err)

	assert.Error(t, (&httpclientnode.Node{}).SetConfig(map[string]any{"url": server.URL + "/sap", "csrf": true, "csrfPath": "../x"}))
}

// A server that is away while the token is fetched is down, and the request
// was not sent.
func TestClient_NoTokenWhileAway(t *testing.T) {
	server := newSAP(t)
	ctx, statuses := shared(t, map[string]any{"url": server.URL + "/sap", "login": "key", "csrf": true, "csrfPath": "/SRV/", "failures": 2.0})
	server.Server.Close()
	n := through(t, map[string]any{"method": "POST", "url": map[string]any{"type": "str", "value": "/SRV/Conf"}, "retries": 1.0, "retryDelayMs": 1.0})
	_, err := nodetest.Single(t, ctx, n, registry.Msg{"payload": "x"})
	assert.Error(t, err)
	require.Len(t, *statuses, 1, "two tries, then the pause")
	assert.Contains(t, (*statuses)[0], "paused")
}
