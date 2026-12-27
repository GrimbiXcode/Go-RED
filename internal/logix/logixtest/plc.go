// Package logixtest is a Logix controller for tests.
package logixtest

import (
	"bufio"
	"encoding/binary"
	"io"
	"net"
	"strconv"
	"sync"
	"testing"
	"time"
)

var le = binary.LittleEndian

// Request is what the controller received on a connection.
type Request struct {
	Services []byte // more than one for a packet
}

// Has reports whether one of the services is among those.
func (r Request) Has(services ...byte) bool {
	for _, s := range r.Services {
		for _, want := range services {
			if s == want {
				return true
			}
		}
	}
	return false
}

// Answer changes how a request is answered.
type Answer struct {
	Status   byte // of every service, 0 for what fits
	Extended uint16
	Silent   bool
	Delay    time.Duration
	Hangup   bool // after the request was carried out
	Raw      []byte
}

// Tag is a tag or a member, with its whole path as name.
type Tag struct {
	Code   uint16 // 0x02a0 for a structure
	Handle uint16
	Size   int // of an element
	Data   []byte
}

// Options are what differs between controllers.
type Options struct {
	Route     string // to the CPU
	NoLarge   bool   // no Large Forward Open
	NoPackets bool   // no Multiple Service Packet
}

// PLC answers requests from its tags.
type PLC struct {
	options  Options
	mu       sync.Mutex
	tags     map[string]*Tag
	requests []Request
	answer   func(Request) Answer
	conns    map[net.Conn]bool
	accepted int
	open     int
	largest  int
	addr     *net.TCPAddr
}

// New starts a controller.
func New(t testing.TB, options Options) *PLC {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	p := &PLC{options: options, tags: map[string]*Tag{}, conns: map[net.Conn]bool{}, addr: ln.Addr().(*net.TCPAddr)}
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

// Set creates or replaces a tag.
func (p *PLC) Set(name string, code uint16, size int, data ...byte) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.tags[name] = &Tag{Code: code, Size: size, Data: data}
}

// SetStructure creates or replaces a structure.
func (p *PLC) SetStructure(name string, handle uint16, size int, data ...byte) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.tags[name] = &Tag{Code: 0x02a0, Handle: handle, Size: size, Data: data}
}

// Get returns the bytes of a tag.
func (p *PLC) Get(name string) []byte {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]byte(nil), p.tags[name].Data...)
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

// Accepted is the number of TCP connections so far.
func (p *PLC) Accepted() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.accepted
}

// Open is the number of connections to the CPU that were not closed.
func (p *PLC) Open() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.open
}

// Largest is the size of the largest request or answer on a connection.
func (p *PLC) Largest() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.largest
}

// Disconnect ends all TCP connections.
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
	const session = 0x1234
	var client uint32 // its ID of the connection
	size := 0
	send := func(head, data []byte) bool {
		out := append([]byte(nil), head...)
		le.PutUint16(out[2:], uint16(len(data)))
		le.PutUint32(out[4:], session)
		_, err := conn.Write(append(out, data...))
		return err == nil
	}
	r := bufio.NewReader(conn)
	for {
		head := make([]byte, 24)
		if _, err := io.ReadFull(r, head); err != nil {
			return
		}
		data := make([]byte, le.Uint16(head[2:]))
		if _, err := io.ReadFull(r, data); err != nil {
			return
		}
		command := le.Uint16(head)
		if command != 0x65 && le.Uint32(head[4:]) != session {
			head[8] = 0x64
			send(head, nil)
			continue
		}
		switch command {
		case 0x65:
			send(head, data)
		case 0x66:
			return
		case 0x6f:
			req := data[16:]
			answer, id, most := p.manage(req)
			if id != 0 {
				client, size = id, most
			}
			out := append([]byte{0, 0, 0, 0, 0, 0, 2, 0, 0, 0, 0, 0, 0xb2, 0}, 0, 0)
			le.PutUint16(out[14:], uint16(len(answer)))
			send(head, append(out, answer...))
		case 0x70:
			answer, a := p.handle(data[22:], size)
			time.Sleep(a.Delay)
			if a.Hangup {
				return
			}
			if a.Silent {
				continue
			}
			out := le.AppendUint32([]byte{0, 0, 0, 0, 0, 0, 2, 0, 0xa1, 0, 4, 0}, client)
			out = le.AppendUint16(append(out, 0xb1, 0), uint16(2+len(answer)))
			send(head, append(append(out, data[20:22]...), answer...))
		}
	}
}

func refused(service, status byte, extended uint16) []byte {
	if extended == 0 {
		return []byte{service | 0x80, 0, status, 0}
	}
	return le.AppendUint16([]byte{service | 0x80, 0, status, 1}, extended)
}

// manage opens and closes connections.
func (p *PLC) manage(req []byte) (answer []byte, client uint32, size int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	service, d := req[0], req[2+2*int(req[1]):]
	switch {
	case service == 0x4e:
		p.open--
		return append([]byte{0xce, 0, 0, 0}, d[2:10]...), 0, 0
	case service != 0x54 && service != 0x5b || service == 0x5b && p.options.NoLarge:
		return refused(service, 0x08, 0), 0, 0
	}
	at := 26 + 2 + 4 + 2 // both sizes and an interval, after the first one
	if size = int(le.Uint16(d[26:]) & 0x1ff); service == 0x5b {
		size, at = int(le.Uint32(d[26:])&0xffff), 26+4+4+4
	}
	path := string(d[at+2:])
	if path != p.options.Route+"\x20\x02\x24\x01" {
		return refused(service, 0x01, 0x0312), 0, 0
	}
	p.open++
	client = le.Uint32(d[6:])
	out := []byte{service | 0x80, 0, 0, 0, 7, 0, 0, 0}
	out = append(append(out, d[6:18]...), d[22:26]...)
	return append(append(out, d[22:26]...), 0, 0), client, size
}

func (p *PLC) handle(req []byte, size int) ([]byte, Answer) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.largest = max(p.largest, len(req)+2)
	request, parts := Request{Services: []byte{req[0]}}, [][]byte{req}
	packet := req[0] == 0x0a && !p.options.NoPackets
	if packet {
		request, parts = Request{}, nil
		d := req[6:]
		n := int(le.Uint16(d))
		for i := range n {
			from, to := int(le.Uint16(d[2+2*i:])), len(d)
			if i < n-1 {
				to = int(le.Uint16(d[4+2*i:]))
			}
			parts = append(parts, d[from:to])
			request.Services = append(request.Services, d[from])
		}
	}
	p.requests = append(p.requests, request)
	var a Answer
	if p.answer != nil {
		a = p.answer(request)
	}
	if a.Raw != nil {
		return a.Raw, a
	}
	room := size - 2
	if packet {
		room -= 6 + 6*len(parts) - 4 // every part has an answer of 4 bytes at least
	}
	var answers [][]byte
	failed := byte(0)
	for _, part := range parts {
		one := refused(part[0], a.Status, a.Extended)
		if a.Status == 0 {
			one = p.one(part, room)
		}
		if one[2] != 0 {
			failed = 0x1e
		}
		if len(one)&1 == 1 {
			one = append(one, 0)
		}
		room -= len(one) - 4
		answers = append(answers, one)
	}
	out := answers[0]
	if packet {
		out = le.AppendUint16([]byte{0x8a, 0, failed, 0}, uint16(len(parts)))
		at := 2 + 2*len(parts)
		for _, one := range answers {
			out = le.AppendUint16(out, uint16(at))
			at += len(one)
		}
		for _, one := range answers {
			out = append(out, one...)
		}
	}
	p.largest = max(p.largest, len(out)+2)
	return out, a
}

// one carries out a service on a tag.
func (p *PLC) one(req []byte, room int) []byte {
	service, name, index := req[0], "", 0
	if service == 0x0a {
		return refused(service, 0x08, 0)
	}
	path, d := req[2:2+2*int(req[1])], req[2+2*int(req[1]):]
	for len(path) > 0 {
		switch path[0] {
		case 0x91:
			n := int(path[1])
			if name != "" {
				if index > 0 {
					name += "[" + strconv.Itoa(index) + "]"
				}
				name += "."
			}
			name, index = name+string(path[2:2+n]), 0
			path = path[2+n+n&1:]
		case 0x28:
			index, path = int(path[1]), path[2:]
		case 0x29:
			index, path = int(le.Uint16(path[2:])), path[4:]
		case 0x2a:
			index, path = int(le.Uint32(path[2:])), path[6:]
		default:
			return refused(service, 0x04, 0)
		}
	}
	t, there := p.tags[name]
	if !there {
		return refused(service, 0x05, 0)
	}
	head := le.AppendUint16(nil, t.Code)
	if t.Code == 0x02a0 {
		head = le.AppendUint16(head, t.Handle)
	}
	from, offset := index*t.Size, 0
	switch service {
	case 0x4c, 0x52:
		if service == 0x52 {
			offset = int(le.Uint32(d[2:]))
		}
		end := from + int(le.Uint16(d))*t.Size
		if from+offset > end || end > len(t.Data) {
			return refused(service, 0xff, 0x2105)
		}
		data, status := t.Data[from+offset:end], byte(0)
		if most := (room - 4 - len(head)) &^ 3; len(data) > most {
			if most <= 0 {
				return refused(service, 0x11, 0)
			}
			data, status = data[:most], 0x06
		}
		return append(append([]byte{service | 0x80, 0, status, 0}, head...), data...)
	case 0x4d, 0x53:
		if string(d[:len(head)]) != string(head) {
			return refused(service, 0xff, 0x2107)
		}
		d = d[len(head):]
		end := from + int(le.Uint16(d))*t.Size
		if d = d[2:]; service == 0x53 {
			offset, d = int(le.Uint32(d)), d[4:]
		}
		if end > len(t.Data) {
			return refused(service, 0xff, 0x2105)
		}
		copy(t.Data[from+offset:end], d)
	case 0x4e:
		n := int(le.Uint16(d))
		if n != t.Size || from+n > len(t.Data) {
			return refused(service, 0xff, 0x2105)
		}
		for i := range n {
			t.Data[from+i] = (t.Data[from+i] | d[2+i]) & d[2+n+i]
		}
	default:
		return refused(service, 0x08, 0)
	}
	return []byte{service | 0x80, 0, 0, 0}
}
