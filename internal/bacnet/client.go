// Package bacnet reads and writes the values of BACnet/IP devices. The
// protocol itself is github.com/otfabric/go-bacnet; this package adds what
// flows need: sockets that nodes share and that open when they are needed,
// devices that are found by their number, and plain values.
package bacnet

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"sync"
	"time"

	lib "github.com/otfabric/go-bacnet"
	"github.com/otfabric/go-bacnet/bip"
	"github.com/otfabric/go-bacnet/client"
)

// DefaultPort is the UDP port of BACnet/IP (0xBAC0).
const DefaultPort = bip.DefaultPort

var (
	// ErrNoAnswer is returned when a device did not answer in time.
	ErrNoAnswer = errors.New("no answer")
	// ErrNotFound is returned when no device with the number answered.
	ErrNotFound = errors.New("the device was not found")
	// ErrPort is returned when the UDP port cannot be used.
	ErrPort = errors.New("the UDP port cannot be used")
)

// Settings are how this computer takes part in BACnet. Nodes with equal ones
// can share a Client.
type Settings struct {
	Port      int           // UDP port here, and that of broadcasts; 0: any free one here
	Interface string        // for broadcasts, all if empty
	BBMD      string        // host:port of a BBMD to register with, or empty
	Timeout   time.Duration // for one try
	Retries   int           // of reads, after the first try
}

// Guard decides where a Client may send to.
type Guard struct {
	// Check returns an error for a host:port that is not allowed.
	Check func(address string) error
	// Resolve finds an allowed address of a host:port.
	Resolve func(ctx context.Context, address string) (netip.AddrPort, error)
}

// listen opens the socket. Tests replace it.
var listen = bip.ListenUDP

// Client is a BACnet client on one UDP port. The port is opened for the
// first request.
type Client struct {
	settings Settings
	guard    Guard

	mu       sync.Mutex
	client   *client.Client
	closed   bool
	resolved map[netip.AddrPort]bool // allowed by their names
}

// NewClient returns a Client. Close it.
func NewClient(s Settings, guard Guard) *Client {
	return &Client{settings: s, guard: guard, resolved: map[netip.AddrPort]bool{}}
}

// broadcast is the address that has to be allowed for broadcasts.
func (s Settings) broadcast() netip.AddrPort {
	port := s.Port
	if port == 0 {
		port = DefaultPort
	}
	return netip.AddrPortFrom(netip.AddrFrom4([4]byte{255, 255, 255, 255}), uint16(port))
}

// Broadcast is the host:port that has to be allowed for finding devices: the
// BBMD, or that of all computers nearby.
func (s Settings) Broadcast() string {
	if s.BBMD != "" {
		return s.BBMD
	}
	return s.broadcast().String()
}

// get opens the port if it is not open.
func (c *Client) get(ctx context.Context) (*client.Client, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return nil, net.ErrClosed
	}
	if c.client != nil {
		return c.client, nil
	}
	options := []client.Option{client.WithTransactionOptions(c.settings.Timeout, c.settings.Retries, c.settings.Timeout), client.WithCloseTimeout(time.Second)}
	if c.settings.BBMD != "" {
		at, err := c.guard.Resolve(ctx, c.settings.BBMD)
		if err != nil {
			return nil, fmt.Errorf("the BBMD: %w", err)
		}
		c.resolved[at] = true
		options = append(options, client.WithForeignDevice(client.ForeignDeviceConfig{BBMD: bip.NewEndpoint(at)}))
	}
	transport, err := listen(bip.UDPConfig{Port: int(c.settings.broadcast().Port()), LocalAddr: fmt.Sprintf(":%d", c.settings.Port), Interface: c.settings.Interface})
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrPort, err)
	}
	made, err := client.New(append(options, client.WithTransport(&guarded{Transport: transport, c: c}))...)
	if err != nil {
		return nil, err
	}
	c.client = made
	return made, nil
}

// Close closes the port.
func (c *Client) Close() {
	c.mu.Lock()
	open := c.client
	c.client, c.closed = nil, true
	c.mu.Unlock()
	if open != nil {
		_ = open.Close()
	}
}

// guarded sends only where the client may. This is the one place all
// packets go through, also answers and those to devices that announced
// themselves.
type guarded struct {
	bip.Transport
	c *Client
}

func (g *guarded) Send(ctx context.Context, p bip.OutboundPacket) error {
	to := p.Destination.Addr
	if p.Broadcast {
		to = g.c.settings.broadcast()
	}
	if err := g.c.check(to); err != nil {
		return fmt.Errorf("%s: %w", to, err)
	}
	return g.Transport.Send(ctx, p)
}

func (c *Client) check(to netip.AddrPort) error {
	c.mu.Lock()
	known := c.resolved[to]
	c.mu.Unlock()
	if known {
		return nil
	}
	return c.guard.Check(to.String())
}

// registered waits until broadcasts go out through the BBMD, if there is
// one.
func (c *Client) registered(ctx context.Context, open *client.Client) error {
	if c.settings.BBMD == "" || open.ForeignDeviceRegistered() {
		return nil
	}
	wait, cancel := context.WithTimeout(ctx, c.settings.Timeout)
	defer cancel()
	if err := open.WaitForeignDeviceRegistered(wait); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return fmt.Errorf("%w from the BBMD %s", ErrNoAnswer, c.settings.BBMD)
	}
	return nil
}

// Found is a device that announced itself.
type Found struct {
	ID      uint32
	Address string // host:port of the device, or of the router to it
	Network uint16 // behind the router, else 0
	MAC     string // there
	Vendor  uint16
	MaxAPDU uint16
}

// Discover asks all devices with numbers from low to high to announce
// themselves and collects the answers for the time window.
func (c *Client) Discover(ctx context.Context, low, high uint32, window time.Duration) ([]Found, error) {
	open, err := c.get(ctx)
	if err == nil {
		err = c.registered(ctx, open)
	}
	if err != nil {
		return nil, err
	}
	options := client.DiscoveryOptions{Window: window}
	if low > 0 || high < lib.WildcardInstance {
		options.LowLimit, options.HighLimit = &low, &high
	}
	seen, err := open.Discover(ctx, options)
	if err != nil {
		return nil, plain(err)
	}
	found := make([]Found, 0, len(seen))
	for _, d := range seen {
		if d.Instance < low || d.Instance > high {
			continue
		}
		target := d.Target()
		f := Found{ID: d.Instance, Address: target.Endpoint.Addr.String(), Vendor: d.Capabilities.VendorID.Value, MaxAPDU: d.Capabilities.MaxAPDUOr(0)}
		if target.Address.Scope() == lib.AddressRemoteStation {
			f.Network, f.MAC = target.Address.Network(), macText(target.Address.MAC().Bytes())
		}
		found = append(found, f)
	}
	return found, nil
}
