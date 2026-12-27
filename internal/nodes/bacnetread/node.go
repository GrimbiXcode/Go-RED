// Package bacnetread provides the "bacnet read" node: it reads values of
// a BACnet/IP device, for every message or at an interval.
package bacnetread

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"time"

	"github.com/GrimbiXcode/Go-RED/internal/bacnet"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/bacnetdevice"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/base"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

// What a node sends.
const (
	sendObject = "object"
	sendEach   = "each"
)

const minInterval = 10 * time.Millisecond

// Node holds the configuration.
type Node struct {
	device   string
	names    []string
	output   string
	interval time.Duration
	changes  bool
	reporter bacnetdevice.Reporter
}

// SetConfig implements registry.Node.
func (n *Node) SetConfig(config map[string]any) error {
	c := base.Config(config)
	n.device, n.names = c.String("device", ""), base.TrimmedList(c.StringSlice("names"))
	n.output = c.String("output", sendObject)
	n.interval, n.changes = c.Duration("intervalMs", 0), c.Bool("changes", false)
	switch {
	case n.device == "":
		return errors.New("bacnet read: a BACnet device is required")
	case n.output != sendObject && n.output != sendEach:
		return fmt.Errorf("bacnet read: unknown output %q", n.output)
	case n.interval < 0 || n.interval > 0 && n.interval < minInterval:
		return fmt.Errorf("bacnet read: the interval must be at least %v", minInterval)
	}
	return nil
}

// reading is the result of one read.
type reading struct {
	at     time.Time
	tags   []bacnet.Tag
	values map[string]any // by tag
}

func (n *Node) read(ctx context.Context, device *bacnetdevice.Node) (*reading, error) {
	r := &reading{}
	var err error
	if r.tags, err = device.Tags(n.names); err == nil {
		r.values, err = device.Device().Read(ctx, r.tags)
	}
	r.at = time.Now()
	return r, err
}

func (r *reading) count() string {
	if len(r.tags) == 1 {
		return "1 value"
	}
	return fmt.Sprintf("%d values", len(r.tags))
}

// messages puts the reading into msg. With before, it leaves out what is as
// it was then.
func (n *Node) messages(r, before *reading, msg registry.Msg) []registry.Msg {
	msg["timestamp"] = float64(r.at.UnixMilli())
	if n.output == sendObject {
		if before != nil && reflect.DeepEqual(before.values, r.values) {
			return nil
		}
		units := map[string]any{}
		for _, t := range r.tags {
			if t.Unit != "" {
				units[t.Name] = t.Unit
			}
		}
		if len(units) > 0 {
			msg["units"] = units
		}
		msg["payload"] = r.values
		return []registry.Msg{msg}
	}
	var out []registry.Msg
	for _, t := range r.tags {
		if before != nil && reflect.DeepEqual(before.values[t.Name], r.values[t.Name]) {
			continue
		}
		m := registry.CloneMsg(msg)
		m["topic"], m["payload"] = t.Name, r.values[t.Name]
		if t.Unit != "" {
			m["unit"] = t.Unit
		}
		out = append(out, m)
	}
	return out
}

// Start implements registry.Starter: it reads at the interval, if there is
// one.
func (n *Node) Start(ctx context.Context, out registry.Output) error {
	device, rt, err := bacnetdevice.Find(ctx, n.device)
	if err == nil {
		_, err = device.Tags(n.names)
	}
	if err != nil {
		return fmt.Errorf("bacnet read: %w", err)
	}
	base.WarnTarget(ctx, device.Target())
	if n.interval == 0 {
		return nil
	}
	ticker := time.NewTicker(n.interval)
	defer ticker.Stop()
	var last *reading
	for {
		r, err := n.read(ctx, device)
		switch {
		case ctx.Err() != nil:
			return nil
		case err != nil:
			// Once per failure: a device that is off for a night must not
			// fill the log.
			if n.reporter.Report(rt, "", err) {
				rt.Error(fmt.Errorf("bacnet read: %w", err), registry.Msg{"topic": "", "payload": nil})
			}
		default:
			n.reporter.Report(rt, r.count(), nil)
			var before *reading
			if n.changes {
				before = last
			}
			last = r
			for _, msg := range n.messages(r, before, registry.Msg{}) {
				if registry.SendWait(ctx, out, 0, msg) != nil {
					return nil
				}
			}
		}
		select {
		case <-ticker.C:
		case <-ctx.Done():
			return nil
		}
	}
}

// Receive implements registry.InputNode.
func (n *Node) Receive(ctx context.Context, msg registry.Msg, out registry.Output) error {
	device, rt, err := bacnetdevice.Find(ctx, n.device)
	if err != nil {
		return fmt.Errorf("bacnet read: %w", err)
	}
	r, err := n.read(ctx, device)
	if err != nil {
		n.reporter.Report(rt, "", err)
		return fmt.Errorf("bacnet read: %w", err)
	}
	n.reporter.Report(rt, r.count(), nil)
	for _, m := range n.messages(r, nil, msg) {
		out.Send(0, m)
	}
	return nil
}

func init() {
	err := registry.GetGlobalRegistry().RegisterFactory("bacnet read", func() registry.Node { return &Node{} }, registry.NodeMetadata{
		ID:          "bacnet read",
		Type:        "bacnet read",
		Name:        "BACnet read",
		Description: "Reads values of a BACnet/IP device",
		Category:    "protocol",
		Icon:        "gauge",
		Tags:        []string{"bacnet", "bacnet/ip", "building", "hvac", "gebäude", "poll", "industrial"},
		Inputs:      []registry.Port{{ID: "input", Name: "Input", Description: "Reads for every message"}},
		Outputs:     []registry.Port{{ID: "output", Name: "Output", Description: "The values", Required: true}},
		ConfigSchema: registry.Schema{
			Properties: map[string]registry.Property{
				"device": bacnetdevice.Property(1),
				"names": {Type: "array", Default: []any{}, Label: "Names", Order: 3, Widget: registry.WidgetStringList, Placeholder: "temperature",
					Description: "Empty: all values of the device"},
				"output": {Type: "string", Default: sendObject, Label: "Send", Order: 4, Widget: registry.WidgetSelect, Options: []registry.Option{
					{Value: sendObject, Label: "One message with all values"}, {Value: sendEach, Label: "A message for each value"}}},
				"intervalMs": {Type: "number", Default: float64(0), Min: base.FloatPtr(0), Label: "Read every", Group: "Repeat", Order: 7, Widget: registry.WidgetDuration, Unit: "ms", Description: "0: only for a message"},
				"changes":    {Type: "boolean", Default: false, Label: "Send only changes", Group: "Repeat", Order: 8, Widget: registry.WidgetBoolean, Description: "Not for reads started by a message"},
			},
			Required: []string{"device"},
		},
		Help: "**Reads a BACnet/IP device**, for every message or at an interval. If the device can tell of changes itself, `bacnet subscribe` is quicker and makes less traffic.\n\n" +
			"`msg.payload` is an object with the values by name, `msg.units` has their units. With *A message for each value*, `msg.topic` is the name, `msg.payload` the value and `msg.unit` the unit.\n\n" +
			"`status-flags` are an object with `inAlarm`, `fault`, `overridden` and `outOfService`. Bit strings and arrays are lists, dates and times are texts with `*` for what is left open, `null` is an empty value or no number.\n\n" +
			"`msg.timestamp` is when the values were read, in ms since 1970. Keep it if the messages wait in a `queue`.\n\n" +
			"If one value cannot be read, there is no message but an error for `catch`; at an interval only one until the error changes or the device is back. If reading takes longer than the interval, beats are skipped. Devices in MS/TP networks are slow: some seconds are a good interval there.",
	})
	if err != nil {
		panic(err)
	}
}
