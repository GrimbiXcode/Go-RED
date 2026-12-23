package websocketlistener

import (
	"context"
	"encoding/base64"
	"net"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/GrimbiXcode/Go-RED/internal/nodes/httpauth"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/httpserver"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
	"github.com/go-jose/go-jose/v4"
	"github.com/go-jose/go-jose/v4/jwt"
	"github.com/gorilla/websocket"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// profiled lets another profile decide about open connections.
type profiled struct {
	*httpauth.Node
	mu  sync.Mutex
	err error
}

func (p *profiled) Recheck(context.Context, *httpserver.Request) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.err
}

func (p *profiled) say(err error) { p.mu.Lock(); defer p.mu.Unlock(); p.err = err }

// open serves an endpoint with an access profile and collects its events.
func open(t *testing.T, path string, profile registry.Node, config map[string]any, watch ...timing) (*Node, func() []Event) {
	t.Helper()
	n := &Node{}
	for _, w := range watch {
		n.timing = w
	}
	settings := map[string]any{"path": path, "auth": "p"}
	for k, v := range config {
		settings[k] = v
	}
	require.NoError(t, n.SetConfig(settings))
	require.NoError(t, n.Open(registry.NewNodeRuntime(registry.RuntimeOptions{FlowID: "f", NodeID: "l",
		GetNode: func(id string) (registry.Node, bool) { return profile, id == "p" }})))
	t.Cleanup(func() { n.Close() })
	var mu sync.Mutex
	var events []Event
	_, _ = n.OnClient(func(e Event) { mu.Lock(); defer mu.Unlock(); events = append(events, e) })
	return n, func() []Event { mu.Lock(); defer mu.Unlock(); return append([]Event(nil), events...) }
}

func profile(t *testing.T, config map[string]any) *httpauth.Node {
	t.Helper()
	p := &httpauth.Node{}
	require.NoError(t, p.SetConfig(config))
	return p
}

func users(t *testing.T) *httpauth.Node {
	return profile(t, map[string]any{"method": "basic", "users": "press-07:one\npress-08:two"})
}

func dial(path, authorization string) (*websocket.Conn, *http.Response, error) {
	addr := strings.Replace(httpserver.DefaultAddr(), "0.0.0.0", "127.0.0.1", 1)
	return websocket.DefaultDialer.Dial("ws://"+addr+path, http.Header{"Authorization": {authorization}})
}

func connect(t *testing.T, path, authorization string) *websocket.Conn {
	t.Helper()
	conn, _, err := dial(path, authorization)
	require.NoError(t, err)
	t.Cleanup(func() { conn.Close() })
	return conn
}

func basic(user, password string) string {
	return "Basic " + base64.StdEncoding.EncodeToString([]byte(user+":"+password))
}

func next(t *testing.T, conn *websocket.Conn) string {
	t.Helper()
	require.NoError(t, conn.SetReadDeadline(time.Now().Add(2*time.Second)))
	_, data, err := conn.ReadMessage()
	require.NoError(t, err)
	return string(data)
}

func quiet(t *testing.T, conn *websocket.Conn) {
	t.Helper()
	require.NoError(t, conn.SetReadDeadline(time.Now().Add(50*time.Millisecond)))
	_, data, err := conn.ReadMessage()
	require.Error(t, err, "got %q", data)
}

func waitFor(t *testing.T, n *Node, count int) {
	t.Helper()
	require.Eventually(t, func() bool { return n.Count() == count }, 2*time.Second, time.Millisecond)
}

func TestSendTo_OnlyWhoIsMeant(t *testing.T) {
	n, events := open(t, "/ws/to/:id", users(t), nil)
	seven, again := connect(t, "/ws/to/7?a=1", basic("press-07", "one")), connect(t, "/ws/to/7", basic("press-07", "one"))
	eight := connect(t, "/ws/to/8", basic("press-08", "two"))
	waitFor(t, n, 3)
	require.Eventually(t, func() bool { return len(events()) == 3 }, 2*time.Second, time.Millisecond)

	ctx := context.Background()
	require.NoError(t, n.SendTo(ctx, Target{Subject: "press-07"}, []byte("both"), true))
	assert.Equal(t, "both", next(t, seven))
	assert.Equal(t, "both", next(t, again))

	from := make(chan *Client, 1)
	defer n.OnMessage(func(c *Client, _ []byte, _ bool) { from <- c })()
	require.NoError(t, seven.WriteMessage(websocket.TextMessage, []byte("hi")))
	client := <-from
	msg := client.Msg()
	assert.Equal(t, "press-07", msg["auth"].(map[string]any)["subject"])
	ip, _, err := net.SplitHostPort(seven.LocalAddr().String()) // IPv4 or IPv6, as the machine has it
	require.NoError(t, err)
	assert.Equal(t, map[string]any{"url": "/ws/to/7?a=1", "query": map[string]any{"a": "1"}, "params": map[string]any{"id": "7"}, "ip": ip}, msg["req"])
	assert.NotContains(t, msg, "headers")
	id, ours := n.Session(msg)
	assert.True(t, ours)
	require.NoError(t, n.SendTo(ctx, Target{ID: id}, []byte("you"), true))
	assert.Equal(t, "you", next(t, seven))

	require.NoError(t, n.SendContext(ctx, []byte("all"), true))
	assert.Equal(t, "all", next(t, seven))
	assert.Equal(t, "all", next(t, again), "the answer went to one connection only")
	assert.Equal(t, "all", next(t, eight), "nothing before")

	assert.ErrorIs(t, n.SendTo(ctx, Target{Subject: "press-09"}, nil, true), ErrNoClient)
	require.NoError(t, seven.Close())
	waitFor(t, n, 2)
	assert.ErrorIs(t, n.SendTo(ctx, Target{ID: id}, nil, true), ErrGone)
	quiet(t, eight)
	last := events()[len(events())-1]
	assert.Equal(t, Event{Client: client, Count: 2, Reason: "connection lost"}, last)

	msg["_session"].(map[string]any)["server"] = "f/another"
	_, ours = n.Session(msg)
	assert.False(t, ours, "a client of another listener")
	_, ours = n.Session(registry.Msg{"payload": "x"})
	assert.False(t, ours)
}

func TestSubjectParam_KeepsCallersApart(t *testing.T) {
	open(t, "/ws/mine/:id", users(t), map[string]any{"subjectParam": ":id"})
	connect(t, "/ws/mine/press-07", basic("press-07", "one"))
	_, resp, err := dial("/ws/mine/press-08", basic("press-07", "one"))
	require.Error(t, err)
	assert.Equal(t, http.StatusForbidden, resp.StatusCode)
}

func closeCode(t *testing.T, conn *websocket.Conn) int {
	t.Helper()
	require.NoError(t, conn.SetReadDeadline(time.Now().Add(3*time.Second)))
	_, _, err := conn.ReadMessage()
	var closed *websocket.CloseError
	require.ErrorAs(t, err, &closed)
	return closed.Code
}

func TestOpenConnection_EndsWithItsAccess(t *testing.T) {
	p := &profiled{Node: users(t)}
	n, events := open(t, "/ws/recheck", p, nil, timing{ping: time.Minute, silent: time.Minute, recheck: 10 * time.Millisecond})
	conn := connect(t, "/ws/recheck", basic("press-07", "one"))
	waitFor(t, n, 1)

	p.say(&httpserver.Refusal{Status: 503, Reason: httpserver.ReasonUnavailable})
	time.Sleep(50 * time.Millisecond)
	assert.Equal(t, 1, n.Count(), "a login service that is down ends nothing")

	p.say(httpserver.Denied("the key was taken back"))
	assert.Equal(t, websocket.ClosePolicyViolation, closeCode(t, conn))
	waitFor(t, n, 0)
	require.Eventually(t, func() bool { return len(events()) == 2 }, time.Second, time.Millisecond)
	assert.Equal(t, "access has ended", events()[1].Reason)
}

// The token ends 1.5 s from now, the minute of leeway included, long before
// the next regular look.
func TestOpenConnection_EndsWhenTheTokenExpires(t *testing.T) {
	secret := strings.Repeat("s", 32)
	signer, err := jose.NewSigner(jose.SigningKey{Algorithm: jose.HS256, Key: []byte(secret)}, nil)
	require.NoError(t, err)
	end := time.Now().Add(1500 * time.Millisecond)
	token, err := jwt.Signed(signer).Claims(map[string]any{"sub": "anna", "exp": float64(end.Add(-time.Minute).UnixMilli()) / 1000}).Serialize()
	require.NoError(t, err)

	n, _ := open(t, "/ws/token", profile(t, map[string]any{"method": "jwtkey", "jwtKey": secret}), nil)
	conn := connect(t, "/ws/token", "Bearer "+token)
	waitFor(t, n, 1)
	assert.Equal(t, websocket.ClosePolicyViolation, closeCode(t, conn))
	assert.WithinDuration(t, end, time.Now(), 1200*time.Millisecond)
}

func TestSilentClientIsDropped(t *testing.T) {
	n, events := open(t, "/ws/silent", users(t), nil, timing{ping: 20 * time.Millisecond, silent: 200 * time.Millisecond, recheck: time.Minute})
	alive := connect(t, "/ws/silent", basic("press-07", "one"))
	go func() { _, _, _ = alive.ReadMessage() }() // answers the pings
	connect(t, "/ws/silent", basic("press-08", "two"))
	waitFor(t, n, 2)
	waitFor(t, n, 1)
	time.Sleep(300 * time.Millisecond)
	assert.Equal(t, 1, n.Count())
	last := events()[len(events())-1]
	assert.Equal(t, "press-08", last.Client.subject())
	assert.Equal(t, "no answer", last.Reason)
}

func TestMessageSizeIsLimited(t *testing.T) {
	before := httpserver.Policy{AllowAnonymous: []string{"*"}}
	require.NoError(t, httpserver.SetPolicy(httpserver.Policy{AllowAnonymous: []string{"*"}, MaxBodyBytes: 100}))
	defer func() { _ = httpserver.SetPolicy(before) }()
	n, events := open(t, "/ws/large", users(t), nil)
	conn := connect(t, "/ws/large", basic("press-07", "one"))
	waitFor(t, n, 1)
	require.NoError(t, conn.WriteMessage(websocket.TextMessage, make([]byte, 101)))
	assert.Equal(t, websocket.CloseMessageTooBig, closeCode(t, conn))
	waitFor(t, n, 0)
	require.Eventually(t, func() bool { return len(events()) == 2 }, time.Second, time.Millisecond)
	assert.Equal(t, "message too large", events()[1].Reason)
}

func TestClose_SaysGoodbye(t *testing.T) {
	n, events := open(t, "/ws/bye", users(t), nil)
	conn := connect(t, "/ws/bye", basic("press-07", "one"))
	waitFor(t, n, 1)
	require.NoError(t, n.Close())
	assert.Equal(t, websocket.CloseGoingAway, closeCode(t, conn))
	assert.Len(t, events(), 1, "a flow that stops hears no more")
}
