// Package bacnetdevice provides the "bacnet-device" config node: a BACnet/IP
// device with the named values it has. "bacnet read", "bacnet write" and
// "bacnet subscribe" use it.
package bacnetdevice

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"

	"github.com/GrimbiXcode/Go-RED/internal/bacnet"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/bacnetnetwork"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/base"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

// How the device is found.
const (
	byID      = "id"
	byAddress = "address"
	byRouter  = "router"
)

// What flows may write.
const (
	WriteNothing = "off"
	WriteValues  = "values"
)

// ErrReadOnly is returned for a write the configuration does not allow.
var ErrReadOnly = errors.New(`writing is switched off in the BACnet device ("Flows may write")`)

// Node holds the configuration and the device.
type Node struct {
	network bacnetnetwork.Use
	place   bacnet.Place
	writes  string
	tags    []bacnet.Tag
	byName  map[string]bacnet.Tag

	mu     sync.Mutex
	device *bacnet.Device
	target string
}

// SetConfig implements registry.Node.
func (n *Node) SetConfig(config map[string]any) error {
	if err := n.configure(base.Config(config)); err != nil {
		return fmt.Errorf("bacnet-device: %w", err)
	}
	return nil
}

func (n *Node) configure(c base.Config) error {
	n.network.ID = c.String("network", "")
	switch by := c.String("by", byID); by {
	case byID:
		id, ok := base.ToInt(c["deviceId"])
		if !ok || id < 0 {
			return errors.New("the number of the device is required")
		}
		n.place = bacnet.Place{ByID: true, ID: uint32(min(id, 1<<31))}
	case byAddress, byRouter:
		host, port := strings.TrimSpace(c.String("host", "")), c.Int("port", bacnet.DefaultPort)
		if host == "" {
			return errors.New("a host is required")
		}
		if port < 1 || port > 65535 {
			return fmt.Errorf("port %d is not valid", port)
		}
		n.place = bacnet.Place{Address: base.Address(host, port)}
		if by == byRouter {
			network := c.Int("networkNumber", 0)
			if network < 1 || network > 65534 {
				return errors.New("the numbers of networks go from 1 to 65534")
			}
			n.place.Network, n.place.MAC = uint16(network), c.String("mac", "")
		}
	default:
		return fmt.Errorf("unknown choice %q for finding the device", by)
	}
	if err := n.place.Check(); err != nil {
		return err
	}
	n.writes = c.String("writes", WriteNothing)
	if n.writes != WriteNothing && n.writes != WriteValues {
		return fmt.Errorf("unknown permission %q", n.writes)
	}
	return n.setTags(c)
}

func (n *Node) setTags(c base.Config) error {
	n.byName, n.tags = map[string]bacnet.Tag{}, nil
	for _, item := range c.Slice("values") {
		fields, ok := item.(map[string]any)
		if !ok {
			return errors.New("a value must be an object")
		}
		f := base.Config(fields)
		object, property := strings.TrimSpace(f.String("object", "")), strings.TrimSpace(f.String("property", ""))
		if property == "" {
			property = "present-value"
		}
		t := bacnet.Tag{Name: strings.TrimSpace(f.String("name", "")), Unit: f.String("unit", "")}
		if t.Name == "" {
			t.Name = object
		}
		var err error
		if t.Object, err = bacnet.ParseObject(object); err != nil {
			return err
		}
		if t.Property, err = bacnet.ParseProperty(property); err != nil {
			return fmt.Errorf("%s: %w", t.Name, err)
		}
		if _, twice := n.byName[t.Name]; twice {
			return fmt.Errorf("there are two values with the name %q", t.Name)
		}
		n.byName[t.Name] = t
		n.tags = append(n.tags, t)
	}
	return nil
}

// Open implements registry.Opener.
func (n *Node) Open(*registry.NodeRuntime) error {
	n.network.Open()
	return nil
}

// Close implements registry.Closeable.
func (n *Node) Close() error {
	n.network.Close()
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
	if !ok {
		return nil, nil, fmt.Errorf("the BACnet device %q does not exist, is disabled or could not be set up", id)
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.device == nil {
		client, broadcast, err := n.network.Get(rt)
		if err != nil {
			return nil, nil, err
		}
		n.device, n.target = client.Device(n.place), n.place.Address
		if n.place.ByID {
			n.target = broadcast
		}
	}
	return n, rt, nil
}

// Target is the host:port that is asked first.
func (n *Node) Target() string { return n.target }

// Device is the device.
func (n *Node) Device() *bacnet.Device { return n.device }

// Tags returns the values with these names, all for none.
func (n *Node) Tags(names []string) ([]bacnet.Tag, error) {
	if len(names) == 0 {
		if len(n.tags) == 0 {
			return nil, errors.New("the BACnet device has no values")
		}
		return n.tags, nil
	}
	tags := make([]bacnet.Tag, 0, len(names))
	for _, name := range names {
		t, ok := n.byName[name]
		if !ok {
			return nil, fmt.Errorf("the BACnet device has no value %q", name)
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

// Write writes values.
func (n *Node) Write(ctx context.Context, writes []bacnet.Write, priority uint8) error {
	if err := n.MayWrite(); err != nil {
		return err
	}
	return n.device.Write(ctx, writes, priority)
}

// Reporter shows at a node how its requests go.
type Reporter struct{ reporter base.Reporter }

// Report shows ok or err at the node. It reports whether err is another one
// than last time.
func (r *Reporter) Report(rt *registry.NodeRuntime, ok string, err error) (news bool) {
	return r.reporter.Report(rt, ok, err, short(err))
}

func short(err error) string {
	var refused bacnet.Refusal
	switch {
	case errors.Is(err, bacnet.ErrPort):
		return "UDP port in use"
	case errors.Is(err, bacnet.ErrNotFound):
		return "device not found"
	case errors.Is(err, bacnet.ErrNoAnswer):
		return "no answer"
	case errors.As(err, &refused):
		return "refused by the device"
	}
	return "error"
}
