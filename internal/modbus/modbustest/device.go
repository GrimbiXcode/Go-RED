// Package modbustest is a Modbus device for tests.
package modbustest

import (
	"encoding/binary"
	"io"
	"net"
	"sync"
	"testing"
	"time"
)

// Device answers requests from its memory.
type Device struct {
	mu       sync.Mutex
	regs     map[string]map[int]uint16 // by area; bits are 0 or 1
	requests []Request
	answer   func(Request) Answer
	rtu      bool
	conns    map[net.Conn]bool
	accepted int
	addr     *net.TCPAddr
}

// Request is what the device received.
type Request struct {
	Unit     byte
	Function byte
	Address  int
	Number   int // the count or the value
}

// Answer changes how a request is answered.
type Answer struct {
	Exception byte
	Delay     time.Duration
	Silent    bool // no answer at all
	Hangup    bool // the connection ends instead
	Damaged   bool
}

// New starts a device; rtu selects RTU frames instead of Modbus TCP.
func New(t testing.TB, rtu bool) *Device {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	d := &Device{rtu: rtu, regs: map[string]map[int]uint16{}, conns: map[net.Conn]bool{}, addr: ln.Addr().(*net.TCPAddr)}
	for _, area := range []string{"holding", "input", "coil", "discrete"} {
		d.regs[area] = map[int]uint16{}
	}
	t.Cleanup(func() { _ = ln.Close(); d.Disconnect() })
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			d.mu.Lock()
			d.conns[conn] = true
			d.accepted++
			d.mu.Unlock()
			go d.serve(conn)
		}
	}()
	return d
}

// Address is the host:port of the device, Port its port.
func (d *Device) Address() string { return d.addr.String() }

// Port: see Address.
func (d *Device) Port() int { return d.addr.Port }

// Set writes values into the memory.
func (d *Device) Set(area string, address int, values ...uint16) {
	d.mu.Lock()
	defer d.mu.Unlock()
	for i, v := range values {
		d.regs[area][address+i] = v
	}
}

// Get reads count values from the memory.
func (d *Device) Get(area string, address, count int) []uint16 {
	d.mu.Lock()
	defer d.mu.Unlock()
	values := make([]uint16, count)
	for i := range values {
		values[i] = d.regs[area][address+i]
	}
	return values
}

// OnRequest has f decide about every request; nil answers all.
func (d *Device) OnRequest(f func(Request) Answer) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.answer = f
}

// Requests returns what came since the last call.
func (d *Device) Requests() []Request {
	d.mu.Lock()
	defer d.mu.Unlock()
	r := d.requests
	d.requests = nil
	return r
}

// Accepted is the number of connections so far.
func (d *Device) Accepted() int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.accepted
}

// Disconnect ends all connections.
func (d *Device) Disconnect() {
	d.mu.Lock()
	defer d.mu.Unlock()
	for c := range d.conns {
		_ = c.Close()
		delete(d.conns, c)
	}
}

func (d *Device) serve(conn net.Conn) {
	defer conn.Close()
	for {
		head, unit, pdu, err := d.next(conn)
		if err != nil {
			return
		}
		r := Request{Unit: unit, Function: pdu[0], Address: int(binary.BigEndian.Uint16(pdu[1:])), Number: int(binary.BigEndian.Uint16(pdu[3:]))}
		d.mu.Lock()
		d.requests = append(d.requests, r)
		var how Answer
		if d.answer != nil {
			how = d.answer(r)
		}
		var answer []byte
		if how.Exception != 0 {
			answer = []byte{pdu[0] | 0x80, how.Exception}
		} else {
			answer = d.handle(pdu)
		}
		d.mu.Unlock()
		if how.Hangup {
			return
		}
		if how.Silent {
			continue
		}
		var frame []byte
		if d.rtu {
			frame = append([]byte{unit}, answer...)
			frame = binary.LittleEndian.AppendUint16(frame, checksum(frame))
		} else {
			frame = binary.BigEndian.AppendUint16(append([]byte{}, head[:4]...), uint16(len(answer)+1))
			frame = append(append(frame, unit), answer...)
		}
		if how.Damaged {
			frame[2] ^= 0x55
			frame[len(frame)-1] ^= 0x55
		}
		time.Sleep(how.Delay)
		// In two parts, as it comes from a slow line.
		_, _ = conn.Write(frame[:3])
		time.Sleep(100 * time.Microsecond)
		if _, err := conn.Write(frame[3:]); err != nil {
			return
		}
	}
}

func (d *Device) next(conn net.Conn) (head []byte, unit byte, pdu []byte, err error) {
	if !d.rtu {
		head = make([]byte, 7)
		if _, err = io.ReadFull(conn, head); err != nil {
			return
		}
		pdu = make([]byte, binary.BigEndian.Uint16(head[4:])-1)
		_, err = io.ReadFull(conn, pdu)
		return head, head[6], pdu, err
	}
	frame := make([]byte, 8, 300)
	if _, err = io.ReadFull(conn, frame); err != nil {
		return
	}
	more := 0
	switch frame[1] {
	case 15, 16:
		more = int(frame[6]) + 1
	case 22:
		more = 2
	}
	rest := make([]byte, more)
	if _, err = io.ReadFull(conn, rest); err != nil {
		return
	}
	frame = append(frame, rest...)
	n := len(frame) - 2
	if checksum(frame[:n]) != binary.LittleEndian.Uint16(frame[n:]) {
		return nil, 0, nil, io.ErrUnexpectedEOF
	}
	return nil, frame[0], frame[1:n], nil
}

func (d *Device) handle(pdu []byte) []byte {
	address, number := int(binary.BigEndian.Uint16(pdu[1:])), int(binary.BigEndian.Uint16(pdu[3:]))
	switch fn := pdu[0]; fn {
	case 1, 2:
		area := map[byte]string{1: "coil", 2: "discrete"}[fn]
		data := make([]byte, (number+7)/8)
		for i := range number {
			data[i/8] |= byte(d.regs[area][address+i]) << (i % 8)
		}
		return append([]byte{fn, byte(len(data))}, data...)
	case 3, 4:
		area := map[byte]string{3: "holding", 4: "input"}[fn]
		out := []byte{fn, byte(2 * number)}
		for i := range number {
			out = binary.BigEndian.AppendUint16(out, d.regs[area][address+i])
		}
		return out
	case 5:
		d.regs["coil"][address] = uint16(number >> 15)
		return pdu
	case 6:
		d.regs["holding"][address] = uint16(number)
		return pdu
	case 15:
		for i := range number {
			d.regs["coil"][address+i] = uint16(pdu[6+i/8] >> (i % 8) & 1)
		}
		return pdu[:5]
	case 16:
		for i := range number {
			d.regs["holding"][address+i] = binary.BigEndian.Uint16(pdu[6+2*i:])
		}
		return pdu[:5]
	case 22:
		and, or := uint16(number), binary.BigEndian.Uint16(pdu[5:])
		d.regs["holding"][address] = d.regs["holding"][address]&and | or&^and
		return pdu
	}
	return []byte{pdu[0] | 0x80, 1}
}

// checksum computes the CRC by a table of nibbles, another way than the code
// under test.
func checksum(data []byte) uint16 {
	table := [16]uint16{0x0000, 0xcc01, 0xd801, 0x1400, 0xf001, 0x3c00, 0x2800, 0xe401, 0xa001, 0x6c00, 0x7800, 0xb401, 0x5000, 0x9c01, 0x8801, 0x4400}
	sum := uint16(0xffff)
	for _, b := range data {
		sum = table[(b^byte(sum))&15] ^ sum>>4
		sum = table[(b>>4^byte(sum))&15] ^ sum>>4
	}
	return sum
}
