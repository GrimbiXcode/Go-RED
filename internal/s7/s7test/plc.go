// Package s7test is an S7 controller for tests.
package s7test

import (
	"bufio"
	"encoding/binary"
	"io"
	"net"
	"sync"
	"testing"
	"time"
)

// Request is what the controller received.
type Request struct {
	Write bool
	Items int
}

// Answer changes how a request is answered.
type Answer struct {
	Error  uint16 // class and code of the whole request
	Item   byte   // code of every item, 0 for what fits
	Silent bool
	Delay  time.Duration
	Hangup bool // after the request was carried out
	Raw    []byte
}

// PLC answers requests from its memory.
type PLC struct {
	mu       sync.Mutex
	pdu      int
	tsap     uint16 // of the CPU; 0 takes any
	blocks   map[int][]byte
	memory   map[byte][]byte
	requests []Request
	largest  int
	answer   func(Request) Answer
	conns    map[net.Conn]bool
	accepted int
	addr     *net.TCPAddr
}

// New starts a controller with a PDU of this size.
func New(t testing.TB, pdu int) *PLC {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	p := &PLC{pdu: pdu, blocks: map[int][]byte{}, conns: map[net.Conn]bool{}, addr: ln.Addr().(*net.TCPAddr),
		memory: map[byte][]byte{0x81: make([]byte, 128), 0x82: make([]byte, 128), 0x83: make([]byte, 256)}}
	t.Cleanup(func() { _ = ln.Close(); p.Disconnect() })
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			p.mu.Lock()
			p.conns[conn] = true
			p.accepted++
			p.mu.Unlock()
			go p.serve(conn)
		}
	}()
	return p
}

// Port is where the controller listens on 127.0.0.1.
func (p *PLC) Port() int { return p.addr.Port }

// Addr is Port with the address.
func (p *PLC) Addr() string { return p.addr.String() }

// SetBlock creates or replaces a data block.
func (p *PLC) SetBlock(db int, data []byte) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.blocks[db] = append([]byte(nil), data...)
}

// Block returns what a data block holds.
func (p *PLC) Block(db int) []byte {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]byte(nil), p.blocks[db]...)
}

// Set changes bytes of an area (0x81 inputs, 0x82 outputs, 0x83 memory).
func (p *PLC) Set(area byte, at int, data ...byte) {
	p.mu.Lock()
	defer p.mu.Unlock()
	copy(p.memory[area][at:], data)
}

// Get returns a byte of an area.
func (p *PLC) Get(area byte, at int) byte {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.memory[area][at]
}

// OnlyTSAP makes the controller hang up on connections to another one.
func (p *PLC) OnlyTSAP(tsap uint16) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.tsap = tsap
}

// OnRequest decides about the answers from now on.
func (p *PLC) OnRequest(answer func(Request) Answer) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.answer = answer
}

// Requests are those since the last call.
func (p *PLC) Requests() []Request {
	p.mu.Lock()
	defer p.mu.Unlock()
	r := p.requests
	p.requests = nil
	return r
}

// Accepted is the number of connections so far, Largest the size of the
// largest PDU in either direction.
func (p *PLC) Accepted() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.accepted
}

// Largest: see Accepted.
func (p *PLC) Largest() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.largest
}

// Disconnect ends all connections.
func (p *PLC) Disconnect() {
	p.mu.Lock()
	defer p.mu.Unlock()
	for c := range p.conns {
		_ = c.Close()
	}
}

func (p *PLC) serve(conn net.Conn) {
	defer func() {
		_ = conn.Close()
		p.mu.Lock()
		delete(p.conns, conn)
		p.mu.Unlock()
	}()
	r := bufio.NewReader(conn)
	for {
		head := make([]byte, 5)
		if _, err := io.ReadFull(r, head); err != nil {
			return
		}
		body := make([]byte, int(binary.BigEndian.Uint16(head[2:]))-5)
		if _, err := io.ReadFull(r, body); err != nil {
			return
		}
		if body[0] == 0xe0 {
			p.mu.Lock()
			tsap := p.tsap
			p.mu.Unlock()
			if tsap != 0 && binary.BigEndian.Uint16(body[15:]) != tsap {
				return
			}
			if send(conn, append([]byte{head[4], 0xd0, 0, 1, 0, 1}, body[5:]...)) != nil {
				return
			}
			continue
		}
		pdu, delay, hangup := p.handle(body[2:])
		time.Sleep(delay)
		if hangup {
			return
		}
		if pdu != nil && send(conn, append([]byte{2, 0xf0, 0x80}, pdu...)) != nil {
			return
		}
	}
}

func send(conn net.Conn, data []byte) error {
	_, err := conn.Write(append(binary.BigEndian.AppendUint16([]byte{3, 0}, uint16(4+len(data))), data...))
	return err
}

func reply(job []byte, code uint16, param, data []byte) []byte {
	out := []byte{0x32, 3, 0, 0, job[4], job[5]}
	for _, n := range []int{len(param), len(data), int(code)} {
		out = binary.BigEndian.AppendUint16(out, uint16(n))
	}
	return append(append(out, param...), data...)
}

func (p *PLC) handle(job []byte) (pdu []byte, delay time.Duration, hangup bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	size := int(binary.BigEndian.Uint16(job[6:]))
	param, data := job[10:10+size], job[10+size:]
	if param[0] == 0xf0 {
		offered := int(binary.BigEndian.Uint16(param[6:]))
		return reply(job, 0, binary.BigEndian.AppendUint16([]byte{0xf0, 0, 0, 1, 0, 1}, uint16(min(p.pdu, offered))), nil), 0, false
	}
	request := Request{Write: param[0] == 5, Items: int(param[1])}
	p.requests = append(p.requests, request)
	var a Answer
	if p.answer != nil {
		a = p.answer(request)
	}
	switch {
	case a.Silent:
		return nil, a.Delay, false
	case a.Raw != nil:
		return a.Raw, a.Delay, false
	case a.Error != 0:
		return reply(job, a.Error, nil, nil), a.Delay, false
	case len(job) > p.pdu:
		return reply(job, 0x8500, nil, nil), a.Delay, false
	}
	var out []byte
	for i, item := 0, param[2:]; i < request.Items; i, item = i+1, item[12:] {
		bits := item[3] == 1
		count := int(binary.BigEndian.Uint16(item[4:]))
		at := int(item[9])<<16 | int(item[10])<<8 | int(item[11])
		memory, there := p.memory[item[8]], true
		if item[8] == 0x84 {
			memory, there = p.blocks[int(binary.BigEndian.Uint16(item[6:]))]
		}
		code := a.Item
		switch {
		case code != 0:
		case !there:
			code = 0x0a
		case at/8+count > len(memory):
			code = 0x05
		}
		if request.Write {
			n := int(binary.BigEndian.Uint16(data[2:]))
			if data[1] == 4 {
				n /= 8
			}
			if code == 0 {
				code = 0xff
				if bits {
					memory[at/8] = memory[at/8]&^(1<<(at%8)) | data[4]<<(at%8)
				} else {
					copy(memory[at/8:], data[4:4+n])
				}
			}
			out = append(out, code)
			data = data[min(len(data), 4+n+n&1):]
			continue
		}
		if code != 0 {
			out = append(out, code, 0, 0, 0)
			continue
		}
		out = binary.BigEndian.AppendUint16(append(out, 0xff, 4), uint16(8*count))
		out = append(out, memory[at/8:at/8+count]...)
		if count&1 == 1 && i < request.Items-1 {
			out = append(out, 0)
		}
	}
	pdu = reply(job, 0, []byte{param[0], param[1]}, out)
	p.largest = max(p.largest, len(pdu), len(job))
	return pdu, a.Delay, a.Hangup
}
