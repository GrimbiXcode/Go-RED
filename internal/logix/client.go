// Package logix is a client for Allen-Bradley Logix controllers of Rockwell
// Automation (ControlLogix, CompactLogix, Micro800), which speak EtherNet/IP
// on port 44818. It reads and writes tags by their names. It has its own
// implementation of the protocol because every connection must go through
// hostguard and every wait must end with its context.
package logix

import (
	"bufio"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"net"
	"os"
	"sync"
	"time"
)

var (
	// ErrNoAnswer is returned when a controller did not answer in time.
	ErrNoAnswer = errors.New("no answer")
	// ErrDamaged is returned for an answer that is not valid.
	ErrDamaged = errors.New("damaged answer")
	// ErrNotConnected is returned when there is no connection.
	ErrNotConnected = errors.New("not connected")
	errClosed       = errors.New("the connection was closed")
)

// notSentError marks errors after which the controller cannot have carried
// out a write.
type notSentError struct{ error }

func (e notSentError) Unwrap() error { return e.error }

// valueError marks errors that say nothing about the connection.
type valueError struct{ error }

func (e valueError) Unwrap() error { return e.error }

// Refusal is what a controller answers instead of carrying out a request.
type Refusal struct {
	Status   byte
	Extended uint16
}

const (
	statusMore        = 0x06 // not all of the data fitted
	statusUnsupported = 0x08
	statusTooLarge    = 0x11 // the answer
	statusEmbedded    = 0x1e // of a packet of requests, one or more failed
)

func (r Refusal) Error() string {
	text := map[Refusal]string{
		{0x01, 0x0100}: "the connection is in use", {0x01, 0x0113}: "the controller has no connection left",
		{0x01, 0x0204}: "nothing answers at the end of the route; check the slot", {0x01, 0x0311}: "the route names a port that does not exist",
		{0x01, 0x0312}: "there is nothing at this slot or address of the route", {0x01, 0x0315}: "the route is not valid; check the slot, or choose Micro800",
		{0xff, 0x2104}: "it is beyond the end of the tag", {0xff, 0x2105}: "it is beyond the end of the array", {0xff, 0x2107}: "the type does not match",
	}[r]
	if text == "" {
		text = map[byte]string{
			0x01: "the controller refused the connection", 0x02: "the controller has no resources left", 0x04: "there is no such tag", 0x05: "there is no such tag, or it is not visible from outside",
			0x07: "the connection was lost", statusUnsupported: "the controller does not support this", 0x0c: "the state of the controller does not allow it",
			0x0e: "it cannot be written", 0x0f: "the controller does not allow access to it", 0x10: "the state of the controller does not allow it",
			0x13: "the controller expected more data", 0x15: "the controller expected less data", 0x26: "there is no such tag",
		}[r.Status]
	}
	if text == "" {
		text = "the controller refused it"
	}
	if r.Extended != 0 {
		return fmt.Sprintf("%s (error %02X, %04X)", text, r.Status, r.Extended)
	}
	return fmt.Sprintf("%s (error %02X)", text, r.Status)
}

const (
	minDialTimeout = 3 * time.Second
	// redialPause is how long a failed connection attempt answers for the
	// requests after it.
	redialPause = time.Second
	// maxIdle is after how long without a request a connection is made anew:
	// the controller gives it up at some point, without a word.
	maxIdle = 20 * time.Second
	// byeTimeout is how long closing may take.
	byeTimeout = 200 * time.Millisecond

	headerSize = 24
	maxFrame   = 16 << 10

	largeSize, smallSize = 4000, 500 // of a request or an answer on a connection
)

// Commands of EtherNet/IP.
const (
	cmdRegister   = 0x65
	cmdUnregister = 0x66
	cmdUnlinked   = 0x6f // SendRRData
	cmdLinked     = 0x70 // SendUnitData
)

// Services of the controller.
const (
	svcMultiple     = 0x0a
	svcRead         = 0x4c
	svcWrite        = 0x4d
	svcModify       = 0x4e // of the connection manager: Forward Close
	svcReadPart     = 0x52
	svcWritePart    = 0x53
	svcConnect      = 0x54
	svcConnectLarge = 0x5b
)

var (
	toRouter  = []byte{0x20, 2, 0x24, 1}
	toManager = []byte{0x20, 6, 0x24, 1}
	le        = binary.LittleEndian
)

const vendor = 0x4752 // not one that is assigned

// Client is a connection to a controller. It carries one request at a time
// and connects when it is needed.
type Client struct {
	dial    func(ctx context.Context) (net.Conn, error)
	route   string // to the CPU, "" if it is the device itself
	single  bool   // no packets of requests
	timeout time.Duration
	serial  uint32

	turn    chan struct{} // held during a request; guards what follows
	number  uint16
	dialErr error
	dialed  time.Time

	mu     sync.Mutex
	conn   *conn
	closed bool
}

// NewClient returns a client that connects with dial. route is of Slot or
// ParseRoute, or empty for a Micro800; timeout is how long it waits for an
// answer.
func NewClient(dial func(ctx context.Context) (net.Conn, error), route string, timeout time.Duration) *Client {
	return &Client{dial: dial, route: route, single: route == "", timeout: timeout, serial: rand.Uint32(), turn: make(chan struct{}, 1)}
}

type message struct {
	command uint16
	session uint32
	status  uint32
	context [8]byte
	data    []byte
}

// conn is an open connection with the goroutine that reads from it.
type conn struct {
	net.Conn
	session uint32
	theirs  uint32 // ID of the connection for what goes to the controller
	number  uint16 // of the connection
	size    int    // of a request or an answer
	single  bool
	used    bool // it has answered a request
	last    time.Time
	idle    time.Duration
	types   map[string]kind

	in     chan message
	gone   chan struct{} // closed when nothing more can be read
	err    error         // set before gone is closed
	closed chan struct{}
	once   sync.Once
}

func newConn(nc net.Conn) *conn {
	c := &conn{Conn: nc, types: map[string]kind{}, in: make(chan message), gone: make(chan struct{}), closed: make(chan struct{})}
	go c.read()
	return c
}

func (c *conn) read() {
	defer close(c.gone)
	r := bufio.NewReader(c.Conn)
	for {
		m, err := readMessage(r)
		if err != nil {
			c.err = err
			return
		}
		select {
		case c.in <- m:
		case <-c.closed:
			c.err = errClosed
			return
		}
	}
}

func readMessage(r io.Reader) (m message, err error) {
	var head [headerSize]byte
	if _, err = io.ReadFull(r, head[:]); err != nil {
		return m, err
	}
	size := int(le.Uint16(head[2:]))
	m.command, m.session, m.status = le.Uint16(head[:]), le.Uint32(head[4:]), le.Uint32(head[8:])
	copy(m.context[:], head[12:])
	if size > maxFrame || m.command != cmdRegister && m.command != cmdUnlinked && m.command != cmdLinked {
		return m, fmt.Errorf("%w: this is not EtherNet/IP", ErrDamaged)
	}
	m.data = make([]byte, size)
	_, err = io.ReadFull(r, m.data)
	return m, err
}

func (c *conn) Close() error {
	c.once.Do(func() {
		close(c.closed)
		_ = c.Conn.Close()
	})
	return nil
}

// bye tells the controller that the connection is over, without waiting for
// its answer: it has only a few.
func (c *conn) bye(serial uint32) {
	if c.theirs != 0 {
		_ = c.SetWriteDeadline(time.Now().Add(byeTimeout))
		_, _ = c.Write(c.frame(cmdUnlinked, 0, unlinked(request(svcModify, toManager, c.closing(serial)))))
		_, _ = c.Write(c.frame(cmdUnregister, 0, nil))
	}
	_ = c.Close()
}

func (c *conn) closing(serial uint32) []byte {
	data := le.AppendUint16([]byte{0x0a, 0x0e}, c.number)
	data = le.AppendUint32(le.AppendUint16(data, vendor), serial)
	return append(append(data, byte(len(toRouter)/2), 0), toRouter...)
}

func (c *conn) frame(command, number uint16, data []byte) []byte {
	out := le.AppendUint16(le.AppendUint16(nil, command), uint16(len(data)))
	out = le.AppendUint32(le.AppendUint32(out, c.session), 0)
	out = le.AppendUint16(out, number)
	return append(append(out, make([]byte, 10)...), data...)
}

// request returns a request of the message router.
func request(service byte, path, data []byte) []byte {
	return append(append([]byte{service, byte(len(path) / 2)}, path...), data...)
}

// unlinked wraps a request that belongs to no connection, linked one of a
// connection.
func unlinked(req []byte) []byte {
	out := []byte{0, 0, 0, 0, 0, 0, 2, 0, 0, 0, 0, 0, 0xb2, 0}
	return append(le.AppendUint16(out, uint16(len(req))), req...)
}

func (c *conn) linked(number uint16, req []byte) []byte {
	out := le.AppendUint32([]byte{0, 0, 0, 0, 0, 0, 2, 0, 0xa1, 0, 4, 0}, c.theirs)
	out = le.AppendUint16(append(out, 0xb1, 0), uint16(2+len(req)))
	return append(le.AppendUint16(out, number), req...)
}

// item returns the data of the item with this type.
func item(data []byte, typ uint16) ([]byte, bool) {
	if len(data) < 8 {
		return nil, false
	}
	for data = data[8:]; len(data) >= 4; {
		size := 4 + int(le.Uint16(data[2:]))
		if len(data) < size {
			return nil, false
		}
		if le.Uint16(data) == typ {
			return data[4:size], true
		}
		data = data[size:]
	}
	return nil, false
}

// send writes frame and returns what comes next for which wanted is true.
func (c *conn) send(ctx context.Context, frame []byte, timeout time.Duration, wanted func(message) bool) (message, error) {
	stop := context.AfterFunc(ctx, func() { _ = c.Close() }) // also ends a write that hangs
	defer stop()
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	failed := func(err error) (message, error) {
		if ctx.Err() != nil {
			err = ctx.Err()
		}
		return message{}, err
	}
	_ = c.SetWriteDeadline(time.Now().Add(timeout))
	if _, err := c.Write(frame); err != nil {
		if errors.Is(err, os.ErrDeadlineExceeded) {
			return failed(ErrNoAnswer)
		}
		return failed(fmt.Errorf("%w: %w", errClosed, err))
	}
	for {
		select {
		case m := <-c.in:
			if !wanted(m) {
				continue
			}
			if m.status != 0 {
				return failed(fmt.Errorf("%w: the controller no longer knows it (status %X)", errClosed, m.status))
			}
			c.last = time.Now()
			return m, nil
		case <-c.gone:
			return failed(fmt.Errorf("%w: %w", errClosed, c.err))
		case <-timer.C:
			return failed(ErrNoAnswer)
		case <-ctx.Done():
			return failed(ctx.Err())
		}
	}
}

// Close ends the connection and every request on it.
func (c *Client) Close() {
	c.mu.Lock()
	c.closed = true
	c.mu.Unlock()
	c.drop(true)
}

func (c *Client) drop(politely bool) {
	c.mu.Lock()
	open := c.conn
	c.conn = nil
	c.mu.Unlock()
	switch {
	case open == nil:
	case politely:
		open.bye(c.serial)
	default:
		_ = open.Close()
	}
}

// connection returns the open connection or a new one.
func (c *Client) connection(ctx context.Context) (*conn, error) {
	c.mu.Lock()
	open, closed := c.conn, c.closed
	c.mu.Unlock()
	if closed {
		return nil, errClosed
	}
	if open != nil {
		select {
		case <-open.gone: // closed by the controller since the last request
			c.drop(false)
		default:
			if time.Since(open.last) < open.idle {
				return open, nil
			}
			c.drop(true)
		}
	}
	if c.dialErr != nil && time.Since(c.dialed) < redialPause {
		return nil, c.dialErr
	}
	open, err := c.connect(ctx)
	if ctx.Err() != nil {
		if err == nil {
			open.bye(c.serial)
		}
		return nil, ctx.Err() // says nothing about the controller
	}
	c.dialErr, c.dialed = err, time.Now()
	if err != nil {
		return nil, err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		_ = open.Close()
		return nil, errClosed
	}
	c.conn = open
	return open, nil
}

// connect opens a connection: TCP, a session with the device, then a
// connection to the CPU.
func (c *Client) connect(ctx context.Context) (*conn, error) {
	ctx, cancel := context.WithTimeoutCause(ctx, max(c.timeout, minDialTimeout), ErrNoAnswer)
	defer cancel()
	nc, err := c.dial(ctx)
	if err != nil {
		return nil, err
	}
	open := newConn(nc)
	m, err := open.send(ctx, open.frame(cmdRegister, 0, []byte{1, 0, 0, 0}), c.timeout, func(m message) bool { return m.command == cmdRegister })
	if err == nil {
		open.session = m.session
		// Large ones came with firmware 20 and need fewer requests.
		err = c.open(ctx, open, svcConnectLarge, largeSize)
		if refused := (Refusal{}); errors.As(err, &refused) {
			err = c.open(ctx, open, svcConnect, smallSize)
		}
	}
	if err != nil {
		_ = open.Close()
		if errors.Is(err, context.DeadlineExceeded) {
			err = context.Cause(ctx)
		}
		return nil, err
	}
	return open, nil
}

func (c *Client) open(ctx context.Context, open *conn, service byte, size int) error {
	const (
		interval = 2_000_000 // µs; with the factor it is how long the connection lasts without a request
		factor   = 32
	)
	open.number = uint16(rand.Uint32())
	data := le.AppendUint32([]byte{0x0a, 0x0e, 0, 0, 0, 0}, rand.Uint32()|1)
	data = le.AppendUint16(le.AppendUint16(data, open.number), vendor)
	data = append(le.AppendUint32(data, c.serial), 3, 0, 0, 0) // 3 stands for the factor
	for range 2 {
		data = le.AppendUint32(data, interval)
		if service == svcConnectLarge {
			data = le.AppendUint32(data, 0x4200<<16|uint32(size))
		} else {
			data = le.AppendUint16(data, 0x4200|uint16(size))
		}
	}
	path := append([]byte(c.route), toRouter...)
	data = append(append(data, 0xa3, byte(len(path)/2)), path...)
	answer, err := c.ask(ctx, open, cmdUnlinked, request(service, toManager, data))
	if err != nil {
		return err
	}
	if len(answer) < 20 {
		return fmt.Errorf("%w: it does not say how the connection is", ErrDamaged)
	}
	open.theirs, open.size, open.single = le.Uint32(answer), size-2, c.single
	open.idle = min(maxIdle, time.Duration(le.Uint32(answer[16:]))*time.Microsecond*factor/2)
	return nil
}

// reply is the answer to one request.
type reply struct {
	status Refusal
	data   []byte
}

func parseReply(service byte, data []byte) (reply, error) {
	if len(data) < 4 || len(data) < 4+2*int(data[3]) || data[0] != service|0x80 {
		return reply{}, fmt.Errorf("%w: it is no answer to the request", ErrDamaged)
	}
	r := reply{status: Refusal{Status: data[2]}, data: data[4+2*int(data[3]):]}
	if data[3] > 0 {
		r.status.Extended = le.Uint16(data[4:])
	}
	return r, nil
}

// exchange sends a request and returns its answer, which may be a refusal.
func (c *Client) exchange(ctx context.Context, open *conn, command uint16, req []byte) (reply, error) {
	c.number++
	number := c.number
	body, typ := unlinked(req), uint16(0xb2)
	if command == cmdLinked {
		body, typ = open.linked(number, req), 0xb1
	}
	var data []byte
	_, err := open.send(ctx, open.frame(command, number, body), c.timeout, func(m message) bool {
		if m.command != command {
			return false
		}
		if m.status != 0 {
			return true
		}
		var ok bool
		if data, ok = item(m.data, typ); !ok {
			return true
		}
		if command == cmdUnlinked {
			return le.Uint16(m.context[:]) == number
		}
		// The ID of the connection is not looked at: there is one only, and
		// some devices send the wrong one of the two.
		if len(data) < 2 || le.Uint16(data) != number {
			return false // of another request
		}
		data = data[2:]
		return true
	})
	if err != nil {
		return reply{}, err
	}
	return parseReply(req[0], data)
}

// ask is exchange with a refusal as error.
func (c *Client) ask(ctx context.Context, open *conn, command uint16, req []byte) ([]byte, error) {
	r, err := c.exchange(ctx, open, command, req)
	if err == nil && r.status.Status != 0 {
		err = r.status
	}
	return r.data, err
}

// job is a request to the CPU with the largest size its answer may have.
type job struct {
	request []byte
	answer  int
}

// all carries out jobs in their order, with as few packets as possible.
// Without err there is an answer to each; with it, to those it returns.
func (c *Client) all(ctx context.Context, open *conn, jobs []job) (replies []reply, err error) {
	for len(replies) < len(jobs) {
		left := jobs[len(replies):]
		n := 1
		if !open.single {
			n = pack(left, open.size)
		}
		if n > 1 {
			part, err := c.packet(ctx, open, left[:n])
			if err != nil {
				return replies, err
			}
			if part != nil {
				replies = append(replies, part...)
				continue
			}
			open.single = true // the controller has no packets
		}
		r, err := c.exchange(ctx, open, cmdLinked, left[0].request)
		if err != nil {
			return replies, err
		}
		open.used = true
		replies = append(replies, r)
	}
	return replies, nil
}

// pack returns how many of the jobs go into the next packet.
func pack(jobs []job, size int) int {
	ask, answer := 2+len(toRouter)+2, 4+2
	for n, j := range jobs {
		ask += 2 + len(j.request) + len(j.request)&1
		answer += 2 + j.answer + j.answer&1
		if ask > size || answer > size {
			return max(n, 1)
		}
	}
	return len(jobs)
}

// packet sends jobs as one request. It returns nothing if the controller
// does not know this.
func (c *Client) packet(ctx context.Context, open *conn, jobs []job) ([]reply, error) {
	data, at := le.AppendUint16(nil, uint16(len(jobs))), 2+2*len(jobs)
	for _, j := range jobs {
		data = le.AppendUint16(data, uint16(at))
		at += len(j.request) + len(j.request)&1
	}
	for _, j := range jobs {
		if data = append(data, j.request...); len(j.request)&1 == 1 {
			data = append(data, 0)
		}
	}
	r, err := c.exchange(ctx, open, cmdLinked, request(svcMultiple, toRouter, data))
	switch {
	case err != nil:
		return nil, err
	case r.status.Status == statusUnsupported:
		return nil, nil
	case r.status.Status == statusTooLarge:
		replies := make([]reply, len(jobs))
		for i := range replies {
			replies[i].status = r.status
		}
		return replies, nil
	case r.status.Status != 0 && r.status.Status != statusEmbedded:
		return nil, r.status
	}
	open.used = true
	d := r.data
	if len(d) < 2+2*len(jobs) || int(le.Uint16(d)) != len(jobs) {
		return nil, fmt.Errorf("%w: it does not have %d answers", ErrDamaged, len(jobs))
	}
	replies := make([]reply, len(jobs))
	for i, j := range jobs {
		from, to := int(le.Uint16(d[2+2*i:])), len(d)
		if i < len(jobs)-1 {
			to = int(le.Uint16(d[4+2*i:]))
		}
		if from < 2+2*len(jobs) || to < from || to > len(d) {
			return nil, fmt.Errorf("%w: its parts do not fit", ErrDamaged)
		}
		if replies[i], err = parseReply(j.request[0], d[from:to]); err != nil {
			return nil, err
		}
	}
	return replies, nil
}

// begin waits for the turn and returns the connection; end gives both back.
func (c *Client) begin(ctx context.Context) (open *conn, end func(error), err error) {
	select {
	case c.turn <- struct{}{}:
	case <-ctx.Done():
		return nil, nil, notSentError{ctx.Err()}
	}
	open, err = c.connection(ctx)
	if err != nil {
		<-c.turn
		return nil, nil, notSentError{fmt.Errorf("%w: %w", ErrNotConnected, err)}
	}
	return open, func(err error) {
		var refused Refusal
		var value valueError
		if err != nil && !errors.As(err, &refused) && !errors.As(err, &value) {
			c.drop(false) // the answer may still come and must not count for the next request
		}
		<-c.turn
	}, nil
}
