package knx

import (
	"bufio"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"sync"
	"time"
)

// Times of the KNXnet/IP standard. Variables for the tests.
var (
	connectTimeout = 10 * time.Second
	ackTimeout     = time.Second
	confirmTimeout = 3 * time.Second
	heartbeat      = time.Minute
	stateTimeout   = 10 * time.Second
	leaveTimeout   = 500 * time.Millisecond
)

var errLost = errors.New("the gateway does not answer any more")

// refusals of a connection and of its use.
var refusals = map[byte]string{
	0x01: "it does not know this protocol", 0x02: "it does not know this version of the protocol",
	0x21: "it does not know this connection", 0x22: "it has no tunnelling",
	0x23: "it does not have what was asked for", 0x24: "all its connections are in use",
	0x25: "all its connections are in use", 0x26: "it has a problem with the connection",
	0x27: "it has a problem with the KNX bus", 0x28: "it does not let this address in", 0x29: "it has no tunnelling to the bus",
}

func refusal(code byte) error {
	if text, ok := refusals[code]; ok {
		return fmt.Errorf("the gateway refused it: %s", text)
	}
	return fmt.Errorf("the gateway refused it (0x%02x)", code)
}

// link is a connection to the bus.
type link interface {
	// send returns when the telegram is on the bus.
	send(ctx context.Context, e Event) error
	// run passes on telegrams until the connection ends.
	run(ctx context.Context, receive func(Event)) error
	// close ends the connection. Call it once, also if run has returned.
	close()
}

// confirmation says how it went with a telegram on the bus.
type confirmation struct {
	group Group
	kind  string
	ok    bool
}

// tunnel is a connection to a gateway.
type tunnel struct {
	conn    net.Conn
	reader  *bufio.Reader
	stream  bool // TCP: there are no confirmations of packets
	host    []byte
	channel byte
	number  byte // of the next packet; only send uses it

	writing sync.Mutex
	acks    chan [2]byte // number and status
	states  chan byte
	confirm chan confirmation
	left    chan struct{} // the gateway has confirmed the end
	gone    chan struct{} // run has returned
	broken  chan error    // what else ends the connection
	over    chan struct{} // nothing is received any more
}

// dialTunnel connects to a gateway.
func dialTunnel(ctx context.Context, conn net.Conn, nat bool) (_ *tunnel, err error) {
	t := &tunnel{conn: conn, reader: bufio.NewReaderSize(conn, maxPacket), host: []byte{8, 1, 0, 0, 0, 0, 0, 0}, acks: make(chan [2]byte, 8), states: make(chan byte, 8),
		confirm: make(chan confirmation, 8), left: make(chan struct{}, 1), gone: make(chan struct{}), broken: make(chan error, 1), over: make(chan struct{})}
	switch at := conn.LocalAddr().(type) {
	case *net.TCPAddr:
		t.stream, t.host[1] = true, 2
	case *net.UDPAddr:
		if ip := at.IP.To4(); ip != nil && !nat {
			copy(t.host[2:], ip)
			binary.BigEndian.PutUint16(t.host[6:], uint16(at.Port))
		}
	}
	defer func() {
		if err != nil {
			_ = conn.Close()
		}
	}()
	defer context.AfterFunc(ctx, func() { _ = conn.SetDeadline(time.Unix(1, 0)) })()
	_ = conn.SetDeadline(time.Now().Add(connectTimeout))
	body := append(append([]byte{}, t.host...), t.host...)
	if err := t.write(connectRequest, append(body, 4, 4, 2, 0)...); err != nil {
		return nil, err
	}
	for {
		service, body, err := t.read()
		if err != nil {
			var timeout net.Error
			if ctx.Err() != nil {
				err = ctx.Err()
			} else if errors.As(err, &timeout) && timeout.Timeout() {
				err = errors.New("the gateway does not answer")
			}
			return nil, err
		}
		if service != connectResponse || len(body) < 2 {
			continue
		}
		if body[1] != 0 {
			return nil, refusal(body[1])
		}
		t.channel = body[0]
		return t, conn.SetDeadline(time.Time{})
	}
}

func (t *tunnel) write(service uint16, body ...byte) error {
	t.writing.Lock()
	defer t.writing.Unlock()
	_ = t.conn.SetWriteDeadline(time.Now().Add(confirmTimeout))
	_, err := t.conn.Write(packet(service, body...))
	return err
}

// read returns the next packet that is one.
func (t *tunnel) read() (service uint16, body []byte, err error) {
	for {
		var b []byte
		if t.stream {
			head, err := t.reader.Peek(headerSize)
			if err != nil {
				return 0, nil, err
			}
			size := int(binary.BigEndian.Uint16(head[4:]))
			if head[0] != headerSize || size < headerSize || size > maxPacket {
				return 0, nil, errors.New("the gateway sends something else than KNXnet/IP")
			}
			b = make([]byte, size)
			if _, err := io.ReadFull(t.reader, b); err != nil {
				return 0, nil, err
			}
		} else {
			b = make([]byte, maxPacket)
			n, err := t.conn.Read(b)
			if err != nil {
				return 0, nil, err
			}
			b = b[:n]
		}
		if service, body, err = unpack(b); err == nil {
			return service, body, nil
		}
	}
}

// run implements link.
func (t *tunnel) run(ctx context.Context, receive func(Event)) error {
	defer close(t.gone)
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	ended := make(chan error, 1)
	go func() {
		ended <- t.receive(receive)
		close(t.over)
	}()
	var alive sync.WaitGroup
	alive.Go(func() { t.keepAlive(ctx) })
	defer alive.Wait()
	defer cancel()
	select {
	case err := <-ended:
		return err
	case err := <-t.broken:
		return err
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (t *tunnel) fail(err error) error {
	select {
	case t.broken <- err:
	default:
	}
	return err
}

func (t *tunnel) receive(receive func(Event)) error {
	next, started := byte(0), false
	for {
		service, body, err := t.read()
		if err != nil {
			return err
		}
		switch {
		case service == disconnectRequest && len(body) >= 1 && body[0] == t.channel:
			_ = t.write(disconnectResponse, t.channel, 0)
			return errors.New("the gateway has ended the connection")
		case service == disconnectResponse && len(body) >= 1 && body[0] == t.channel:
			put(t.left, struct{}{})
		case service == stateResponse && len(body) >= 2 && body[0] == t.channel:
			put(t.states, body[1])
		case service == tunnelAck && len(body) >= 4 && body[1] == t.channel:
			put(t.acks, [2]byte{body[2], body[3]})
		case service == tunnelRequest && len(body) > 4 && body[1] == t.channel:
			if !t.stream {
				// The gateway repeats what is not confirmed; the one before
				// comes again if the confirmation was lost.
				if number := body[2]; number != next && (!started || number != next-1) {
					continue
				} else {
					_ = t.write(tunnelAck, 4, t.channel, number, 0)
					if number != next {
						continue
					}
				}
				next, started = next+1, true
			}
			code, e, failed, ok := parse(body[4:])
			switch {
			case code == dataConfirm:
				put(t.confirm, confirmation{e.Group, e.Kind, !failed})
			case ok && code == dataIndication:
				receive(e)
			}
		}
	}
}

// put does not wait: nobody may want it any more.
func put[T any](c chan T, v T) {
	select {
	case c <- v:
	default:
	}
}

func drain[T any](c chan T) {
	for {
		select {
		case <-c:
		default:
			return
		}
	}
}

func (t *tunnel) keepAlive(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case <-time.After(heartbeat):
		}
		err := errLost
		for range 4 { // once and three times more
			drain(t.states)
			if t.write(stateRequest, append([]byte{t.channel, 0}, t.host...)...) != nil {
				break
			}
			select {
			case status := <-t.states:
				if err = nil; status != 0 {
					err = refusal(status)
				}
			case <-time.After(stateTimeout):
				continue
			case <-ctx.Done():
				return
			}
			if err == nil {
				break
			}
		}
		if err != nil {
			_ = t.fail(err)
			return
		}
	}
}

// send implements link. One call at a time.
func (t *tunnel) send(ctx context.Context, e Event) error {
	drain(t.acks)
	drain(t.confirm)
	body := append([]byte{4, t.channel, t.number, 0}, message(dataRequest, e)...)
	number := t.number
	t.number++
	if t.stream {
		if err := t.write(tunnelRequest, body...); err != nil {
			return t.fail(err)
		}
	} else if err := t.sendConfirmed(body, number); err != nil {
		return t.fail(err)
	}
	limit := time.After(confirmTimeout)
	for {
		select {
		case c := <-t.confirm:
			if c.group != e.Group || c.kind != e.Kind {
				continue // late, of one that was given up
			}
			if !c.ok {
				return ErrNotTaken
			}
			return nil
		case <-limit:
			return errors.New("the gateway does not say if the telegram reached the bus")
		case <-t.gone:
			return errLost
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

// sendConfirmed sends a packet, and once more if the gateway does not
// confirm it. It knows by the number if it has the packet already. The
// context has no say here, because the numbers must stay right.
func (t *tunnel) sendConfirmed(body []byte, number byte) error {
	for range 2 {
		if err := t.write(tunnelRequest, body...); err != nil {
			return err
		}
		limit := time.After(ackTimeout)
		for waiting := true; waiting; {
			select {
			case ack := <-t.acks:
				if ack[0] != number {
					continue
				}
				if ack[1] != 0 {
					return refusal(ack[1])
				}
				return nil
			case <-limit:
				waiting = false
			case <-t.gone:
				return errLost
			}
		}
	}
	return errLost
}

// close implements link: it gives the connection back, because a gateway has
// only a few.
func (t *tunnel) close() {
	if t.write(disconnectRequest, append([]byte{t.channel, 0}, t.host...)...) == nil {
		select {
		case <-t.left:
		case <-t.over:
		case <-time.After(leaveTimeout):
		}
	}
	_ = t.conn.Close()
	<-t.over
}
