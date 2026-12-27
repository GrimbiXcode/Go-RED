package knx

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"sync"
	"time"
)

// DefaultPort is the UDP and TCP port of KNXnet/IP.
const DefaultPort = 3671

// Multicast is the usual address of the routers.
const Multicast = "224.0.23.12"

// Ways to the bus.
const (
	TunnelUDP = "udp"
	TunnelTCP = "tcp"
	Routing   = "routing"
)

var (
	// ErrNotConnected is returned while there is no connection to the bus.
	ErrNotConnected = errors.New("not connected to KNX")
	// ErrNoAnswer is returned when no device answers a read.
	ErrNoAnswer = errors.New("no device answered")
	// ErrNotTaken is returned when no device has confirmed a telegram.
	ErrNotTaken = errors.New("no device on the bus has taken the telegram")
)

// Settings say how to get to the bus.
type Settings struct {
	Way       string     // TunnelUDP, TunnelTCP or Routing
	Address   string     // host:port of the gateway, or of the routers' group
	NAT       bool       // answers go to where the question came from
	Interface string     // for Routing; empty: the system decides
	Source    Individual // for Routing: the address of this program
}

// Guard connects and allows addresses.
type Guard struct {
	Dial    func(ctx context.Context, network, address string) (net.Conn, error)
	Resolve func(ctx context.Context, address string) (netip.AddrPort, error)
}

// Client keeps up a connection to the bus.
type Client struct {
	settings Settings
	guard    Guard
	stop     context.CancelFunc
	done     chan struct{}
	turn     chan struct{} // to send

	telling   sync.Mutex // so that states come in their order
	mu        sync.Mutex
	link      link
	err       error         // why there is no link; nil at the start
	changed   chan struct{} // closed when link or err change
	listeners map[int]listener
	next      int
}

type listener struct {
	event func(Event)
	state func(error)
}

// Times between two attempts to connect. Variables for the tests.
var (
	firstRetry = time.Second
	lastRetry  = 30 * time.Second
	maxWait    = 5 * time.Second // of a telegram for the connection
)

// NewClient returns a Client that connects at once. Close it.
func NewClient(s Settings, guard Guard) *Client {
	ctx, stop := context.WithCancel(context.Background())
	c := &Client{settings: s, guard: guard, stop: stop, done: make(chan struct{}), turn: make(chan struct{}, 1), changed: make(chan struct{}), listeners: map[int]listener{}}
	go c.run(ctx)
	return c
}

// Close ends the connection.
func (c *Client) Close() {
	c.stop()
	<-c.done
}

func (c *Client) connect(ctx context.Context) (link, error) {
	if c.settings.Way == Routing {
		at, err := c.guard.Resolve(ctx, c.settings.Address)
		if err != nil {
			return nil, err
		}
		return listenRouting(at, c.settings.Interface, c.settings.Source)
	}
	limited, cancel := context.WithTimeout(ctx, connectTimeout)
	defer cancel()
	conn, err := c.guard.Dial(limited, c.settings.Way, c.settings.Address)
	if err != nil {
		return nil, err
	}
	return dialTunnel(ctx, conn, c.settings.NAT)
}

func (c *Client) run(ctx context.Context) {
	defer close(c.done)
	retry := firstRetry
	for ctx.Err() == nil {
		link, err := c.connect(ctx)
		if err == nil {
			c.set(link, nil)
			started := time.Now()
			err = link.run(ctx, c.receive)
			c.set(nil, fmt.Errorf("%w: %w", ErrNotConnected, cause(err)))
			link.close()
			if time.Since(started) > lastRetry {
				retry = firstRetry
			}
		} else {
			c.set(nil, fmt.Errorf("%w: %w", ErrNotConnected, cause(err)))
		}
		select {
		case <-ctx.Done():
		case <-time.After(retry):
		}
		retry = min(2*retry, lastRetry)
	}
	c.set(nil, fmt.Errorf("%w: %w", ErrNotConnected, net.ErrClosed))
}

// cause leaves out the local port, which is another one each time: the same
// problem must have the same text.
func cause(err error) error {
	var op *net.OpError
	if errors.As(err, &op) {
		return op.Err
	}
	return err
}

func (c *Client) set(l link, err error) {
	c.telling.Lock()
	defer c.telling.Unlock()
	c.mu.Lock()
	c.link, c.err = l, err
	close(c.changed)
	c.changed = make(chan struct{})
	all := c.all()
	c.mu.Unlock()
	for _, l := range all {
		l.state(err)
	}
}

func (c *Client) all() []listener {
	list := make([]listener, 0, len(c.listeners))
	for _, l := range c.listeners {
		list = append(list, l)
	}
	return list
}

func (c *Client) receive(e Event) {
	c.mu.Lock()
	all := c.all()
	c.mu.Unlock()
	for _, l := range all {
		l.event(e)
	}
}

// Listen calls event for every telegram of others, and state with nil after
// connecting and with an error when the connection is lost or not possible;
// also for how it is now, if that is known. Both must return at once.
func (c *Client) Listen(event func(Event), state func(error)) (stop func()) {
	c.telling.Lock()
	defer c.telling.Unlock()
	c.mu.Lock()
	id := c.next
	c.next++
	c.listeners[id] = listener{event, state}
	known, err := c.link != nil || c.err != nil, c.err
	c.mu.Unlock()
	if known {
		state(err)
	}
	return func() {
		c.mu.Lock()
		delete(c.listeners, id)
		c.mu.Unlock()
	}
}

// Send sends a telegram and returns when it is on the bus. Without a
// connection it waits for one for a while. A telegram is never sent twice.
func (c *Client) Send(ctx context.Context, e Event) error {
	select {
	case c.turn <- struct{}{}:
		defer func() { <-c.turn }()
	case <-ctx.Done():
		return ctx.Err()
	}
	limit := time.After(maxWait)
	for {
		c.mu.Lock()
		link, err, changed := c.link, c.err, c.changed
		c.mu.Unlock()
		if link != nil {
			return link.send(ctx, e)
		}
		select {
		case <-changed:
		case <-limit:
			if err == nil {
				err = ErrNotConnected
			}
			return err
		case <-c.done:
			return err
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

// Read asks for the value of a group address.
func (c *Client) Read(ctx context.Context, g Group, timeout time.Duration) (Data, error) {
	answer := make(chan Data, 1)
	defer c.Listen(func(e Event) {
		if e.Group == g && e.Kind == Response {
			put(answer, e.Data)
		}
	}, func(error) {})()
	if err := c.Send(ctx, Event{Group: g, Kind: Read}); err != nil {
		return Data{}, err
	}
	select {
	case d := <-answer:
		return d, nil
	case <-time.After(timeout):
		return Data{}, ErrNoAnswer
	case <-ctx.Done():
		return Data{}, ctx.Err()
	}
}
