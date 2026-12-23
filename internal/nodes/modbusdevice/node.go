// Package modbusdevice provides the "modbus-device" config node: a Modbus
// device with the named values it has. "modbus read" and "modbus write" use
// it. Devices behind one address or on one serial port share the connection,
// also across flows.
package modbusdevice

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"strings"
	"sync"
	"time"

	"go.bug.st/serial"

	"github.com/GrimbiXcode/Go-RED/internal/modbus"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/base"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/tlsconfig"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

// How a device is connected.
const (
	OverTCP    = "tcp"
	OverSerial = "rtu"
	OverRTUTCP = "rtu-tcp" // a serial-to-Ethernet converter
)

// What flows may write.
const (
	WriteNothing = "off"
	WriteTags    = "tags"
	WriteAll     = "all"
)

// ErrReadOnly is returned for a write the device's configuration does not
// allow.
var ErrReadOnly = errors.New(`writing is switched off in the Modbus device ("Flows may write")`)

// settings are what makes up a connection. Nodes with equal ones share it.
type settings struct {
	kind, address    string
	baud, dataBits   int
	parity, stopBits string
}

func (s settings) rtu() bool { return s.kind != OverTCP }

var (
	parities = map[string]serial.Parity{"none": serial.NoParity, "even": serial.EvenParity, "odd": serial.OddParity}
	stopBits = map[string]serial.StopBits{"1": serial.OneStopBit, "2": serial.TwoStopBits}
	orders   = map[string]bool{modbus.ABCD: true, modbus.CDAB: true, modbus.BADC: true, modbus.DCBA: true}
)

// sharedLine is a line with the number of nodes that use it.
type sharedLine struct {
	*modbus.Line
	users int
}

var (
	linesMu sync.Mutex
	lines   = map[settings]*sharedLine{}
)

// Node holds the configuration and the connection.
type Node struct {
	settings settings
	tls      string
	writes   string
	first    int // the address of the first register, 0 or 1
	most     int
	gap      int
	tags     []modbus.Tag
	byName   map[string]modbus.Tag
	client   modbus.Client
	release  func()
}

// SetConfig implements registry.Node.
func (n *Node) SetConfig(config map[string]any) error {
	if err := n.configure(base.Config(config)); err != nil {
		return fmt.Errorf("modbus-device: %w", err)
	}
	return nil
}

func (n *Node) configure(c base.Config) error {
	s := settings{kind: c.String("connection", OverTCP)}
	unit := c.Int("unit", 1)
	switch s.kind {
	case OverTCP, OverRTUTCP:
		host, port := strings.TrimSpace(c.String("host", "")), c.Int("port", 502)
		if host == "" {
			return fmt.Errorf("a host is required")
		}
		if port < 1 || port > 65535 {
			return fmt.Errorf("port %d is not valid", port)
		}
		s.address = base.Address(host, port)
		n.tls = c.String("tls", "")
	case OverSerial:
		s.address = strings.TrimSpace(c.String("serialport", ""))
		s.baud, s.dataBits = c.Int("baud", 19200), c.Int("databits", 8)
		s.parity, s.stopBits = c.String("parity", "even"), c.String("stopbits", "1")
		_, parity := parities[s.parity]
		_, stop := stopBits[s.stopBits]
		switch {
		case s.address == "":
			return fmt.Errorf("a serial port is required")
		case s.baud < 1:
			return fmt.Errorf("baud rate %d is not valid", s.baud)
		case s.dataBits != 7 && s.dataBits != 8:
			return fmt.Errorf("%d data bits are not possible", s.dataBits)
		case !parity:
			return fmt.Errorf("unknown parity %q", s.parity)
		case !stop:
			return fmt.Errorf("%s stop bits are not possible", s.stopBits)
		}
	default:
		return fmt.Errorf("unknown connection %q", s.kind)
	}
	if s.rtu() && (unit < 1 || unit > 247) || unit < 0 || unit > 255 {
		return fmt.Errorf("unit %d is not valid", unit)
	}
	n.settings = s

	n.writes = c.String("writes", WriteNothing)
	if n.writes != WriteNothing && n.writes != WriteTags && n.writes != WriteAll {
		return fmt.Errorf("unknown permission %q", n.writes)
	}
	switch numbering := c.String("numbering", "0"); numbering {
	case "0":
	case "1":
		n.first = 1
	default:
		return fmt.Errorf("addresses start at 0 or 1, not %q", numbering)
	}
	order := c.String("order", modbus.ABCD)
	if !orders[order] {
		return fmt.Errorf("unknown byte order %q", order)
	}
	n.most, n.gap = c.Int("maxRegisters", modbus.MaxReadRegisters), c.Int("gap", 0)
	if n.most < 1 || n.most > modbus.MaxReadRegisters || n.gap < 0 {
		return fmt.Errorf("a request reads 1 to %d registers", modbus.MaxReadRegisters)
	}
	n.client.Unit, n.client.Retries, n.client.Multiple = byte(unit), c.Int("retries", 1), c.Bool("multiple", false)
	n.client.Timeout, n.client.Pause = c.Duration("timeoutMs", time.Second), c.Duration("pauseMs", 0)
	if n.client.Timeout <= 0 || n.client.Pause < 0 || n.client.Retries < 0 {
		return fmt.Errorf("the times and the number of repeats must not be negative")
	}
	return n.setTags(c, order)
}

func (n *Node) setTags(c base.Config, order string) error {
	n.byName = map[string]modbus.Tag{}
	for _, item := range c.Slice("tags") {
		fields, ok := item.(map[string]any)
		if !ok {
			return fmt.Errorf("a value must be an object")
		}
		f := base.Config(fields)
		t := modbus.Tag{
			Name: strings.TrimSpace(f.String("name", "")), Area: f.String("area", modbus.Holding), Address: f.Int("address", n.first) - n.first,
			Type: f.String("type", modbus.Uint16), Length: f.Int("length", 1), Bit: f.Int("bit", 0), Order: order,
			Scale: f.Float("scale", 1), Offset: f.Float("offset", 0), Unit: f.String("unit", ""),
		}
		if err := t.Check(); err != nil {
			return err
		}
		if t.Count() > n.most && !t.IsBool() {
			return fmt.Errorf("%s: is longer than what one request may read", t.Name)
		}
		if _, twice := n.byName[t.Name]; twice {
			return fmt.Errorf("there are two values with the name %q", t.Name)
		}
		n.byName[t.Name] = t
		n.tags = append(n.tags, t)
	}
	return nil
}

// Open implements registry.Opener. It does not connect yet; the first
// request does.
func (n *Node) Open(rt *registry.NodeRuntime) error {
	s, tls := n.settings, n.tls
	dial := func(ctx context.Context) (io.ReadWriteCloser, error) {
		if s.kind == OverSerial {
			return openSerial(s)
		}
		conn, err := tlsconfig.Dial(ctx, rt, tls, net.Dialer{}, s.address)
		if err != nil {
			return nil, err // not conn, which would be a nil in an interface
		}
		return conn, nil
	}
	if tls != "" { // the certificates belong to this flow
		line := modbus.NewLine(dial, s.rtu(), 0)
		n.client.Line, n.release = line, line.Close
		return nil
	}
	linesMu.Lock()
	defer linesMu.Unlock()
	line := lines[s]
	if line == nil {
		line = &sharedLine{Line: modbus.NewLine(dial, s.rtu(), s.baud)}
		lines[s] = line
	}
	line.users++
	n.client.Line = line.Line
	n.release = func() {
		linesMu.Lock()
		line.users--
		last := line.users == 0
		if last {
			delete(lines, s)
		}
		linesMu.Unlock()
		if last {
			line.Close()
		}
	}
	return nil
}

func openSerial(s settings) (io.ReadWriteCloser, error) {
	port, err := serial.Open(s.address, &serial.Mode{BaudRate: s.baud, DataBits: s.dataBits, Parity: parities[s.parity], StopBits: stopBits[s.stopBits]})
	if err != nil {
		return nil, fmt.Errorf("%s: %w", s.address, err)
	}
	return port, nil
}

// Close implements registry.Closeable.
func (n *Node) Close() error {
	if n.release != nil {
		n.release()
		n.release = nil
	}
	return nil
}

// Find returns the config node id of a node's runtime.
func Find(ctx context.Context, id string) (*Node, *registry.NodeRuntime, error) {
	rt, ok := base.Runtime(ctx)
	if !ok {
		return nil, nil, fmt.Errorf("no runtime available")
	}
	node, _ := rt.GetNode(id)
	n, ok := node.(*Node)
	if !ok || n.client.Line == nil {
		return nil, nil, fmt.Errorf("the Modbus device %q does not exist, is disabled or could not be set up", id)
	}
	return n, rt, nil
}

// Target is the host:port of the device, "" on a serial port.
func (n *Node) Target() string {
	if n.settings.kind == OverSerial {
		return ""
	}
	return n.settings.address
}

// Tags returns the values with these names, all for none.
func (n *Node) Tags(names []string) ([]modbus.Tag, error) {
	if len(names) == 0 {
		if len(n.tags) == 0 {
			return nil, fmt.Errorf("the Modbus device has no values")
		}
		return n.tags, nil
	}
	tags := make([]modbus.Tag, 0, len(names))
	for _, name := range names {
		t, ok := n.byName[name]
		if !ok {
			return nil, fmt.Errorf("the Modbus device has no value %q", name)
		}
		tags = append(tags, t)
	}
	return tags, nil
}

// Read reads tags.
func (n *Node) Read(ctx context.Context, tags []modbus.Tag) (map[string]any, error) {
	return n.client.Read(ctx, tags, n.most, n.gap)
}

// Range is a part of an area that needs no tags. Address is as in the
// configuration, so it starts at 0 or 1.
type Range struct {
	Area           string
	Address, Count int
}

func (n *Node) start(r Range) (int, error) {
	start := r.Address - n.first
	if _, ok := modbus.IsBits(r.Area); !ok {
		return 0, fmt.Errorf("unknown kind %q", r.Area)
	}
	if r.Count < 1 || start < 0 || start+r.Count > 1<<16 {
		return 0, fmt.Errorf("there are no %d addresses from %d", r.Count, r.Address)
	}
	return start, nil
}

// ReadRange returns the registers of r (two bytes each) or its bits, with as
// many requests as it takes.
func (n *Node) ReadRange(ctx context.Context, r Range) (registers []byte, bits []bool, err error) {
	start, err := n.start(r)
	if err != nil {
		return nil, nil, err
	}
	isBits, _ := modbus.IsBits(r.Area)
	most := n.most
	if isBits {
		most *= 16 // the same number of bytes
	}
	for done := 0; done < r.Count; done += most {
		count := min(most, r.Count-done)
		if isBits {
			part, err := n.client.ReadBits(ctx, r.Area, start+done, count)
			if err != nil {
				return nil, nil, err
			}
			bits = append(bits, part...)
			continue
		}
		part, err := n.client.ReadRegisters(ctx, r.Area, start+done, count)
		if err != nil {
			return nil, nil, err
		}
		registers = append(registers, part...)
	}
	return registers, bits, nil
}

// MayWrite returns ErrReadOnly if flows may not write tags, or everything.
func (n *Node) MayWrite(everything bool) error {
	switch {
	case n.writes == WriteAll, n.writes == WriteTags && !everything:
		return nil
	case n.writes == WriteTags:
		return fmt.Errorf("the Modbus device lets flows write its named values only")
	}
	return ErrReadOnly
}

// Write writes tags.
func (n *Node) Write(ctx context.Context, writes []modbus.Write) error {
	if err := n.MayWrite(false); err != nil {
		return err
	}
	return n.client.Write(ctx, writes)
}

// WriteRange writes registers (two bytes each) or coils from address on, as
// one request.
func (n *Node) WriteRange(ctx context.Context, address int, registers []byte, coils []bool) error {
	if err := n.MayWrite(true); err != nil {
		return err
	}
	r, most := Range{Area: modbus.Holding, Address: address, Count: len(registers) / 2}, modbus.MaxWriteRegisters
	if coils != nil {
		r, most = Range{Area: modbus.Coil, Address: address, Count: len(coils)}, modbus.MaxWriteBits
	}
	start, err := n.start(r)
	switch {
	case err != nil:
		return err
	case r.Count > most:
		return fmt.Errorf("one request writes at most %d values", most)
	case coils != nil:
		return n.client.WriteCoils(ctx, start, coils)
	}
	return n.client.WriteRegisters(ctx, start, registers)
}
