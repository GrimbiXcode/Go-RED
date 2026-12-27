// Package bacnetsubscribe provides the "bacnet subscribe" node: a message
// for every change that a BACnet/IP device tells of (COV).
package bacnetsubscribe

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"sync"
	"time"

	lib "github.com/otfabric/go-bacnet"

	"github.com/GrimbiXcode/Go-RED/internal/bacnet"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/bacnetdevice"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/base"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

const (
	minLifetime = 10 * time.Second
	maxLifetime = 24 * time.Hour
)

// Node holds the configuration.
type Node struct {
	device   string
	names    []string
	sub      bacnet.Subscription
	reporter bacnetdevice.Reporter
}

// SetConfig implements registry.Node.
func (n *Node) SetConfig(config map[string]any) error {
	c := base.Config(config)
	n.device, n.names = c.String("device", ""), base.TrimmedList(c.StringSlice("names"))
	n.sub = bacnet.Subscription{Lifetime: c.Duration("lifetimeMs", 5*time.Minute), Confirmed: c.Bool("confirmed", true), Retry: 10 * time.Second}
	if n.device == "" {
		return errors.New("bacnet subscribe: a BACnet device is required")
	}
	if n.sub.Lifetime < minLifetime || n.sub.Lifetime > maxLifetime {
		return fmt.Errorf("bacnet subscribe: subscribing again must be due after %v to %v", minLifetime, maxLifetime)
	}
	return nil
}

// Start implements registry.Starter.
func (n *Node) Start(ctx context.Context, out registry.Output) error {
	device, rt, err := bacnetdevice.Find(ctx, n.device)
	var tags []bacnet.Tag
	if err == nil {
		tags, err = device.Tags(n.names)
	}
	for _, t := range tags {
		if t.Property.Identifier != lib.PropertyPresentValue || t.Property.ArrayIndex != nil {
			err = fmt.Errorf("%s: devices tell of changes of the present-value only; choose other names, or use \"bacnet read\"", t.Name)
		}
	}
	if err != nil {
		return fmt.Errorf("bacnet subscribe: %w", err)
	}
	base.WarnTarget(ctx, device.Target())
	inbox := base.NewInbox(rt)

	var mu sync.Mutex
	failed := map[int]error{} // by the index of the tag
	state := func(i int, err error) {
		mu.Lock()
		defer mu.Unlock()
		was := failed[i]
		if err == nil {
			delete(failed, i)
		} else {
			failed[i] = err
		}
		if err != nil && (was == nil || was.Error() != err.Error()) {
			rt.Error(fmt.Errorf("bacnet subscribe: %w", err), registry.Msg{"topic": tags[i].Name, "payload": nil})
		}
		var show error
		if len(failed) > 0 {
			show = failed[slices.Min(slices.Collect(maps.Keys(failed)))]
		}
		n.reporter.Report(rt, "subscribed", show)
	}
	var wg sync.WaitGroup
	for i, t := range tags {
		wg.Go(func() {
			change := func(c bacnet.Change) {
				if c.Lost {
					slog.Warn("bacnet subscribe: changes come faster than they are taken; some are missing", "flow", rt.FlowID, "node", rt.NodeID, "value", t.Name)
				}
				msg := registry.Msg{"topic": t.Name, "payload": c.Value, "timestamp": float64(time.Now().UnixMilli())}
				if t.Unit != "" {
					msg["unit"] = t.Unit
				}
				if c.Flags != nil {
					msg["flags"] = c.Flags
				}
				inbox.Put(msg, nil)
			}
			device.Device().Subscribe(ctx, t, n.sub, change, func(err error) { state(i, err) })
		})
	}
	inbox.Run(ctx, out)
	wg.Wait()
	return nil
}

func init() {
	err := registry.GetGlobalRegistry().RegisterFactory("bacnet subscribe", func() registry.Node { return &Node{} }, registry.NodeMetadata{
		ID:          "bacnet subscribe",
		Type:        "bacnet subscribe",
		Name:        "BACnet subscribe",
		Description: "Sends a message when a value of a BACnet/IP device changes",
		Category:    "protocol",
		Icon:        "activity",
		Tags:        []string{"bacnet", "bacnet/ip", "cov", "building", "hvac", "gebäude", "monitor", "changes", "industrial"},
		Outputs:     []registry.Port{{ID: "output", Name: "Output", Description: "A message for each change", Required: true}},
		ConfigSchema: registry.Schema{
			Properties: map[string]registry.Property{
				"device": bacnetdevice.Property(1),
				"names": {Type: "array", Default: []any{}, Label: "Names", Order: 2, Widget: registry.WidgetStringList, Placeholder: "temperature",
					Description: "Empty: all values of the device"},
				"confirmed": {Type: "boolean", Default: true, Label: "Confirm every change", Order: 3, Widget: registry.WidgetBoolean, Description: "The device repeats what gets lost"},
				"lifetimeMs": {Type: "number", Default: float64(300000), Min: base.FloatPtr(10000), Label: "The subscription lasts", Order: 4, Widget: registry.WidgetDuration, Unit: "ms",
					Description: "Renewed at half of it"},
			},
			Required: []string{"device"},
		},
		Help: "**Sends a message when a value of a BACnet/IP device changes** (COV). The device tells of it, so this is quicker than reading again and again.\n\n" +
			"`msg.topic` is the name, `msg.payload` the value, `msg.unit` its unit, `msg.timestamp` when the message came (ms since 1970). `msg.flags` has `inAlarm`, `fault`, `overridden` and `outOfService` of the object.\n\n" +
			"- **At the start** and with every renewal there is a message with the value as it is then. A `filter` behind this node takes out repetitions.\n" +
			"- **How much is a change** is set in the device: the property `cov-increment` of the object.\n" +
			"- **The subscription lasts**: a device that was off has forgotten it. Changes come again after the next renewal, so after half of this time at the latest.\n" +
			"- **Confirm every change**: some devices cannot do it; switch it off for them.\n\n" +
			"Many devices take a few subscriptions only, and some objects do not support them. The error for `catch` says so, and `bacnet read` with an interval works all the same. After a failure the node tries again every 10 seconds.",
	})
	if err != nil {
		panic(err)
	}
}
