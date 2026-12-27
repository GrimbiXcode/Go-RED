package knx

import (
	"context"
	"encoding/binary"
	"fmt"
	"log/slog"
	"net"
	"net/netip"
	"sync"
	"time"

	"golang.org/x/net/ipv4"
)

const (
	// pause between two telegrams; the standard allows 50 per second.
	pause   = 20 * time.Millisecond
	hops    = 16
	maxBusy = time.Minute
)

// router exchanges telegrams with all routers of the network.
type router struct {
	in     *net.UDPConn
	out    *net.UDPConn
	to     *net.UDPAddr
	source Individual

	mu   sync.Mutex
	free time.Time // when the next telegram may go
}

func listenRouting(group netip.AddrPort, name string, source Individual) (*router, error) {
	if !group.Addr().Is4() || !group.Addr().IsMulticast() {
		return nil, fmt.Errorf("%s is not a multicast address", group)
	}
	var through *net.Interface
	if name != "" {
		var err error
		if through, err = net.InterfaceByName(name); err != nil {
			return nil, fmt.Errorf("the network interface %q: %w", name, err)
		}
	}
	r := &router{to: net.UDPAddrFromAddrPort(group), source: source}
	var err error
	if r.in, err = net.ListenMulticastUDP("udp4", through, r.to); err != nil {
		return nil, err
	}
	if r.out, err = net.ListenUDP("udp4", nil); err != nil {
		_ = r.in.Close()
		return nil, err
	}
	p := ipv4.NewPacketConn(r.out)
	if through != nil {
		err = p.SetMulticastInterface(through)
	}
	if err == nil {
		err = p.SetMulticastTTL(hops)
	}
	if err == nil {
		// Other programs on this computer take part, too.
		err = p.SetMulticastLoopback(true)
	}
	if err != nil {
		r.close()
		return nil, err
	}
	return r, nil
}

// run implements link.
func (r *router) run(ctx context.Context, receive func(Event)) error {
	defer context.AfterFunc(ctx, func() { _ = r.in.SetReadDeadline(time.Unix(1, 0)) })()
	own := r.out.LocalAddr().(*net.UDPAddr).Port
	buffer := make([]byte, maxPacket)
	for {
		n, from, err := r.in.ReadFromUDPAddrPort(buffer)
		if err != nil {
			if ctx.Err() != nil {
				err = ctx.Err()
			}
			return err
		}
		service, body, err := unpack(buffer[:n])
		switch {
		case err != nil:
		case service == routingIndication:
			code, e, _, ok := parse(body)
			if mine := int(from.Port()) == own && e.Source == r.source; ok && code == dataIndication && !mine {
				receive(e)
			}
		case service == routingBusy && len(body) >= 4:
			r.wait(min(time.Duration(binary.BigEndian.Uint16(body[2:]))*time.Millisecond, maxBusy))
		case service == routingLost && len(body) >= 4:
			slog.Warn("knx: a router has lost telegrams", "router", from.Addr(), "count", binary.BigEndian.Uint16(body[2:]))
		}
	}
}

// wait keeps this program from sending for a while.
func (r *router) wait(d time.Duration) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if until := time.Now().Add(d); until.After(r.free) {
		r.free = until
	}
}

// send implements link.
func (r *router) send(ctx context.Context, e Event) error {
	for {
		r.mu.Lock()
		left := time.Until(r.free)
		r.mu.Unlock()
		if left <= 0 {
			break
		}
		select {
		case <-time.After(left):
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	e.Source = r.source
	r.wait(pause)
	_, err := r.out.WriteToUDP(packet(routingIndication, message(dataIndication, e)...), r.to)
	return err
}

// close implements link.
func (r *router) close() {
	_ = r.in.Close()
	_ = r.out.Close()
}
