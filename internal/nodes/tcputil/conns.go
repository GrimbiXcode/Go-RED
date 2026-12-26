package tcputil

import (
	"context"
	"errors"
	"fmt"
	"net"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

// afterEnd is how long a connection stays open for answers once its peer has
// said that it sends no more, counted anew with every answer.
const afterEnd = 10 * time.Second

// ErrGone is an answer to a connection that is closed.
var ErrGone = errors.New("the connection is closed")

// Conn is a connection of a "tcp in" node. A "tcp out" node of any flow can
// answer on it by its ID, which nobody can guess; one of the same flow can
// send to all.
type Conn struct {
	id, flow string
	conn     net.Conn
	turn     chan struct{} // holds one token while somebody writes
	written  chan struct{} // tells Linger of an answer

	closing sync.Once
	closed  chan struct{}
}

var pool = struct {
	sync.Mutex
	conns   map[string]*Conn
	answers map[string]int // by flow: nodes that answer
}{conns: map[string]*Conn{}, answers: map[string]int{}}

// Add makes conn of a flow known until Close.
func Add(flow string, conn net.Conn) *Conn {
	c := &Conn{id: uuid.NewString(), flow: flow, conn: conn, turn: make(chan struct{}, 1), written: make(chan struct{}, 1), closed: make(chan struct{})}
	pool.Lock()
	defer pool.Unlock()
	pool.conns[c.id] = c
	return c
}

// Session is msg._session of the messages from this connection.
func (c *Conn) Session() map[string]any { return map[string]any{"type": "tcp", "id": c.id} }

// Find returns the connection that msg came from.
func Find(msg registry.Msg) (*Conn, error) {
	session, _ := msg["_session"].(map[string]any)
	id, _ := session["id"].(string)
	if id == "" || session["type"] != "tcp" {
		return nil, errors.New("the message is not from a tcp in node (it has no msg._session)")
	}
	pool.Lock()
	defer pool.Unlock()
	if c := pool.conns[id]; c != nil {
		return c, nil
	}
	return nil, ErrGone
}

// OfFlow returns the connections of all "tcp in" nodes of a flow.
func OfFlow(flow string) []*Conn {
	pool.Lock()
	defer pool.Unlock()
	var conns []*Conn
	for _, c := range pool.conns {
		if c.flow == flow {
			conns = append(conns, c)
		}
	}
	return conns
}

// Answering says that a node of the flow answers on connections, until done
// is called.
func Answering(flow string) (done func()) {
	pool.Lock()
	defer pool.Unlock()
	pool.answers[flow]++
	return func() {
		pool.Lock()
		defer pool.Unlock()
		if pool.answers[flow]--; pool.answers[flow] == 0 {
			delete(pool.answers, flow)
		}
	}
}

// Close closes the connection. It can be called more than once.
func (c *Conn) Close() {
	c.closing.Do(func() {
		pool.Lock()
		delete(pool.conns, c.id)
		pool.Unlock()
		close(c.closed)
		_ = c.conn.Close()
	})
}

// Linger waits, after the peer has ended its side, while a node of the flow
// may still answer. The caller closes the connection then.
func (c *Conn) Linger(ctx context.Context) {
	pool.Lock()
	answers := pool.answers[c.flow] > 0
	pool.Unlock()
	if !answers {
		return
	}
	timer := time.NewTimer(afterEnd)
	defer timer.Stop()
	for {
		select {
		case <-c.written:
			timer.Reset(afterEnd)
		case <-timer.C:
			return
		case <-c.closed:
			return
		case <-ctx.Done():
			return
		}
	}
}

// Write sends data, one writer after the other. If it does not get through
// in the time ctx has, the connection is closed: the peer would take the
// rest of a telegram for the beginning of the next.
func (c *Conn) Write(ctx context.Context, data []byte) error {
	select {
	case c.turn <- struct{}{}:
	case <-c.closed:
		return ErrGone
	case <-ctx.Done():
		return ctx.Err()
	}
	defer func() { <-c.turn }()
	if err := Write(ctx, c.conn, data); err != nil {
		select {
		case <-c.closed:
			err = ErrGone
		default:
		}
		c.Close()
		return err
	}
	select {
	case c.written <- struct{}{}:
	default:
	}
	return nil
}

// Write writes data to conn within the time ctx has. After an error conn is
// of no more use.
func Write(ctx context.Context, conn net.Conn, data []byte) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stop()
	_, err := conn.Write(data)
	return CtxErr(ctx, err)
}

// CtxErr attaches the context's own error to a network error that the end of
// the context caused, so callers can errors.Is against it.
func CtxErr(ctx context.Context, err error) error {
	if cerr := ctx.Err(); cerr != nil && err != nil {
		return fmt.Errorf("%w: %w", cerr, err)
	}
	return err
}
