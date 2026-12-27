// Package s7 is a client for Siemens S7 controllers with the S7 protocol
// (ISO on TCP, port 102), as spoken by the S7-300, 400, 1200, 1500 and
// LOGO!. It has its own implementation of the protocol because every
// connection must go through hostguard and every wait must end with its
// context.
package s7

import (
	"bufio"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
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
	errRefused      = errors.New("the controller refused the connection; check rack and slot (or the TSAPs) and that it has a connection left")
)

// notSentError marks errors after which the controller cannot have carried
// out a write.
type notSentError struct{ error }

func (e notSentError) Unwrap() error { return e.error }

// Refusal is what a controller answers instead of carrying out a request:
// an error class and code.
type Refusal uint16

func (r Refusal) Error() string {
	text := "the controller refused the request"
	switch {
	case r == 0x8104:
		text = "the controller does not allow this access; an S7-1200 or S7-1500 needs PUT/GET communication permitted in its protection settings"
	case r == 0xd241, r == 0xd240:
		text = "the protection level of the controller does not allow this"
	case r>>8 == 0x85:
		text = "the controller does not accept a request of this size"
	}
	return fmt.Sprintf("%s (error %04X)", text, uint16(r))
}

// ItemError is why a controller did not read or write one value.
type ItemError byte

func (e ItemError) Error() string {
	text := map[ItemError]string{
		0x01: "a hardware fault", 0x03: "the controller does not allow access to it", 0x05: "the address is outside of the data block or area",
		0x06: "the controller does not support this type here", 0x07: "the length does not fit",
		0x0a: "it does not exist, or the data block has optimized access",
	}[e]
	if text == "" {
		text = "the controller refused it"
	}
	return fmt.Sprintf("%s (code %02X)", text, byte(e))
}

const (
	minDialTimeout = 3 * time.Second
	// redialPause is how long a failed connection attempt answers for the
	// requests after it.
	redialPause = time.Second

	wantPDU  = 960 // the largest a controller has
	minPDU   = 112
	maxFrame = 8192
	maxItems = 20 // in one request

	jobHeader = 10
	ackHeader = 12
	itemSize  = 12
	dataHead  = 4
)

// Client is a connection to a controller. It carries one request at a time
// and connects when it is needed.
type Client struct {
	dial          func(ctx context.Context) (net.Conn, error)
	local, remote uint16
	timeout       time.Duration

	turn    chan struct{} // held during a request; guards what follows
	ref     uint16
	dialErr error
	dialed  time.Time

	mu     sync.Mutex
	conn   *conn
	closed bool
}

// NewClient returns a client that connects with dial. local and remote are
// the TSAPs, which say what a connection is for and where it goes; timeout
// is how long it waits for an answer.
func NewClient(dial func(ctx context.Context) (net.Conn, error), local, remote uint16, timeout time.Duration) *Client {
	return &Client{dial: dial, local: local, remote: remote, timeout: timeout, turn: make(chan struct{}, 1)}
}

// Kinds of connections. A controller has a limited number of each.
const (
	AsPG    = 1 // programming device
	AsOP    = 2 // operator panel
	AsBasic = 3 // any other
)

// TSAP is the one of the CPU in a rack and slot.
func TSAP(kind, rack, slot int) uint16 { return uint16(kind<<8 | rack<<5 | slot) }

// message is what arrives in one piece: the type of the transport layer and
// the data of an S7 PDU.
type message struct {
	kind byte
	data []byte
}

const (
	cotpConnect = 0xe0
	cotpConfirm = 0xd0
	cotpData    = 0xf0
)

// conn is an open connection with the goroutine that reads from it.
type conn struct {
	net.Conn
	pdu    int
	used   bool // it has answered a request
	in     chan message
	gone   chan struct{} // closed when nothing more can be read
	err    error         // set before gone is closed
	closed chan struct{}
	once   sync.Once
}

func newConn(nc net.Conn) *conn {
	c := &conn{Conn: nc, in: make(chan message), gone: make(chan struct{}), closed: make(chan struct{})}
	go c.read()
	return c
}

func (c *conn) read() {
	defer close(c.gone)
	r := bufio.NewReader(c.Conn)
	var data []byte
	for {
		m, last, err := readFrame(r)
		if err == nil && len(data)+len(m.data) > maxFrame {
			err = fmt.Errorf("%w: it is too long", ErrDamaged)
		}
		if err != nil {
			c.err = err
			return
		}
		data = append(data, m.data...)
		if m.kind == cotpData && !last {
			continue
		}
		m.data, data = data, nil
		select {
		case c.in <- m:
		case <-c.closed:
			c.err = errClosed
			return
		}
	}
}

// readFrame reads one frame of the transport layer. last says that no more
// of the message follows.
func readFrame(r io.Reader) (m message, last bool, err error) {
	var head [5]byte // TPKT, then the length of the COTP header
	if _, err = io.ReadFull(r, head[:]); err != nil {
		return m, false, err
	}
	size, rest := int(binary.BigEndian.Uint16(head[2:])), int(head[4])
	if head[0] != 3 || size > maxFrame || rest < 2 || 5+rest > size {
		return m, false, fmt.Errorf("%w: this is not the S7 protocol", ErrDamaged)
	}
	body := make([]byte, size-5)
	if _, err = io.ReadFull(r, body); err != nil {
		return m, false, err
	}
	return message{kind: body[0] & 0xf0, data: body[rest:]}, body[1]&0x80 != 0, nil
}

func (c *conn) Close() error {
	c.once.Do(func() {
		close(c.closed)
		_ = c.Conn.Close()
	})
	return nil
}

func frameOf(cotp, data []byte) []byte {
	out := binary.BigEndian.AppendUint16([]byte{3, 0}, uint16(4+len(cotp)+len(data)))
	return append(append(out, cotp...), data...)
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
			if wanted(m) {
				return m, nil
			}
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
	open := c.conn
	c.conn, c.closed = nil, true
	c.mu.Unlock()
	if open != nil {
		_ = open.Close()
	}
}

func (c *Client) drop() {
	c.mu.Lock()
	open := c.conn
	c.conn = nil
	c.mu.Unlock()
	if open != nil {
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
			c.drop()
		default:
			return open, nil
		}
	}
	if c.dialErr != nil && time.Since(c.dialed) < redialPause {
		return nil, c.dialErr
	}
	open, err := c.connect(ctx)
	if ctx.Err() != nil {
		if err == nil {
			_ = open.Close()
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

// connect opens a connection: TCP, then the transport layer to the CPU, then
// the size of the requests.
func (c *Client) connect(ctx context.Context) (*conn, error) {
	ctx, cancel := context.WithTimeoutCause(ctx, max(c.timeout, minDialTimeout), ErrNoAnswer)
	defer cancel()
	nc, err := c.dial(ctx)
	if err != nil {
		return nil, err
	}
	open := newConn(nc)
	hello := []byte{17, cotpConnect, 0, 0, 0, 1, 0, 0xc0, 1, 10, 0xc1, 2, 0, 0, 0xc2, 2, 0, 0}
	binary.BigEndian.PutUint16(hello[12:], c.local)
	binary.BigEndian.PutUint16(hello[16:], c.remote)
	m, err := open.send(ctx, frameOf(hello, nil), c.timeout, func(message) bool { return true })
	if err == nil && m.kind != cotpConfirm || errors.Is(err, errClosed) && !errors.Is(err, ErrDamaged) {
		err = errRefused // most controllers just hang up
	}
	if err == nil {
		var param []byte
		param, _, err = c.exchange(ctx, open, []byte{0xf0, 0, 0, 1, 0, 1, wantPDU >> 8, wantPDU & 0xff}, nil)
		if err == nil {
			if len(param) != 8 || int(binary.BigEndian.Uint16(param[6:])) < minPDU {
				err = fmt.Errorf("%w: the controller names no size for requests", ErrDamaged)
			} else {
				open.pdu = min(int(binary.BigEndian.Uint16(param[6:])), wantPDU)
			}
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

// exchange sends a job and returns the parameters and data of its answer.
func (c *Client) exchange(ctx context.Context, open *conn, param, data []byte) (answer, values []byte, err error) {
	c.ref++
	ref := c.ref
	pdu := []byte{0x32, 1, 0, 0}
	for _, n := range []int{int(ref), len(param), len(data)} {
		pdu = binary.BigEndian.AppendUint16(pdu, uint16(n))
	}
	pdu = append(append(pdu, param...), data...)
	m, err := open.send(ctx, frameOf([]byte{2, cotpData, 0x80}, pdu), c.timeout, func(m message) bool {
		return m.kind != cotpData || len(m.data) < jobHeader || binary.BigEndian.Uint16(m.data[4:]) == ref
	})
	if err != nil {
		return nil, nil, err
	}
	d := m.data
	if m.kind != cotpData || len(d) < ackHeader || d[0] != 0x32 || d[1] != 2 && d[1] != 3 {
		return nil, nil, fmt.Errorf("%w: it is no answer to the request", ErrDamaged)
	}
	if code := Refusal(binary.BigEndian.Uint16(d[10:])); code != 0 {
		return nil, nil, code
	}
	params, size := int(binary.BigEndian.Uint16(d[6:])), int(binary.BigEndian.Uint16(d[8:]))
	if len(d) != ackHeader+params+size || params < 2 || d[ackHeader] != param[0] {
		return nil, nil, fmt.Errorf("%w: its parts do not fit", ErrDamaged)
	}
	return d[ackHeader : ackHeader+params], d[ackHeader+params:], nil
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
		if err != nil && !errors.As(err, &refused) {
			c.drop() // the answer may still come and must not count for the next request
		}
		<-c.turn
	}, nil
}

// Range is a number of bytes in a controller.
type Range struct {
	Area   Area
	DB     int
	Start  int
	Length int
}

// appendItem adds the address of what to read or write.
func (r Range) appendItem(param []byte, bit int) []byte {
	size, count, at := byte(2), r.Length, r.Start*8 // bytes
	if bit >= 0 {
		size, count, at = 1, 1, at+bit
	}
	param = append(param, 0x12, 10, 0x10, size)
	param = binary.BigEndian.AppendUint16(param, uint16(count))
	param = binary.BigEndian.AppendUint16(param, uint16(r.DB))
	return append(param, byte(r.Area), byte(at>>16), byte(at>>8), byte(at))
}

func even(n int) int { return n + n&1 }

// piece is a part of the range or item number of that fits into a request.
type piece struct {
	of, from int
	Range
}

// cut cuts r into pieces of up to most bytes.
func (r Range) cut(of, most int) (pieces []piece) {
	for from := 0; from < r.Length; from += most {
		part := r
		part.Start, part.Length = r.Start+from, min(most, r.Length-from)
		pieces = append(pieces, piece{of: of, from: from, Range: part})
	}
	return pieces
}

// pack returns how many of the pieces go into the next request. fixed and
// each are the bytes besides the values in the larger of request and answer.
func pack(pieces []piece, pdu, fixed, each int) int {
	n, size := 0, fixed
	for n < len(pieces) && n < maxItems {
		if size += each + even(pieces[n].Length); size > pdu {
			break
		}
		n++
	}
	return max(n, 1)
}

// read reads ranges. errs has those that the controller did not read; with
// err there is nothing.
func (c *Client) read(ctx context.Context, ranges []Range) (values [][]byte, errs []error, err error) {
	for attempt := 1; ; attempt++ {
		open, end, err := c.begin(ctx)
		if err != nil {
			return nil, nil, err
		}
		again := open.used && attempt == 1
		values, errs, err = c.readOn(ctx, open, ranges)
		end(err)
		// The controller may have closed a connection that was not used for
		// a while.
		if !again || !errors.Is(err, errClosed) || ctx.Err() != nil {
			return values, errs, err
		}
	}
}

func (c *Client) readOn(ctx context.Context, open *conn, ranges []Range) ([][]byte, []error, error) {
	values, errs := make([][]byte, len(ranges)), make([]error, len(ranges))
	var pieces []piece
	for i, r := range ranges {
		pieces = append(pieces, r.cut(i, (open.pdu-ackHeader-2-dataHead)&^1)...)
	}
	for len(pieces) > 0 {
		n := pack(pieces, open.pdu, ackHeader+2, dataHead)
		n = min(n, (open.pdu-jobHeader-2)/itemSize)
		param := []byte{4, byte(n)}
		for _, p := range pieces[:n] {
			param = p.appendItem(param, -1)
		}
		_, data, err := c.exchange(ctx, open, param, nil)
		if err != nil {
			return nil, nil, err
		}
		open.used = true
		for i, p := range pieces[:n] {
			if len(data) < dataHead {
				return nil, nil, fmt.Errorf("%w: a value is missing", ErrDamaged)
			}
			code, size := data[0], int(binary.BigEndian.Uint16(data[2:]))
			if data[1] >= 3 && data[1] <= 5 {
				size = (size + 7) / 8 // it is in bits
			}
			data = data[dataHead:]
			if code != 0xff {
				if errs[p.of] == nil {
					errs[p.of] = ItemError(code)
				}
				continue
			}
			if size != p.Length || len(data) < size {
				return nil, nil, fmt.Errorf("%w: %d bytes instead of %d", ErrDamaged, size, p.Length)
			}
			values[p.of] = append(values[p.of], data[:size]...)
			if data = data[size:]; size&1 == 1 && i < n-1 && len(data) > 0 {
				data = data[1:]
			}
		}
		pieces = pieces[n:]
	}
	return values, errs, nil
}

// ReadRange reads bytes, with as many requests as it takes.
func (c *Client) ReadRange(ctx context.Context, r Range) ([]byte, error) {
	if err := r.check(); err != nil {
		return nil, err
	}
	values, errs, err := c.read(ctx, []Range{r})
	if err == nil {
		err = errs[0]
	}
	if err != nil {
		return nil, err
	}
	return values[0], nil
}

func (r Range) check() error {
	if r.Length < 1 || r.Start < 0 || r.Start+r.Length > maxByte+1 {
		return fmt.Errorf("there are no %d bytes from address %d", r.Length, r.Start)
	}
	return nil
}

// WriteRange writes bytes. More than fit into one request are not written at
// the same moment.
func (c *Client) WriteRange(ctx context.Context, r Range, data []byte) error {
	r.Length = len(data)
	if err := r.check(); err != nil {
		return notSentError{err}
	}
	_, errs, err := c.write(ctx, []item{{Range: r, bit: -1, data: data}})
	if err == nil {
		err = errs[0]
	}
	return err
}

// item is a value to write: a number of bytes, or a bit if bit is not -1.
type item struct {
	Range
	bit  int
	data []byte
}

// write writes items in their order. done is how many the controller has
// confirmed, errs has those it refused. err is why it stopped before the end.
func (c *Client) write(ctx context.Context, items []item) (done int, errs []error, err error) {
	open, end, err := c.begin(ctx)
	if err != nil {
		return 0, nil, err
	}
	defer func() { end(err) }()
	errs = make([]error, len(items))
	var pieces []piece
	for i, it := range items {
		parts := it.cut(i, (open.pdu-jobHeader-2-itemSize-dataHead)&^1)
		// The head of a long text, with its length, comes last.
		for j := len(parts) - 1; j >= 0; j-- {
			pieces = append(pieces, parts[j])
		}
	}
	left := map[int]int{} // pieces not confirmed yet
	for _, p := range pieces {
		left[p.of]++
	}
	for len(pieces) > 0 {
		n := pack(pieces, open.pdu, jobHeader+2, itemSize+dataHead)
		param, data := []byte{5, byte(n)}, []byte(nil)
		for i, p := range pieces[:n] {
			it := items[p.of]
			param = p.appendItem(param, it.bit)
			kind, size := byte(4), 8*p.Length
			if it.bit >= 0 {
				kind, size = 3, 1
			}
			data = binary.BigEndian.AppendUint16(append(data, 0, kind), uint16(size))
			data = append(data, it.data[p.from:p.from+p.Length]...)
			if p.Length&1 == 1 && i < n-1 {
				data = append(data, 0)
			}
		}
		_, codes, err := c.exchange(ctx, open, param, data)
		var refused Refusal
		if err != nil && !errors.As(err, &refused) {
			return done, errs, fmt.Errorf("%w; the controller may have carried out the write", err)
		}
		if err != nil {
			return done, errs, err
		}
		open.used = true
		if len(codes) != n {
			return done, errs, fmt.Errorf("%w: it confirms %d values instead of %d; the controller may have carried out the write", ErrDamaged, len(codes), n)
		}
		for i, p := range pieces[:n] {
			if codes[i] != 0xff {
				if errs[p.of] == nil {
					errs[p.of] = ItemError(codes[i])
				}
				continue
			}
			if left[p.of]--; left[p.of] == 0 {
				done++
			}
		}
		pieces = pieces[n:]
	}
	return done, errs, nil
}
