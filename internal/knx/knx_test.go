package knx_test

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/net/ipv4"

	"github.com/GrimbiXcode/Go-RED/internal/knx"
	"github.com/GrimbiXcode/Go-RED/internal/knx/knxtest"
)

var everywhere = knx.Guard{
	Dial: func(ctx context.Context, network, address string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, network, address)
	},
	Resolve: func(_ context.Context, address string) (netip.AddrPort, error) { return netip.ParseAddrPort(address) },
}

type ear struct {
	sync.Mutex
	events []knx.Event
	states []error
}

func (e *ear) event(x knx.Event) { e.Lock(); defer e.Unlock(); e.events = append(e.events, x) }
func (e *ear) state(err error)   { e.Lock(); defer e.Unlock(); e.states = append(e.states, err) }
func (e *ear) heard() []knx.Event {
	e.Lock()
	defer e.Unlock()
	return append([]knx.Event(nil), e.events...)
}
func (e *ear) last() (err error, known bool) {
	e.Lock()
	defer e.Unlock()
	if len(e.states) == 0 {
		return nil, false
	}
	return e.states[len(e.states)-1], true
}

func start(t *testing.T, s knx.Settings) (*knx.Client, *ear) {
	c, e := knx.NewClient(s, everywhere), &ear{}
	t.Cleanup(c.Close)
	c.Listen(e.event, e.state)
	return c, e
}

func eventually(t *testing.T, what func() bool, why string) {
	t.Helper()
	require.Eventually(t, what, 3*time.Second, time.Millisecond, why)
}

func TestTunnel(t *testing.T) {
	knx.Hurry(t)
	for _, way := range []string{knx.TunnelUDP, knx.TunnelTCP} {
		t.Run(way, func(t *testing.T) {
			g := knxtest.New(t)
			g.Answer(0x0a03, 0, 0, 0x0c, 0x33)
			g.Answer(0x0a04, 0, 1)
			c, e := start(t, knx.Settings{Way: way, Address: g.Addr()})

			d, err := c.Read(t.Context(), 0x0a03, time.Second)
			require.NoError(t, err)
			assert.Equal(t, bytes(0x0c, 0x33), d)
			d, err = c.Read(t.Context(), 0x0a04, time.Second)
			require.NoError(t, err)
			assert.Equal(t, small(1), d)
			_, err = c.Read(t.Context(), 0x0a05, 30*time.Millisecond)
			assert.ErrorIs(t, err, knx.ErrNoAnswer)

			require.NoError(t, c.Send(t.Context(), knx.Event{Group: 0x0a05, Kind: knx.Write, Data: small(1)}))
			require.NoError(t, c.Send(t.Context(), knx.Event{Group: 0x0a05, Kind: knx.Write, Data: bytes(7)}))
			assert.Equal(t, []knxtest.Telegram{{Group: 0x0a03, Data: []byte{0, 0}}, {Group: 0x0a04, Data: []byte{0, 0}}, {Group: 0x0a05, Data: []byte{0, 0}}, {Group: 0x0a05, Data: []byte{0, 0x81}}, {Group: 0x0a05, Data: []byte{0, 0x80, 7}}}, g.Telegrams())

			g.Telegram(0x1102, 0x0b01, 0, 0x81)
			g.Telegram(0x1102, 0x0b01, 0, 0)
			eventually(t, func() bool { return len(e.heard()) == 4 }, "two answers and two telegrams")
			assert.Equal(t, []knx.Event{{Group: 0x0b01, Source: 0x1102, Kind: knx.Write, Data: small(1)}, {Group: 0x0b01, Source: 0x1102, Kind: knx.Read}}, e.heard()[2:])

			c.Close()
			assert.False(t, g.Connected(), "the connection is given back")
			assert.Error(t, c.Send(t.Context(), knx.Event{Group: 1, Kind: knx.Read}))
		})
	}
}

func TestLostConfirmationsAndRepeatedPackets(t *testing.T) {
	knx.Hurry(t)
	g := knxtest.New(t)
	c, e := start(t, knx.Settings{Way: knx.TunnelUDP, Address: g.Addr()})
	send := func(v uint8) error {
		return c.Send(t.Context(), knx.Event{Group: 1, Kind: knx.Write, Data: small(v)})
	}
	require.NoError(t, send(1))
	g.DropConfirmations(1)
	require.NoError(t, send(2))
	assert.Len(t, g.Telegrams(), 2, "the gateway takes a repeated packet once")
	g.Repeat(2)
	g.Telegram(1, 2, 0, 0x81)
	g.Telegram(1, 3, 0, 0x81)
	eventually(t, func() bool { return len(e.heard()) >= 2 }, "")
	time.Sleep(20 * time.Millisecond)
	assert.Len(t, e.heard(), 2, "and so does the client")
	g.Repeat(1)

	g.DropConfirmations(2)
	assert.Error(t, send(3), "it is not known if it got there")
	eventually(t, func() bool { return send(4) == nil }, "a new connection")
}

func TestTheBusDoesNotTakeIt(t *testing.T) {
	knx.Hurry(t)
	g := knxtest.New(t)
	c, _ := start(t, knx.Settings{Way: knx.TunnelUDP, Address: g.Addr()})
	g.Refuse(true)
	assert.ErrorIs(t, c.Send(t.Context(), knx.Event{Group: 1, Kind: knx.Write}), knx.ErrNotTaken)
	g.Refuse(false)
	assert.NoError(t, c.Send(t.Context(), knx.Event{Group: 1, Kind: knx.Write}))
	assert.Equal(t, 1, g.Services(0x0205), "this is no reason to connect again")
}

func TestOutages(t *testing.T) {
	knx.Hurry(t)
	knx.Heartbeat(t, 20*time.Millisecond)
	g := knxtest.New(t)
	g.Full(true)
	c, e := start(t, knx.Settings{Way: knx.TunnelUDP, Address: g.Addr(), NAT: true})
	eventually(t, func() bool { _, known := e.last(); return known }, "")
	err, _ := e.last()
	assert.ErrorIs(t, err, knx.ErrNotConnected)
	assert.ErrorContains(t, err, "all its connections are in use")
	assert.ErrorContains(t, c.Send(t.Context(), knx.Event{Group: 1, Kind: knx.Write}), "all its connections are in use")
	up := func() bool { err, _ := e.last(); return err == nil }
	down := func() bool { return !up() }
	g.Full(false)
	eventually(t, up, "")
	eventually(t, func() bool { return g.Services(0x0207) > 2 }, "heartbeats")

	g.Hangup()
	eventually(t, down, "")
	eventually(t, up, "again")

	g.Silence(true)
	eventually(t, down, "nobody answers the heartbeats")
	g.Silence(false)
	g.Hangup() // it has forgotten the client
	eventually(t, up, "again")
	g.Telegram(1, 2, 0, 0x81)
	eventually(t, func() bool { return len(e.heard()) == 1 }, "")
}

// The same problem has the same text, so that nodes report it once.
func TestAGatewayThatIsNotThere(t *testing.T) {
	knx.Hurry(t)
	_, e := start(t, knx.Settings{Way: knx.TunnelUDP, Address: netip.AddrPortFrom(netip.MustParseAddr("127.0.0.1"), freePort(t)).String()})
	eventually(t, func() bool { e.Lock(); defer e.Unlock(); return len(e.states) > 2 }, "")
	assert.Equal(t, e.states[0].Error(), e.states[1].Error())
	assert.NotContains(t, e.states[0].Error(), "127.0.0.1:")
}

func TestCancellation(t *testing.T) {
	g := knxtest.New(t)
	g.Silence(true)
	c, _ := start(t, knx.Settings{Way: knx.TunnelUDP, Address: g.Addr()})
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Millisecond)
	defer cancel()
	at := time.Now()
	_, err := c.Read(ctx, 1, time.Minute)
	assert.ErrorIs(t, err, context.DeadlineExceeded)
	c.Close()
	assert.Less(t, time.Since(at), time.Second)
}

func TestGuard(t *testing.T) {
	knx.Hurry(t)
	no := errors.New("not released")
	for _, way := range []string{knx.TunnelUDP, knx.TunnelTCP, knx.Routing} {
		c := knx.NewClient(knx.Settings{Way: way, Address: "224.0.23.12:3671", Source: 1}, knx.Guard{
			Dial:    func(context.Context, string, string) (net.Conn, error) { return nil, no },
			Resolve: func(context.Context, string) (netip.AddrPort, error) { return netip.AddrPort{}, no },
		})
		assert.ErrorIs(t, c.Send(t.Context(), knx.Event{Group: 1, Kind: knx.Write}), no, way)
		c.Close()
	}
}

func TestStrangePackets(t *testing.T) {
	knx.Hurry(t)
	g := knxtest.New(t)
	_, e := start(t, knx.Settings{Way: knx.TunnelTCP, Address: g.Addr()})
	eventually(t, g.Connected, "")
	g.Raw(0x29)
	g.Raw(0x29, 200, 0)
	g.Raw(0x2b, 0, 1, 2, 3)
	g.Raw(0x29, 0, 0xbc, 0xe0, 1, 1, 0, 1, 9, 0, 0x81)       // says it is longer
	g.Raw(0x29, 0, 0xbc, 0x60, 1, 1, 0x11, 1, 1, 0, 0x81)    // to a device
	g.Raw(0x29, 0, 0xbc, 0xe0, 1, 1, 0, 1, 1, 2, 0x81)       // another service
	g.Raw(0x29, 2, 9, 9, 0xbc, 0xe0, 1, 1, 0, 1, 1, 0, 0x81) // with additional information
	eventually(t, func() bool { return len(e.heard()) > 0 }, "")
	assert.Equal(t, []knx.Event{{Group: 1, Source: 0x0101, Kind: knx.Write, Data: small(1)}}, e.heard())
}

func TestRouting(t *testing.T) {
	knx.Hurry(t)
	port := freePort(t)
	settings := func(source knx.Individual) knx.Settings {
		return knx.Settings{Way: knx.Routing, Address: netip.AddrPortFrom(netip.MustParseAddr(knx.Multicast), port).String(), Source: source, Interface: "lo"}
	}
	a, heardA := start(t, settings(1))
	b, heardB := start(t, settings(2))
	if err := a.Send(t.Context(), knx.Event{Group: 5, Kind: knx.Write, Data: small(1)}); err != nil {
		t.Skipf("no multicast here: %v", err)
	}
	eventually(t, func() bool {
		_ = a.Send(t.Context(), knx.Event{Group: 5, Kind: knx.Write, Data: small(1)})
		return len(heardB.heard()) > 0
	}, "")
	assert.Equal(t, knx.Event{Group: 5, Source: 1, Kind: knx.Write, Data: small(1)}, heardB.heard()[0])
	assert.Empty(t, heardA.heard(), "nobody hears itself")

	at := time.Now()
	for range 6 {
		require.NoError(t, a.Send(t.Context(), knx.Event{Group: 6, Kind: knx.Write, Data: bytes(1, 2)}))
	}
	assert.Greater(t, time.Since(at), 90*time.Millisecond, "50 telegrams per second at most")
	sent := func() (n int) {
		for _, e := range heardB.heard() {
			if e.Group == 6 {
				n++
			}
		}
		return
	}
	eventually(t, func() bool { return sent() == 6 }, "")

	// A router that has too much to do says how long to wait.
	conn, err := net.ListenUDP("udp4", nil)
	require.NoError(t, err)
	defer conn.Close()
	lo, err := net.InterfaceByName("lo")
	require.NoError(t, err)
	require.NoError(t, ipv4.NewPacketConn(conn).SetMulticastInterface(lo))
	_, err = conn.WriteTo([]byte{6, 0x10, 5, 0x32, 0, 12, 6, 0, 0, 200, 0, 0}, net.UDPAddrFromAddrPort(netip.MustParseAddrPort(settings(1).Address)))
	require.NoError(t, err)
	time.Sleep(30 * time.Millisecond)
	at = time.Now()
	require.NoError(t, b.Send(t.Context(), knx.Event{Group: 7, Kind: knx.Read}))
	assert.Greater(t, time.Since(at), 100*time.Millisecond)
}

func freePort(t *testing.T) uint16 {
	conn, err := net.ListenPacket("udp4", "127.0.0.1:0")
	require.NoError(t, err)
	defer conn.Close()
	return uint16(conn.LocalAddr().(*net.UDPAddr).Port)
}
