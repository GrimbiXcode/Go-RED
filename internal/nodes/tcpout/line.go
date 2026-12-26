package tcpout

import (
	"context"
	"errors"
	"io"
	"net"
	"time"

	"github.com/GrimbiXcode/Go-RED/internal/nodes/tcputil"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/tlsconfig"
)

var errStopped = errors.New("the node has stopped")

// line is the connection of a node that keeps it open. Whoever holds the
// token in turn uses the other fields.
type line struct {
	turn  chan struct{}
	conn  net.Conn
	ended chan struct{} // closed when the peer has ended conn
	stop  bool
}

func newLine() *line { return &line{turn: make(chan struct{}, 1)} }

// take waits for the token.
func (l *line) take(ctx context.Context) error {
	select {
	case l.turn <- struct{}{}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (l *line) give() { <-l.turn }

func (l *line) close() {
	if l.conn != nil {
		_ = l.conn.Close()
		l.conn = nil
	}
}

func (l *line) drop(ctx context.Context) error {
	if err := l.take(ctx); err != nil {
		return err
	}
	defer l.give()
	l.close()
	return nil
}

func (l *line) end() {
	l.turn <- struct{}{} // whoever has it is bound to a context that has ended
	defer l.give()
	l.stop = true
	l.close()
}

func (l *line) write(ctx context.Context, dial func() (net.Conn, error), data []byte) error {
	if err := l.take(ctx); err != nil {
		return err
	}
	defer l.give()
	if l.stop {
		return errStopped
	}
	if l.conn != nil {
		select {
		case <-l.ended:
			l.close()
		default:
		}
	}
	if l.conn == nil {
		if err := l.open(ctx, dial); err != nil {
			return err
		}
	}
	if err := tcputil.Write(ctx, l.conn, data); err != nil {
		l.close() // a part may have got through
		return err
	}
	return nil
}

// open connects and reads what the peer says, which nobody wants to know,
// but that is how to learn that it is gone. A write would not tell at once.
func (l *line) open(ctx context.Context, dial func() (net.Conn, error)) error {
	conn, err := dial()
	if err != nil {
		return err
	}
	ended := make(chan struct{})
	var why error // once ended
	l.conn, l.ended = conn, ended
	go func() {
		_, why = io.Copy(io.Discard, conn)
		close(ended)
	}()
	if secure, ok := conn.(*tlsconfig.Conn); ok && secure.Unconfirmed() {
		select {
		case <-ended:
			if tlsconfig.Failed(why) {
				l.close()
				return why
			}
		case <-time.After(tlsconfig.RefusalWait):
		case <-ctx.Done():
			l.close()
			return ctx.Err()
		}
	}
	return nil
}
