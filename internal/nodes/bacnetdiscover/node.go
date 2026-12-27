// Package bacnetdiscover provides the "bacnet discover" node: it lists the
// BACnet/IP devices of a network, or the objects of a device.
package bacnetdiscover

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"
	"time"

	"github.com/GrimbiXcode/Go-RED/internal/bacnet"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/bacnetdevice"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/bacnetnetwork"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/base"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

const (
	devices = "devices"
	objects = "objects"

	maxID     = 4194303
	maxWindow = time.Minute
	atOnce    = 8 // devices asked for their names
)

// Node holds the configuration.
type Node struct {
	what     string
	network  bacnetnetwork.Use
	device   string
	window   time.Duration
	low      uint32
	high     uint32
	names    bool
	reporter bacnetdevice.Reporter
}

// SetConfig implements registry.Node.
func (n *Node) SetConfig(config map[string]any) error {
	c := base.Config(config)
	low, high := c.Int("low", 0), c.Int("high", maxID)
	n.what, n.network.ID, n.device, n.window, n.names = c.String("what", devices), c.String("network", ""), c.String("device", ""), c.Duration("windowMs", 3*time.Second), c.Bool("names", true)
	switch {
	case n.what != devices && n.what != objects:
		return fmt.Errorf("bacnet discover: unknown choice %q", n.what)
	case n.what == objects && n.device == "":
		return errors.New("bacnet discover: a BACnet device is required")
	case n.window <= 0 || n.window > maxWindow:
		return fmt.Errorf("bacnet discover: the time to collect answers must be positive and at most %v", maxWindow)
	case low < 0 || high > maxID || low > high:
		return fmt.Errorf("bacnet discover: the numbers must go from 0 to %d", maxID)
	}
	n.low, n.high = uint32(low), uint32(high)
	return nil
}

// Open implements registry.Opener.
func (n *Node) Open(*registry.NodeRuntime) error {
	if n.what == devices {
		n.network.Open()
	}
	return nil
}

// Close implements registry.Closeable.
func (n *Node) Close() error {
	n.network.Close()
	return nil
}

// Receive implements registry.InputNode.
func (n *Node) Receive(ctx context.Context, msg registry.Msg, out registry.Output) error {
	rt, ok := base.Runtime(ctx)
	if !ok {
		return errors.New("bacnet discover: no runtime available")
	}
	list, err := n.list(ctx, rt)
	n.reporter.Report(rt, fmt.Sprintf("%d found", len(list)), err)
	if err != nil {
		return fmt.Errorf("bacnet discover: %w", err)
	}
	msg["payload"] = list
	out.Send(0, msg)
	return nil
}

func (n *Node) list(ctx context.Context, rt *registry.NodeRuntime) ([]any, error) {
	list := []any{}
	if n.what == objects {
		device, _, err := bacnetdevice.Find(ctx, n.device)
		if err != nil {
			return nil, err
		}
		found, err := device.Device().Objects(ctx)
		for _, o := range found {
			list = append(list, map[string]any{"object": o.Object, "name": o.Name, "description": o.Description, "unit": o.Unit, "value": o.Value})
		}
		return list, err
	}
	client, _, err := n.network.Get(rt)
	if err != nil {
		return nil, err
	}
	found, err := client.Discover(ctx, n.low, n.high, n.window)
	if err != nil {
		return nil, err
	}
	slices.SortFunc(found, func(a, b bacnet.Found) int {
		return cmp.Or(cmp.Compare(a.ID, b.ID), cmp.Compare(a.Address, b.Address), cmp.Compare(a.MAC, b.MAC))
	})
	var wg sync.WaitGroup
	free := make(chan struct{}, atOnce)
	for _, f := range found {
		device := map[string]any{"deviceId": float64(f.ID), "address": f.Address, "vendorId": float64(f.Vendor)}
		if f.Network > 0 {
			device["network"], device["mac"] = float64(f.Network), f.MAC
		}
		list = append(list, device)
		if !n.names {
			continue
		}
		wg.Go(func() {
			free <- struct{}{}
			defer func() { <-free }()
			// One that does not tell its name is in the list all the same.
			if name, err := client.Device(f.Place()).Name(ctx); err == nil {
				device["name"] = name
			}
		})
	}
	wg.Wait()
	return list, ctx.Err()
}

func init() {
	when := func(value string) *registry.Condition {
		return &registry.Condition{Property: "what", Values: []string{value}}
	}
	device := bacnetdevice.Property(2)
	device.VisibleWhen = when(objects)
	network := bacnetnetwork.Property(3)
	network.VisibleWhen = when(devices)
	err := registry.GetGlobalRegistry().RegisterFactory("bacnet discover", func() registry.Node { return &Node{} }, registry.NodeMetadata{
		ID:          "bacnet discover",
		Type:        "bacnet discover",
		Name:        "BACnet discover",
		Description: "Lists BACnet/IP devices, or the objects of one",
		Category:    "protocol",
		Icon:        "search",
		Tags:        []string{"bacnet", "bacnet/ip", "who-is", "browse", "building", "hvac", "gebäude", "industrial"},
		Inputs:      []registry.Port{{ID: "input", Name: "Input", Description: "Asks for every message", Required: true}},
		Outputs:     []registry.Port{{ID: "output", Name: "Output", Description: "The list"}},
		ConfigSchema: registry.Schema{
			Properties: map[string]registry.Property{
				"what": {Type: "string", Default: devices, Label: "List", Order: 1, Widget: registry.WidgetSelect, Options: []registry.Option{
					{Value: devices, Label: "The devices of a network"}, {Value: objects, Label: "The objects of a device"}}},
				"device":   device,
				"network":  network,
				"windowMs": {Type: "number", Default: float64(3000), Min: base.FloatPtr(1), Max: base.FloatPtr(60000), Label: "Collect answers for", Order: 4, Widget: registry.WidgetDuration, Unit: "ms", VisibleWhen: when(devices)},
				"names":    {Type: "boolean", Default: true, Label: "Ask each device for its name", Order: 5, Widget: registry.WidgetBoolean, VisibleWhen: when(devices)},
				"low":      {Type: "number", Default: float64(0), Min: base.FloatPtr(0), Max: base.FloatPtr(maxID), Label: "Numbers from", Order: 6, Widget: registry.WidgetNumber, VisibleWhen: when(devices)},
				"high":     {Type: "number", Default: float64(maxID), Min: base.FloatPtr(0), Max: base.FloatPtr(maxID), Label: "Numbers to", Order: 7, Widget: registry.WidgetNumber, VisibleWhen: when(devices)},
			},
		},
		Help: "**Lists the BACnet/IP devices of a network, or the objects of one device**, to see what there is before you set up a *BACnet device*.\n\n" +
			"- **Devices**: `msg.payload` is a list of `{deviceId, name, address, vendorId}`. Devices behind a router also have `network` and `mac`, and `address` is that of the router.\n" +
			"- **Objects**: a list of `{object, name, description, unit, value}`. `object` is what a value of a *BACnet device* needs. A large device takes a while.\n\n" +
			"Every device in the network gets the question for devices, so do not ask all the time. In large networks, ask for the numbers in parts.",
	})
	if err != nil {
		panic(err)
	}
}
