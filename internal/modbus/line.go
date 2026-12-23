// Package modbus is a client for Modbus devices: TCP, TLS, RTU on a serial
// port and RTU over TCP. It has its own implementation of the protocol
// because every connection must go through hostguard and every wait must end
// with its context.
package modbus

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"sync"
	"time"
)

var (
	// ErrNoAnswer is returned when a device did not answer in time.
	ErrNoAnswer = errors.New("no answer")
	// ErrDamaged is returned for an answer that is not valid Modbus.
	ErrDamaged = errors.New("damaged answer")
	// ErrNotConnected is returned when there is no connection.
	ErrNotConnected = errors.New("not connected")
	errClosed       = errors.New("the connection was closed")
)

// notSentError marks errors after which the device cannot have seen the
// request.
type notSentError struct{ error }

func (e notSentError) Unwrap() error { return e.error }

const (
	minDialTimeout = 3 * time.Second
	// redialPause is how long a failed connection attempt answers for the
	// requests after it, so that many waiting requests do not each wait for
	// a device that is off.
	redialPause = time.Second
	// settle is how long a serial line must be silent after a request without
	// a proper answer: a late one must not count for the next request.
	settle = 100 * time.Millisecond
)

// Line is a connection that one or more devices share. It carries one
// request at a time and connects when it is needed.
type Line struct {
	open   func(ctx context.Context) (io.ReadWriteCloser, error)
	serial bool
	rtu    bool
	gap    time.Duration // silence between two RTU frames

	turn chan struct{} // held during a request; guards what follows
	last time.Time     // end of the last request
	// unsettled: the answer to an earlier request may still come.
	unsettled   bool
	transaction uint16
	dialErr     error
	dialed      time.Time

	mu     sync.Mutex
	conn   *conn
	closed bool
}

// NewLine returns a line that connects with open. baud is the speed of a
// serial port, 0 for a network connection; rtu selects RTU frames.
func NewLine(open func(ctx context.Context) (io.ReadWriteCloser, error), rtu bool, baud int) *Line {
	l := &Line{open: open, rtu: rtu, serial: baud > 0, turn: make(chan struct{}, 1)}
	if l.serial {
		// 3.5 characters of 11 bits, and 1.75 ms from 19200 baud on.
		l.gap = max(1750*time.Microsecond, time.Duration(38.5/float64(baud)*float64(time.Second)))
	}
	return l
}

// conn is an open connection with the goroutine that reads from it.
type conn struct {
	io.ReadWriteCloser
	in     chan []byte
	gone   chan struct{} // closed when nothing more can be read
	err    error         // set before gone is closed
	closed chan struct{}
	once   sync.Once
}

func newConn(rw io.ReadWriteCloser) *conn {
	c := &conn{ReadWriteCloser: rw, in: make(chan []byte), gone: make(chan struct{}), closed: make(chan struct{})}
	go c.read()
	return c
}

func (c *conn) read() {
	defer close(c.gone)
	buf := make([]byte, 512)
	for {
		n, err := c.Read(buf)
		if n > 0 {
			select {
			case c.in <- append([]byte(nil), buf[:n]...):
			case <-c.closed:
				c.err = errClosed
				return
			}
		}
		if err == nil && n == 0 {
			err = io.EOF // the serial port is gone
		}
		if err != nil {
			c.err = err
			return
		}
	}
}

func (c *conn) Close() error {
	c.once.Do(func() {
		close(c.closed)
		_ = c.ReadWriteCloser.Close()
	})
	return nil
}

// Close ends the connection and every request on it.
func (l *Line) Close() {
	l.mu.Lock()
	c := l.conn
	l.conn, l.closed = nil, true
	l.mu.Unlock()
	if c == nil {
		return
	}
	done := make(chan struct{})
	go func() { _ = c.Close(); close(done) }()
	select {
	case <-done:
	case <-time.After(2 * time.Second): // a driver that hangs must not hold up the undeploy
	}
}

// drop closes the connection; the next request opens a new one.
func (l *Line) drop() {
	l.mu.Lock()
	c := l.conn
	l.conn = nil
	l.mu.Unlock()
	if c != nil {
		_ = c.Close()
	}
}

// connection returns the open connection or a new one.
func (l *Line) connection(ctx context.Context, timeout time.Duration) (*conn, error) {
	l.mu.Lock()
	c, closed := l.conn, l.closed
	l.mu.Unlock()
	if closed {
		return nil, errClosed
	}
	if c != nil {
		select {
		case <-c.gone: // closed by the device since the last request
			l.drop()
		default:
			return c, nil
		}
	}
	if l.dialErr != nil && time.Since(l.dialed) < redialPause {
		return nil, l.dialErr
	}
	dialCtx, cancel := context.WithTimeout(ctx, max(timeout, minDialTimeout))
	defer cancel()
	rw, err := l.open(dialCtx)
	if ctx.Err() != nil {
		if err == nil {
			_ = rw.Close()
		}
		return nil, ctx.Err() // says nothing about the device
	}
	l.dialErr, l.dialed = err, time.Now()
	if err != nil {
		return nil, err
	}
	c = newConn(rw)
	l.unsettled = false
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.closed {
		_ = c.Close()
		return nil, errClosed
	}
	l.conn = c
	return c, nil
}

// Do sends the request pdu to a unit and returns the pdu of the answer. It
// waits for earlier requests, then timeout for the answer; pause is the least
// time since the end of the request before.
func (l *Line) Do(ctx context.Context, unit byte, pdu []byte, timeout, pause time.Duration) ([]byte, error) {
	select {
	case l.turn <- struct{}{}:
		defer func() { <-l.turn }()
	case <-ctx.Done():
		return nil, notSentError{ctx.Err()}
	}
	c, err := l.connection(ctx, timeout)
	if err != nil {
		return nil, notSentError{fmt.Errorf("%w: %w", ErrNotConnected, err)}
	}
	if err := l.quiet(ctx, c, max(pause, l.gap)); err != nil {
		return nil, notSentError{err}
	}
	defer func() { l.last = time.Now() }()

	var frame []byte
	if l.rtu {
		frame = appendCRC(append([]byte{unit}, pdu...))
	} else {
		l.transaction++
		frame = binary.BigEndian.AppendUint16(nil, l.transaction)
		frame = append(frame, 0, 0)
		frame = binary.BigEndian.AppendUint16(frame, uint16(len(pdu)+1))
		frame = append(append(frame, unit), pdu...)
	}
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	answer, err := l.exchange(ctx, c, frame, timer.C)
	if err != nil {
		// What belongs to this request may still arrive.
		if l.serial && !errors.Is(err, errClosed) && !isGone(c) {
			l.unsettled = true
		} else {
			l.drop()
		}
	}
	return answer, err
}

func isGone(c *conn) bool {
	select {
	case <-c.gone:
		return true
	default:
		return false
	}
}

// quiet waits until the last request is pause ago and throws away what came
// since.
func (l *Line) quiet(ctx context.Context, c *conn, pause time.Duration) error {
	wait := max(0, pause-time.Since(l.last))
	if l.unsettled {
		wait = max(wait, settle)
	}
	if wait > 0 {
		timer := time.NewTimer(wait)
		defer timer.Stop()
		limit := time.After(wait + 10*settle) // for a line that is never silent
		for waiting := true; waiting; {
			select {
			case <-c.in:
				if l.unsettled {
					timer.Reset(wait)
				}
			case <-timer.C:
				waiting = false
			case <-limit:
				waiting = false
			case <-c.gone:
				waiting = false
			case <-ctx.Done():
				return ctx.Err()
			}
		}
	}
	l.unsettled = false
	for {
		select {
		case <-c.in:
		default:
			return nil
		}
	}
}

func (l *Line) exchange(ctx context.Context, c *conn, frame []byte, timeout <-chan time.Time) ([]byte, error) {
	written := make(chan error, 1)
	go func() {
		n, err := c.Write(frame)
		if err == nil && n < len(frame) {
			err = io.ErrShortWrite
		}
		written <- err
	}()
	var buf []byte
	for {
		select {
		case err := <-written:
			if err != nil {
				return nil, err
			}
			written = nil
		case data := <-c.in:
			buf = append(buf, data...)
			for {
				answer, rest, err := l.parse(buf, frame)
				if answer != nil || err != nil {
					return answer, err
				}
				if len(rest) == len(buf) {
					break
				}
				buf = rest
			}
		case <-c.gone:
			return nil, fmt.Errorf("%w: %w", errClosed, c.err)
		case <-timeout:
			return nil, ErrNoAnswer
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
}

// parse takes the answer to the frame sent from the start of buf. rest is
// shorter than buf if it skipped the answer to an earlier request.
func (l *Line) parse(buf, sent []byte) (pdu, rest []byte, err error) {
	if l.rtu {
		n, err := rtuLength(buf)
		if n == 0 || err != nil {
			return nil, buf, err
		}
		if len(buf) < n {
			return nil, buf, nil
		}
		frame := buf[:n]
		if crc(frame[:n-2]) != binary.LittleEndian.Uint16(frame[n-2:]) {
			return nil, buf, fmt.Errorf("%w: wrong checksum", ErrDamaged)
		}
		if frame[0] != sent[0] || frame[1]&0x7f != sent[1] {
			return nil, buf[n:], nil
		}
		return frame[1 : n-2], nil, nil
	}
	if len(buf) < 7 {
		return nil, buf, nil
	}
	size := int(binary.BigEndian.Uint16(buf[4:]))
	if buf[2] != 0 || buf[3] != 0 || size < 3 || size > 254 {
		return nil, buf, fmt.Errorf("%w: this is not Modbus TCP", ErrDamaged)
	}
	if len(buf) < 6+size {
		return nil, buf, nil
	}
	if buf[0] != sent[0] || buf[1] != sent[1] {
		return nil, buf[6+size:], nil
	}
	return buf[7 : 6+size], nil, nil
}

// rtuLength is the length of the RTU answer that begins with buf, 0 if buf is
// too short to tell.
func rtuLength(buf []byte) (int, error) {
	if len(buf) < 3 {
		return 0, nil
	}
	switch fn := buf[1]; {
	case fn&0x80 != 0:
		return 5, nil
	case fn >= readCoils && fn <= readInput:
		return 5 + int(buf[2]), nil
	case fn == writeCoil || fn == writeRegister || fn == writeCoils || fn == writeRegisters:
		return 8, nil
	case fn == maskWrite:
		return 10, nil
	}
	return 0, fmt.Errorf("%w: unknown function %d", ErrDamaged, buf[1])
}

func crc(data []byte) uint16 {
	sum := uint16(0xffff)
	for _, b := range data {
		sum ^= uint16(b)
		for range 8 {
			if sum&1 != 0 {
				sum = sum>>1 ^ 0xa001
			} else {
				sum >>= 1
			}
		}
	}
	return sum
}

func appendCRC(frame []byte) []byte { return binary.LittleEndian.AppendUint16(frame, crc(frame)) }
