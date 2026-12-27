// Package s7plc provides the "s7-plc" config node: a Siemens S7 controller
// with the named values it has. "s7 read" and "s7 write" use it. Nodes with
// the same connection settings share the connection, also across flows,
// because a controller has only a few.
package s7plc

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"strings"
	"sync"
	"time"

	"github.com/GrimbiXcode/Go-RED/internal/hostguard"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/base"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
	"github.com/GrimbiXcode/Go-RED/internal/s7"
)

// How the CPU is named.
const (
	byRack = "rack"
	byTSAP = "tsap"
)

// What flows may write.
const (
	WriteNothing = "off"
	WriteTags    = "tags"
	WriteAll     = "all"
)

// ErrReadOnly is returned for a write the configuration does not allow.
var ErrReadOnly = errors.New(`writing is switched off in the S7 controller ("Flows may write")`)

// settings are what makes up a connection. Nodes with equal ones share it.
type settings struct {
	address       string
	local, remote uint16
	timeout       time.Duration
}

// shared is a connection with the number of nodes that use it.
type shared struct {
	*s7.Client
	users int
}

var (
	sharedMu sync.Mutex
	clients  = map[settings]*shared{}
)

// Node holds the configuration and the connection.
type Node struct {
	settings settings
	writes   string
	tags     []s7.Tag
	byName   map[string]s7.Tag
	client   *s7.Client
	release  func()
}

var kinds = map[string]int{"basic": s7.AsBasic, "op": s7.AsOP, "pg": s7.AsPG}

// SetConfig implements registry.Node.
func (n *Node) SetConfig(config map[string]any) error {
	if err := n.configure(base.Config(config)); err != nil {
		return fmt.Errorf("s7-plc: %w", err)
	}
	return nil
}

func (n *Node) configure(c base.Config) error {
	host, port := strings.TrimSpace(c.String("host", "")), c.Int("port", 102)
	if host == "" {
		return errors.New("a host is required")
	}
	if port < 1 || port > 65535 {
		return fmt.Errorf("port %d is not valid", port)
	}
	n.settings = settings{address: base.Address(host, port), timeout: c.Duration("timeoutMs", 2*time.Second)}
	if n.settings.timeout <= 0 {
		return errors.New("the time to wait for an answer must be positive")
	}
	switch by := c.String("cpu", byRack); by {
	case byRack:
		rack, slot := c.Int("rack", 0), c.Int("slot", 1)
		kind := kinds[c.String("connectAs", "basic")]
		if rack < 0 || rack > 7 || slot < 0 || slot > 31 {
			return errors.New("racks have the numbers 0 to 7 and slots 0 to 31")
		}
		if kind == 0 {
			return fmt.Errorf("unknown kind of connection %q", c.String("connectAs", ""))
		}
		n.settings.local, n.settings.remote = 0x0100, s7.TSAP(kind, rack, slot)
	case byTSAP:
		for name, target := range map[string]*uint16{"localTSAP": &n.settings.local, "remoteTSAP": &n.settings.remote} {
			b, err := hex.DecodeString(strings.ReplaceAll(strings.TrimSpace(c.String(name, "")), ".", ""))
			if err != nil || len(b) != 2 {
				return errors.New("a TSAP has the form 02.00")
			}
			*target = uint16(b[0])<<8 | uint16(b[1])
		}
	default:
		return fmt.Errorf("unknown choice %q for the CPU", by)
	}
	n.writes = c.String("writes", WriteNothing)
	if n.writes != WriteNothing && n.writes != WriteTags && n.writes != WriteAll {
		return fmt.Errorf("unknown permission %q", n.writes)
	}
	return n.setTags(c)
}

func (n *Node) setTags(c base.Config) error {
	n.byName, n.tags = map[string]s7.Tag{}, nil
	for _, item := range c.Slice("tags") {
		fields, ok := item.(map[string]any)
		if !ok {
			return errors.New("a value must be an object")
		}
		f := base.Config(fields)
		t := s7.Tag{Name: strings.TrimSpace(f.String("name", "")), Type: f.String("type", fromAddress), Length: f.Int("length", s7.MaxText),
			Scale: f.Float("scale", 1), Offset: f.Float("offset", 0), Unit: f.String("unit", "")}
		if t.Type == fromAddress {
			t.Type = ""
		}
		var err error
		if t.Address, err = s7.ParseAddress(f.String("address", "")); err != nil {
			return fmt.Errorf("%s: %w", t.Name, err)
		}
		if err := t.Complete(); err != nil {
			return err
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
func (n *Node) Open(*registry.NodeRuntime) error {
	s := n.settings
	sharedMu.Lock()
	defer sharedMu.Unlock()
	c := clients[s]
	if c == nil {
		dial := func(ctx context.Context) (net.Conn, error) {
			return hostguard.Dial(ctx, net.Dialer{}, "tcp", s.address)
		}
		c = &shared{Client: s7.NewClient(dial, s.local, s.remote, s.timeout)}
		clients[s] = c
	}
	c.users++
	n.client = c.Client
	n.release = func() {
		sharedMu.Lock()
		c.users--
		last := c.users == 0
		if last {
			delete(clients, s)
		}
		sharedMu.Unlock()
		if last {
			c.Close()
		}
	}
	return nil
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
		return nil, nil, errors.New("no runtime available")
	}
	node, _ := rt.GetNode(id)
	n, ok := node.(*Node)
	if !ok || n.client == nil {
		return nil, nil, fmt.Errorf("the S7 controller %q does not exist, is disabled or could not be set up", id)
	}
	return n, rt, nil
}

// Target is the host:port of the controller.
func (n *Node) Target() string { return n.settings.address }

// Tags returns the values with these names, all for none.
func (n *Node) Tags(names []string) ([]s7.Tag, error) {
	if len(names) == 0 {
		if len(n.tags) == 0 {
			return nil, errors.New("the S7 controller has no values")
		}
		return n.tags, nil
	}
	tags := make([]s7.Tag, 0, len(names))
	for _, name := range names {
		t, ok := n.byName[name]
		if !ok {
			return nil, fmt.Errorf("the S7 controller has no value %q", name)
		}
		tags = append(tags, t)
	}
	return tags, nil
}

// ParseStart reads the address where a range of bytes begins.
func ParseStart(address string) (s7.Range, error) {
	a, err := s7.ParseAddress(address)
	if err != nil {
		return s7.Range{}, err
	}
	if a.Bit != 0 {
		return s7.Range{}, fmt.Errorf("%q: bytes do not begin at a bit", address)
	}
	return s7.Range{Area: a.Area, DB: a.DB, Start: a.Byte}, nil
}

// Read reads tags.
func (n *Node) Read(ctx context.Context, tags []s7.Tag) (map[string]any, error) {
	return n.client.ReadTags(ctx, tags)
}

// ReadRange reads bytes.
func (n *Node) ReadRange(ctx context.Context, r s7.Range) ([]byte, error) {
	return n.client.ReadRange(ctx, r)
}

// MayWrite returns an error if flows may not write tags, or everything.
func (n *Node) MayWrite(everything bool) error {
	switch {
	case n.writes == WriteAll, n.writes == WriteTags && !everything:
		return nil
	case n.writes == WriteTags:
		return errors.New("the S7 controller lets flows write its named values only")
	}
	return ErrReadOnly
}

// Write writes tags.
func (n *Node) Write(ctx context.Context, writes []s7.Write) error {
	if err := n.MayWrite(false); err != nil {
		return err
	}
	return n.client.WriteTags(ctx, writes)
}

// WriteRange writes bytes.
func (n *Node) WriteRange(ctx context.Context, r s7.Range, data []byte) error {
	if err := n.MayWrite(true); err != nil {
		return err
	}
	return n.client.WriteRange(ctx, r, data)
}

// Reporter shows at a node how its requests go.
type Reporter struct{ reporter base.Reporter }

// Report shows ok or err at the node. It reports whether err is another one
// than last time.
func (r *Reporter) Report(rt *registry.NodeRuntime, ok string, err error) (news bool) {
	return r.reporter.Report(rt, ok, err, short(err))
}

func short(err error) string {
	var refused s7.Refusal
	var item s7.ItemError
	switch {
	case errors.Is(err, s7.ErrNotConnected):
		return "not connected"
	case errors.Is(err, s7.ErrNoAnswer):
		return "no answer"
	case errors.Is(err, s7.ErrDamaged):
		return "damaged answer"
	case errors.As(err, &refused):
		return "not allowed by the controller"
	case errors.As(err, &item):
		return "address not accessible"
	}
	return "error"
}
