// Package knxtest has a KNXnet/IP gateway for tests, with a bus of values
// behind it.
package knxtest

import (
	"encoding/binary"
	"io"
	"net"
	"slices"
	"strconv"
	"sync"
	"testing"

	"github.com/stretchr/testify/require"
)

// Telegram is what a client has sent to the bus: the APCI and the value in
// one, as in the telegram.
type Telegram struct {
	Group uint16
	Data  []byte // 0x00 0x80 is a write of 0
}

// Gateway has one connection for a client.
type Gateway struct {
	port   int
	packet net.PacketConn
	listen net.Listener

	mu        sync.Mutex
	values    map[uint16][]byte // answers to reads, as in Telegram, by group
	telegrams []Telegram
	services  []uint16
	client    func([]byte) // sends to the client; nil without one
	peer      string
	number    byte // of the next packet to the client
	expected  byte // of the client's next packet
	silent    bool
	full      bool
	refuse    bool // the bus does
	drop      int  // so many confirmations of packets
	answers   int  // so many times each packet goes to the client
}

const channel = 7

// New starts a gateway on UDP and TCP.
func New(t testing.TB) *Gateway {
	g := &Gateway{values: map[uint16][]byte{}, answers: 1}
	var err error
	g.listen, err = net.Listen("tcp4", "127.0.0.1:0")
	require.NoError(t, err)
	g.port = g.listen.Addr().(*net.TCPAddr).Port
	g.packet, err = net.ListenPacket("udp4", g.Addr())
	require.NoError(t, err)
	t.Cleanup(func() { _ = g.packet.Close(); _ = g.listen.Close() })
	go func() {
		b := make([]byte, 2048)
		for {
			n, from, err := g.packet.ReadFrom(b)
			if err != nil {
				return
			}
			g.handle(slices.Clone(b[:n]), from.String(), false, func(b []byte) { _, _ = g.packet.WriteTo(b, from) })
		}
	}()
	go func() {
		for {
			conn, err := g.listen.Accept()
			if err != nil {
				return
			}
			go func() {
				defer conn.Close()
				for {
					head := make([]byte, 6)
					if _, err := io.ReadFull(conn, head); err != nil {
						return
					}
					b := append(head, make([]byte, binary.BigEndian.Uint16(head[4:])-6)...)
					if _, err := io.ReadFull(conn, b[6:]); err != nil {
						return
					}
					g.handle(b, conn.RemoteAddr().String(), true, func(b []byte) { _, _ = conn.Write(b) })
				}
			}()
		}
	}()
	return g
}

// Addr is the host:port.
func (g *Gateway) Addr() string { return net.JoinHostPort("127.0.0.1", strconv.Itoa(g.port)) }

// Port is that of Addr.
func (g *Gateway) Port() int { return g.port }

func (g *Gateway) with(f func()) { g.mu.Lock(); defer g.mu.Unlock(); f() }

// Silence keeps the gateway from answering anything.
func (g *Gateway) Silence(on bool) { g.with(func() { g.silent = on }) }

// Full refuses connections.
func (g *Gateway) Full(on bool) { g.with(func() { g.full = on }) }

// Refuse has the bus not take telegrams.
func (g *Gateway) Refuse(on bool) { g.with(func() { g.refuse = on }) }

// DropConfirmations loses the next n confirmations of packets.
func (g *Gateway) DropConfirmations(n int) { g.with(func() { g.drop = n }) }

// Repeat sends each packet to the client n times.
func (g *Gateway) Repeat(n int) { g.with(func() { g.answers = n }) }

// Answer has a device answer reads of a group with a value: the second byte
// has the small value, further ones a longer value.
func (g *Gateway) Answer(group uint16, value ...byte) {
	g.with(func() { g.values[group] = value })
}

// Telegrams returns what the client has sent to the bus since the last call.
func (g *Gateway) Telegrams() (list []Telegram) {
	g.with(func() { list, g.telegrams = g.telegrams, nil })
	return
}

// Connected reports whether a client is connected.
func (g *Gateway) Connected() (yes bool) {
	g.with(func() { yes = g.client != nil })
	return
}

// Services returns how often a packet of this kind has come.
func (g *Gateway) Services(service uint16) (n int) {
	g.with(func() {
		for _, s := range g.services {
			if s == service {
				n++
			}
		}
	})
	return
}

// Telegram sends one of another device to the client.
func (g *Gateway) Telegram(source, group uint16, data ...byte) {
	g.with(func() { g.tunnel(0x29, 0xbc, source, group, data) })
}

// Raw sends any cEMI message to the client.
func (g *Gateway) Raw(message ...byte) { g.with(func() { g.raw(message) }) }

// Hangup ends the connection.
func (g *Gateway) Hangup() {
	g.with(func() {
		if g.client != nil {
			g.client(pack(0x0209, channel, 0, 8, 1, 0, 0, 0, 0, 0, 0))
			g.client = nil
		}
	})
}

func pack(service uint16, body ...byte) []byte {
	b := binary.BigEndian.AppendUint16([]byte{6, 0x10}, service)
	return append(binary.BigEndian.AppendUint16(b, uint16(6+len(body))), body...)
}

func (g *Gateway) tunnel(code, control byte, source, group uint16, data []byte) {
	b := binary.BigEndian.AppendUint16([]byte{code, 0, control, 0xe0}, source)
	b = binary.BigEndian.AppendUint16(b, group)
	g.raw(append(append(b, byte(len(data)-1)), data...))
}

func (g *Gateway) raw(message []byte) {
	if g.client == nil || g.silent {
		return
	}
	for range g.answers {
		g.client(pack(0x0420, append([]byte{4, channel, g.number, 0}, message...)...))
	}
	g.number++
}

func (g *Gateway) handle(b []byte, from string, stream bool, send func([]byte)) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.silent || len(b) < 8 {
		return
	}
	service, body := binary.BigEndian.Uint16(b[2:]), b[6:]
	g.services = append(g.services, service)
	switch service {
	case 0x0205:
		if g.full || g.client != nil {
			send(pack(0x0206, 0, 0x24))
			return
		}
		g.client, g.peer, g.number, g.expected = send, from, 0, 0
		send(pack(0x0206, channel, 0, 8, 1, 127, 0, 0, 1, 0, 0, 4, 4, 0x11, 0x0a))
		return
	}
	if g.peer != from {
		return
	}
	switch service {
	case 0x0207:
		send(pack(0x0208, channel, 0))
	case 0x0209:
		send(pack(0x020a, channel, 0))
		g.client = nil
	case 0x0420:
		number, m := body[2], body[4:]
		if !stream {
			if number != g.expected && number != g.expected-1 {
				return
			}
			if g.drop > 0 {
				g.drop--
			} else {
				send(pack(0x0421, 4, channel, number, 0))
			}
			if number != g.expected {
				return
			}
		}
		g.expected++
		group, data := binary.BigEndian.Uint16(m[6:]), m[9:]
		control := byte(0xbc)
		if g.refuse {
			control |= 1
		}
		g.tunnel(0x2e, control, 0x110a, group, data)
		if g.refuse {
			return
		}
		g.telegrams = append(g.telegrams, Telegram{group, slices.Clone(data)})
		if value, ok := g.values[group]; ok && data[0] == 0 && data[1] == 0 {
			answer := slices.Clone(value)
			answer[1] |= 0x40
			g.tunnel(0x29, 0xbc, 0x1105, group, answer)
		}
	}
}
