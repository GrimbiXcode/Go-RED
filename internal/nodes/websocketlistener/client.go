package websocketlistener

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"net"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/GrimbiXcode/Go-RED/internal/nodes/httpserver"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
	"github.com/gorilla/websocket"
)

const (
	// writeTimeout is how long a client may take to accept a message.
	writeTimeout = 10 * time.Second
	closeTimeout = time.Second
)

// timing is how closely open connections are watched.
type timing struct {
	// ping is how often a client must show that it is still there; after
	// silence of silent it is not.
	ping, silent time.Duration
	// recheck is how often the credentials of an open connection are looked
	// at; it ends on time when they expire.
	recheck time.Duration
}

var usualTiming = timing{ping: 25 * time.Second, silent: 60 * time.Second, recheck: time.Minute}

// Client is one connected WebSocket peer.
type Client struct {
	ID    string
	Since time.Time

	server  string // the listener, "<flow>/<node>"
	timing  timing
	request *httpserver.Request
	req     map[string]interface{} // msg.req
	conn    *websocket.Conn
	writeMu sync.Mutex // gorilla allows one writer at a time

	mu     sync.Mutex
	reason string // why this side ended the connection
}

// Event says that a client has connected or that its connection has ended.
type Event struct {
	Client    *Client
	Connected bool
	Count     int    // clients connected now
	Reason    string // why it ended
}

func newClient(conn *websocket.Conn, r *httpserver.Request) *Client {
	params := make(map[string]interface{}, len(r.Params))
	for k, v := range r.Params {
		params[k] = v
	}
	query := map[string]interface{}{}
	for k, v := range r.URL.Query() {
		query[k] = strings.Join(v, ",")
	}
	conn.SetReadLimit(r.MaxBody())
	return &Client{ID: rand.Text(), Since: time.Now(), request: r, conn: conn,
		req: map[string]interface{}{"url": r.URL.String(), "query": query, "params": params, "ip": r.Client.String()}}
}

func (c *Client) subject() string {
	if c.request.Identity == nil {
		return ""
	}
	return c.request.Identity.Subject
}

// Msg returns a message that tells who the client is: _session, with which
// "websocket out" answers it, auth and req.
func (c *Client) Msg() registry.Msg {
	msg := registry.Msg{
		"_session": map[string]interface{}{"type": "websocket", "id": c.ID, "server": c.server},
		"req":      registry.CloneValue(c.req),
	}
	if id := c.request.Identity; id != nil {
		msg["auth"] = id.Msg()
	}
	return msg
}

// Session reads msg._session: the ID of the client that msg came from. ours
// is false if msg does not come from a client of this listener.
func (n *Node) Session(msg registry.Msg) (id string, ours bool) {
	session, _ := msg["_session"].(map[string]interface{})
	if session["type"] != "websocket" {
		return "", false
	}
	id, _ = session["id"].(string)
	server, _ := session["server"].(string)
	if n.rt != nil && server != "" && server != n.rt.FlowID+"/"+n.rt.NodeID {
		return "", false
	}
	return id, true
}

// write sends one message. After a write that failed the connection is of no
// use any more, so it ends.
func (c *Client) write(ctx context.Context, msgType int, data []byte) error {
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	deadline := time.Now().Add(writeTimeout)
	if d, ok := ctx.Deadline(); ok && d.Before(deadline) {
		deadline = d
	}
	_ = c.conn.SetWriteDeadline(deadline)
	err := c.conn.WriteMessage(msgType, data)
	if err != nil {
		c.because("too slow or gone")
		c.conn.Close()
	}
	return err
}

// read hands over messages until the connection ends, and returns why.
func (c *Client) read(handle func(data []byte, isText bool)) string {
	alive := func() { _ = c.conn.SetReadDeadline(time.Now().Add(c.timing.silent)) }
	c.conn.SetPongHandler(func(string) error { alive(); return nil })
	for {
		// While the flow is full nobody reads, not even the pongs, so the
		// time starts again with each read.
		alive()
		msgType, data, err := c.conn.ReadMessage()
		if err != nil {
			if errors.Is(err, websocket.ErrReadLimit) {
				c.request.CountRefusal(fmt.Sprintf("message over %d bytes", c.request.MaxBody()))
			}
			return c.why(err)
		}
		if reason := c.ended(); reason != "" {
			return reason // what had arrived before counts no more
		}
		handle(data, msgType == websocket.TextMessage)
	}
}

// watch pings the client and checks its credentials until done.
func (c *Client) watch(done <-chan struct{}) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { <-done; cancel() }()
	ping := time.NewTicker(c.timing.ping)
	defer ping.Stop()
	check := time.NewTimer(c.nextCheck())
	defer check.Stop()
	for {
		select {
		case <-done:
			return
		case <-ping.C:
			_ = c.conn.WriteControl(websocket.PingMessage, nil, time.Now().Add(closeTimeout))
		case <-check.C:
			if refusal := c.request.Recheck(ctx); refusal != nil && ctx.Err() == nil {
				c.request.CountEnd(refusal)
				c.because("access has ended")
				c.end(websocket.ClosePolicyViolation, "access has ended")
				return
			}
			check.Reset(c.nextCheck())
		}
	}
}

func (c *Client) nextCheck() time.Duration {
	next := c.timing.recheck
	if id := c.request.Identity; id != nil && !id.Expires.IsZero() {
		next = min(next, max(time.Until(id.Expires), 0))
	}
	return next
}

// end says goodbye and closes the connection.
func (c *Client) end(code int, text string) {
	_ = c.conn.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(code, text), time.Now().Add(closeTimeout))
	c.conn.Close()
}

func (c *Client) because(reason string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.reason == "" {
		c.reason = reason
	}
}

func (c *Client) ended() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.reason
}

// why explains the end of the connection to the flow.
func (c *Client) why(err error) string {
	if reason := c.ended(); reason != "" {
		return reason
	}
	var timeout net.Error
	switch {
	case errors.Is(err, websocket.ErrReadLimit):
		return "message too large"
	case errors.Is(err, os.ErrDeadlineExceeded), errors.As(err, &timeout) && timeout.Timeout():
		return "no answer"
	case websocket.IsCloseError(err, websocket.CloseNormalClosure, websocket.CloseGoingAway, websocket.CloseNoStatusReceived):
		return "closed by the client"
	}
	return "connection lost"
}
