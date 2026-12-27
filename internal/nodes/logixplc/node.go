// Package logixplc provides the "logix-plc" config node: an Allen-Bradley
// Logix controller with the named values it has. "logix read" and "logix
// write" use it. Nodes with the same connection settings share the
// connection, also across flows, because a controller has only a few.
package logixplc

import (
	"context"
	"errors"
	"fmt"
	"net"
	"strings"
	"sync"
	"time"

	"github.com/GrimbiXcode/Go-RED/internal/hostguard"
	"github.com/GrimbiXcode/Go-RED/internal/logix"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/base"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

// How the CPU is reached.
const (
	bySlot  = "slot"
	micro   = "micro"
	byRoute = "route"
)

// What flows may write.
const (
	WriteNothing = "off"
	WriteTags    = "tags"
)

// ErrReadOnly is returned for a write the configuration does not allow.
var ErrReadOnly = errors.New(`writing is switched off in the Logix controller ("Flows may write")`)

// settings are what makes up a connection. Nodes with equal ones share it.
type settings struct {
	address string
	route   string
	timeout time.Duration
}

// shared is a connection with the number of nodes that use it.
type shared struct {
	*logix.Client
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
	tags     []logix.Tag
	byName   map[string]logix.Tag
	client   *logix.Client
	release  func()
}

// SetConfig implements registry.Node.
func (n *Node) SetConfig(config map[string]any) error {
	if err := n.configure(base.Config(config)); err != nil {
		return fmt.Errorf("logix-plc: %w", err)
	}
	return nil
}

func (n *Node) configure(c base.Config) error {
	host, port := strings.TrimSpace(c.String("host", "")), c.Int("port", 44818)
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
	switch by := c.String("cpu", bySlot); by {
	case bySlot:
		slot := c.Int("slot", 0)
		if slot < 0 || slot > 255 {
			return errors.New("slots have the numbers 0 to 255")
		}
		n.settings.route = logix.Slot(slot)
	case micro:
	case byRoute:
		var err error
		if n.settings.route, err = logix.ParseRoute(c.String("route", "")); err != nil {
			return err
		}
	default:
		return fmt.Errorf("unknown choice %q for the CPU", by)
	}
	n.writes = c.String("writes", WriteNothing)
	if n.writes != WriteNothing && n.writes != WriteTags {
		return fmt.Errorf("unknown permission %q", n.writes)
	}
	return n.setTags(c)
}

func (n *Node) setTags(c base.Config) error {
	n.byName, n.tags = map[string]logix.Tag{}, nil
	for _, item := range c.Slice("tags") {
		fields, ok := item.(map[string]any)
		if !ok {
			return errors.New("a value must be an object")
		}
		f := base.Config(fields)
		t := logix.Tag{Name: strings.TrimSpace(f.String("name", "")), Type: f.String("type", logix.Auto), Count: f.Int("count", 1),
			Scale: f.Float("scale", 1), Offset: f.Float("offset", 0), Unit: f.String("unit", "")}
		address := strings.TrimSpace(f.String("address", ""))
		if address == "" {
			address = t.Name
		}
		if t.Name == "" {
			t.Name = address
		}
		var err error
		if t.Address, err = logix.ParseAddress(address); err != nil {
			return fmt.Errorf("%s: %w", t.Name, err)
		}
		if err := t.Check(); err != nil {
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
		c = &shared{Client: logix.NewClient(dial, s.route, s.timeout)}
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
		return nil, nil, fmt.Errorf("the Logix controller %q does not exist, is disabled or could not be set up", id)
	}
	return n, rt, nil
}

// Target is the host:port of the controller.
func (n *Node) Target() string { return n.settings.address }

// Tags returns the values with these names, all for none.
func (n *Node) Tags(names []string) ([]logix.Tag, error) {
	if len(names) == 0 {
		if len(n.tags) == 0 {
			return nil, errors.New("the Logix controller has no values")
		}
		return n.tags, nil
	}
	tags := make([]logix.Tag, 0, len(names))
	for _, name := range names {
		t, ok := n.byName[name]
		if !ok {
			return nil, fmt.Errorf("the Logix controller has no value %q", name)
		}
		tags = append(tags, t)
	}
	return tags, nil
}

// Read reads tags.
func (n *Node) Read(ctx context.Context, tags []logix.Tag) (map[string]any, error) {
	return n.client.ReadTags(ctx, tags)
}

// MayWrite returns an error if flows may not write.
func (n *Node) MayWrite() error {
	if n.writes == WriteTags {
		return nil
	}
	return ErrReadOnly
}

// Write writes tags.
func (n *Node) Write(ctx context.Context, writes []logix.Write) error {
	if err := n.MayWrite(); err != nil {
		return err
	}
	return n.client.WriteTags(ctx, writes)
}

// Reporter shows at a node how its requests go.
type Reporter struct{ reporter base.Reporter }

// Report shows ok or err at the node. It reports whether err is another one
// than last time.
func (r *Reporter) Report(rt *registry.NodeRuntime, ok string, err error) (news bool) {
	return r.reporter.Report(rt, ok, err, short(err))
}

func short(err error) string {
	var refused logix.Refusal
	switch {
	case errors.Is(err, logix.ErrNotConnected):
		return "not connected"
	case errors.Is(err, logix.ErrNoAnswer):
		return "no answer"
	case errors.Is(err, logix.ErrDamaged):
		return "damaged answer"
	case errors.As(err, &refused):
		return "refused by the controller"
	}
	return "error"
}
