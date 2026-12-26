package tcprequest

import (
	"context"
	"errors"
	"net"
	"os"
	"sync"
	"time"

	"github.com/GrimbiXcode/Go-RED/internal/nodes/tcputil"
)

var errStopped = errors.New("the node has stopped")

// line is a connection for requests, one at a time: whoever holds the token
// in turn uses conn and reader.
type line struct {
	turn   chan struct{}
	conn   net.Conn
	reader *tcputil.Reader

	mu   sync.Mutex
	stop bool
}

// take waits for the token until deadline.
func (l *line) take(ctx context.Context, deadline time.Time) error {
	ctx, cancel := context.WithDeadline(ctx, deadline)
	defer cancel()
	select {
	case l.turn <- struct{}{}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (l *line) give() { <-l.turn }

func (l *line) open(conn net.Conn, reader *tcputil.Reader) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.stop {
		_ = conn.Close()
		return errStopped
	}
	l.conn, l.reader = conn, reader
	return nil
}

func (l *line) close() {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.conn != nil {
		_ = l.conn.Close()
		l.conn, l.reader = nil, nil
	}
}

// end closes the connection, also under a request that waits for its reply.
func (l *line) end() {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.stop = true
	if l.conn != nil {
		_ = l.conn.Close()
	}
}

// usable reports whether the peer still has the connection open. What it
// said unasked since the last reply is dropped, so that it is not taken for
// the next one; from a peer that never stops talking a new connection is
// cleaner.
func (l *line) usable() bool {
	for range 100 {
		l.reader.Discard()
		_ = l.conn.SetReadDeadline(time.Now().Add(time.Millisecond))
		if err := l.reader.Wait(); err != nil {
			return errors.Is(err, os.ErrDeadlineExceeded)
		}
	}
	return false
}
