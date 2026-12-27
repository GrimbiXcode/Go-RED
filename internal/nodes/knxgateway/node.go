// Package knxgateway provides the "knx-gateway" config node: the way to a KNX
// installation with the names of its group addresses. "knx in", "knx out"
// and "knx read" use it. Nodes with the same settings share the connection,
// also across flows, because a gateway has only a few.
package knxgateway

import (
	"context"
	"errors"
	"fmt"
	"net"
	"strings"
	"sync"

	"github.com/GrimbiXcode/Go-RED/internal/hostguard"
	"github.com/GrimbiXcode/Go-RED/internal/knx"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/base"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

// What flows may write.
const (
	WriteNothing = "off"
	WriteValues  = "values"
)

// ErrReadOnly is returned for a write the configuration does not allow.
var ErrReadOnly = errors.New(`writing is switched off in the KNX gateway ("Flows may write")`)

// shared is a client with the number of nodes that use it.
type shared struct {
	*knx.Client
	users int
}

var (
	sharedMu sync.Mutex
	clients  = map[knx.Settings]*shared{}
)

// Node holds the configuration and the connection.
type Node struct {
	settings knx.Settings
	writes   string
	tags     []knx.Tag
	byName   map[string]knx.Tag
	byGroup  map[knx.Group]knx.Tag
	client   *knx.Client
	release  func()
}

// SetConfig implements registry.Node.
func (n *Node) SetConfig(config map[string]any) error {
	if err := n.configure(base.Config(config)); err != nil {
		return fmt.Errorf("knx-gateway: %w", err)
	}
	return nil
}

func (n *Node) configure(c base.Config) error {
	host, port := strings.TrimSpace(c.String("host", "")), c.Int("port", knx.DefaultPort)
	n.settings = knx.Settings{Way: c.String("way", knx.TunnelUDP)}
	switch n.settings.Way {
	case knx.TunnelUDP:
		n.settings.NAT = c.Bool("nat", false)
	case knx.TunnelTCP:
	case knx.Routing:
		host = strings.TrimSpace(c.String("multicast", knx.Multicast))
		n.settings.Interface = strings.TrimSpace(c.String("interface", ""))
		var err error
		if n.settings.Source, err = knx.ParseIndividual(c.String("source", "15.15.250")); err != nil {
			return err
		}
	default:
		return fmt.Errorf("unknown way %q", n.settings.Way)
	}
	if host == "" {
		return errors.New("a host is required")
	}
	if port < 1 || port > 65535 {
		return fmt.Errorf("port %d is not valid", port)
	}
	n.settings.Address = base.Address(host, port)
	n.writes = c.String("writes", WriteNothing)
	if n.writes != WriteNothing && n.writes != WriteValues {
		return fmt.Errorf("unknown permission %q", n.writes)
	}
	return n.setTags(c)
}

func (n *Node) setTags(c base.Config) error {
	n.byName, n.byGroup, n.tags = map[string]knx.Tag{}, map[knx.Group]knx.Tag{}, nil
	for _, item := range c.Slice("values") {
		fields, ok := item.(map[string]any)
		if !ok {
			return errors.New("a value must be an object")
		}
		f := base.Config(fields)
		t := knx.Tag{Name: strings.TrimSpace(f.String("name", ""))}
		var err error
		if t.Group, err = knx.ParseGroup(f.String("address", "")); err != nil {
			return err
		}
		if t.Name == "" {
			t.Name = t.Group.String()
		}
		if t.Type, err = knx.ParseType(f.String("type", "")); err != nil {
			return fmt.Errorf("%s: %w", t.Name, err)
		}
		if t.Unit = strings.TrimSpace(f.String("unit", "")); t.Unit == "" {
			t.Unit = t.Type.Unit()
		}
		if _, twice := n.byName[t.Name]; twice {
			return fmt.Errorf("there are two values with the name %q", t.Name)
		}
		if other, twice := n.byGroup[t.Group]; twice {
			return fmt.Errorf("%q and %q have the same group address", other.Name, t.Name)
		}
		n.add(t)
	}
	text := strings.TrimSpace(c.String("ets", ""))
	if text == "" {
		return nil
	}
	tags, err := knx.ParseETS(text)
	if err != nil {
		return err
	}
	for _, t := range tags {
		if _, has := n.byGroup[t.Group]; has { // the list above counts
			continue
		}
		if _, taken := n.byName[t.Name]; taken {
			t.Name = fmt.Sprintf("%s (%s)", t.Name, t.Group)
		}
		if _, taken := n.byName[t.Name]; taken {
			return fmt.Errorf("there are two values with the name %q", t.Name)
		}
		n.add(t)
	}
	return nil
}

func (n *Node) add(t knx.Tag) {
	n.byName[t.Name], n.byGroup[t.Group] = t, t
	n.tags = append(n.tags, t)
}

// Open implements registry.Opener. The client connects by itself.
func (n *Node) Open(*registry.NodeRuntime) error {
	s := n.settings
	sharedMu.Lock()
	defer sharedMu.Unlock()
	c := clients[s]
	if c == nil {
		c = &shared{Client: knx.NewClient(s, knx.Guard{Resolve: hostguard.Resolve, Dial: func(ctx context.Context, network, address string) (net.Conn, error) {
			return hostguard.Dial(ctx, net.Dialer{}, network, address)
		}})}
		clients[s] = c
	}
	c.users++
	n.client = c.Client
	n.release = sync.OnceFunc(func() {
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
	})
	return nil
}

// Close implements registry.Closeable.
func (n *Node) Close() error {
	if n.release != nil {
		n.release()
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
		return nil, nil, fmt.Errorf("the KNX gateway %q does not exist, is disabled or could not be set up", id)
	}
	return n, rt, nil
}

// Target is the host:port of the gateway or the routers.
func (n *Node) Target() string { return n.settings.Address }

// Client is the connection.
func (n *Node) Client() *knx.Client { return n.client }

// Tag returns the value with a group address.
func (n *Node) Tag(g knx.Group) (knx.Tag, bool) {
	t, ok := n.byGroup[g]
	return t, ok
}

// Tags returns the values with these names, all for none.
func (n *Node) Tags(names []string) ([]knx.Tag, error) {
	if len(names) == 0 {
		if len(n.tags) == 0 {
			return nil, errors.New("the KNX gateway has no values")
		}
		return n.tags, nil
	}
	tags := make([]knx.Tag, 0, len(names))
	for _, name := range names {
		t, ok := n.byName[name]
		if !ok {
			return nil, fmt.Errorf("the KNX gateway has no value %q", name)
		}
		tags = append(tags, t)
	}
	return tags, nil
}

// MayWrite returns an error if flows may not write.
func (n *Node) MayWrite() error {
	if n.writes == WriteValues {
		return nil
	}
	return ErrReadOnly
}

// Reporter shows at a node how its telegrams go.
type Reporter struct{ reporter base.Reporter }

// Report shows ok or err at the node. It reports whether err is another one
// than last time.
func (r *Reporter) Report(rt *registry.NodeRuntime, ok string, err error) (news bool) {
	return r.reporter.Report(rt, ok, err, short(err))
}

func short(err error) string {
	switch {
	case errors.Is(err, knx.ErrNotConnected):
		return "not connected"
	case errors.Is(err, knx.ErrNoAnswer):
		return "no answer"
	case errors.Is(err, knx.ErrNotTaken):
		return "not taken by a device"
	}
	return "error"
}
