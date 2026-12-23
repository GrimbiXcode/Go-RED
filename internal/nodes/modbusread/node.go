// Package modbusread provides the "modbus read" node: it reads values of a
// Modbus device, for every message or at an interval.
package modbusread

import (
	"context"
	"encoding/binary"
	"fmt"
	"reflect"
	"time"

	"github.com/GrimbiXcode/Go-RED/internal/modbus"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/base"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/modbusdevice"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

// What a node reads and sends.
const (
	readTags  = "tags"
	readRange = "range"

	sendObject = "object"
	sendEach   = "each"

	formatNumbers = "numbers"
	formatBuffer  = "buffer"
)

const minInterval = 10 * time.Millisecond

// Node holds the configuration.
type Node struct {
	device   string
	what     string
	names    []string
	rng      modbusdevice.Range
	format   string
	output   string
	interval time.Duration
	changes  bool
	reporter modbusdevice.Reporter
}

// SetConfig implements registry.Node.
func (n *Node) SetConfig(config map[string]any) error {
	c := base.Config(config)
	n.device, n.what, n.names = c.String("device", ""), c.String("what", readTags), base.TrimmedList(c.StringSlice("tags"))
	n.rng = modbusdevice.Range{Area: c.String("area", modbus.Holding), Address: c.Int("address", 0), Count: c.Int("count", 1)}
	n.format, n.output = c.String("format", formatNumbers), c.String("output", sendObject)
	n.interval, n.changes = c.Duration("intervalMs", 0), c.Bool("changes", false)
	_, area := modbus.IsBits(n.rng.Area)
	switch {
	case n.device == "":
		return fmt.Errorf("modbus read: a Modbus device is required")
	case n.what != readTags && n.what != readRange:
		return fmt.Errorf("modbus read: unknown choice %q", n.what)
	case !area:
		return fmt.Errorf("modbus read: unknown kind %q", n.rng.Area)
	case n.format != formatNumbers && n.format != formatBuffer:
		return fmt.Errorf("modbus read: unknown format %q", n.format)
	case n.output != sendObject && n.output != sendEach:
		return fmt.Errorf("modbus read: unknown output %q", n.output)
	case n.interval < 0 || n.interval > 0 && n.interval < minInterval:
		return fmt.Errorf("modbus read: the interval must be at least %v", minInterval)
	}
	return nil
}

// reading is the result of one read.
type reading struct {
	at     time.Time
	tags   []modbus.Tag
	values map[string]any // by tag
	raw    any            // of a range
}

func (n *Node) read(ctx context.Context, device *modbusdevice.Node, rng modbusdevice.Range) (*reading, error) {
	r := &reading{}
	if n.what == readTags {
		var err error
		if r.tags, err = device.Tags(n.names); err != nil {
			return nil, err
		}
		r.values, err = device.Read(ctx, r.tags)
		r.at = time.Now()
		return r, err
	}
	registers, bits, err := device.ReadRange(ctx, rng)
	if err != nil {
		return nil, err
	}
	r.at = time.Now()
	switch {
	case bits != nil:
		list := make([]any, len(bits))
		for i, bit := range bits {
			list[i] = bit
		}
		r.raw = list
	case n.format == formatBuffer:
		r.raw = registers
	default:
		list := make([]any, len(registers)/2)
		for i := range list {
			list[i] = float64(binary.BigEndian.Uint16(registers[2*i:]))
		}
		r.raw = list
	}
	return r, nil
}

func (r *reading) count() string {
	n := len(r.tags)
	switch raw := r.raw.(type) {
	case []any:
		n = len(raw)
	case []byte:
		n = len(raw) / 2
	}
	if n == 1 {
		return "1 value"
	}
	return fmt.Sprintf("%d values", n)
}

// messages puts the reading into msg. With before, it leaves out what is as
// it was then.
func (n *Node) messages(r, before *reading, msg registry.Msg) []registry.Msg {
	msg["timestamp"] = float64(r.at.UnixMilli())
	if n.what == readRange {
		if before != nil && reflect.DeepEqual(before.raw, r.raw) {
			return nil
		}
		msg["payload"] = r.raw
		return []registry.Msg{msg}
	}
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
		if before != nil && before.values[t.Name] == r.values[t.Name] {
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
	device, rt, err := modbusdevice.Find(ctx, n.device)
	if err == nil && n.what == readTags {
		_, err = device.Tags(n.names)
	}
	if err != nil {
		return fmt.Errorf("modbus read: %w", err)
	}
	if device.Target() != "" {
		base.WarnTarget(ctx, device.Target())
	}
	if n.interval == 0 {
		return nil
	}
	ticker := time.NewTicker(n.interval)
	defer ticker.Stop()
	var last *reading
	for {
		r, err := n.read(ctx, device, n.rng)
		switch {
		case ctx.Err() != nil:
			return nil
		case err != nil:
			// Once per failure: a device that is off for a night must not
			// fill the log.
			if n.reporter.Report(rt, "", err) {
				rt.Error(fmt.Errorf("modbus read: %w", err), registry.Msg{"topic": "", "payload": nil})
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
	device, rt, err := modbusdevice.Find(ctx, n.device)
	if err != nil {
		return fmt.Errorf("modbus read: %w", err)
	}
	rng := n.rng
	if n.what == readRange {
		if rng, err = requested(rng, msg["modbus"]); err != nil {
			return fmt.Errorf("modbus read: %w", err)
		}
	}
	r, err := n.read(ctx, device, rng)
	if err != nil {
		n.reporter.Report(rt, "", err)
		return fmt.Errorf("modbus read: %w", err)
	}
	n.reporter.Report(rt, r.count(), nil)
	for _, m := range n.messages(r, nil, msg) {
		out.Send(0, m)
	}
	return nil
}

// requested is the range with what msg.modbus says instead.
func requested(rng modbusdevice.Range, value any) (modbusdevice.Range, error) {
	if value == nil {
		return rng, nil
	}
	fields, ok := value.(map[string]any)
	if !ok {
		return rng, fmt.Errorf("msg.modbus must be an object with area, address and count")
	}
	if area, ok := fields["area"]; ok {
		rng.Area = base.ToString(area)
	}
	for name, target := range map[string]*int{"address": &rng.Address, "count": &rng.Count} {
		if v, ok := fields[name]; ok {
			if *target, ok = base.ToInt(v); !ok {
				return rng, fmt.Errorf("msg.modbus.%s must be a number", name)
			}
		}
	}
	return rng, nil
}

func init() {
	when := func(property string, values ...string) *registry.Condition {
		return &registry.Condition{Property: property, Values: values}
	}
	err := registry.GetGlobalRegistry().RegisterFactory("modbus read", func() registry.Node { return &Node{} }, registry.NodeMetadata{
		ID:          "modbus read",
		Type:        "modbus read",
		Name:        "Modbus read",
		Description: "Reads values of a Modbus device",
		Category:    "protocol",
		Icon:        "gauge",
		Tags:        []string{"modbus", "plc", "sps", "register", "coil", "poll", "meter", "industrial"},
		Inputs:      []registry.Port{{ID: "input", Name: "Input", Description: "Reads for every message"}},
		Outputs:     []registry.Port{{ID: "output", Name: "Output", Description: "The values", Required: true}},
		ConfigSchema: registry.Schema{
			Properties: map[string]registry.Property{
				"device": modbusdevice.Property(1),
				"what": {Type: "string", Default: readTags, Label: "Read", Order: 2, Widget: registry.WidgetSelect, Options: []registry.Option{
					{Value: readTags, Label: "Values of the device"}, {Value: readRange, Label: "A range of addresses"}}},
				"tags": {Type: "array", Default: []any{}, Label: "Names", Order: 3, Widget: registry.WidgetStringList, Placeholder: "power", VisibleWhen: when("what", readTags),
					Description: "Empty: all values of the device"},
				"output": {Type: "string", Default: sendObject, Label: "Send", Order: 4, Widget: registry.WidgetSelect, VisibleWhen: when("what", readTags), Options: []registry.Option{
					{Value: sendObject, Label: "One message with all values"}, {Value: sendEach, Label: "A message for each value"}}},
				"area":    {Type: "string", Default: modbus.Holding, Label: "Kind", Order: 5, Widget: registry.WidgetSelect, VisibleWhen: when("what", readRange), Options: modbusdevice.AreaOptions},
				"address": {Type: "number", Default: float64(0), Min: base.FloatPtr(0), Max: base.FloatPtr(65536), Label: "First address", Order: 6, Widget: registry.WidgetNumber, VisibleWhen: when("what", readRange)},
				"count":   {Type: "number", Default: float64(1), Min: base.FloatPtr(1), Max: base.FloatPtr(65536), Label: "Number", Order: 7, Widget: registry.WidgetNumber, VisibleWhen: when("what", readRange)},
				"format": {Type: "string", Default: formatNumbers, Label: "Registers as", Order: 8, Widget: registry.WidgetSelect, VisibleWhen: when("what", readRange), Options: []registry.Option{
					{Value: formatNumbers, Label: "Numbers from 0 to 65535"}, {Value: formatBuffer, Label: "Buffer"}}},
				"intervalMs": {Type: "number", Default: float64(0), Min: base.FloatPtr(0), Label: "Read every", Group: "Repeat", Order: 9, Widget: registry.WidgetDuration, Unit: "ms", Description: "0: only for a message"},
				"changes":    {Type: "boolean", Default: false, Label: "Send only changes", Group: "Repeat", Order: 10, Widget: registry.WidgetBoolean, Description: "Not for reads started by a message"},
			},
			Required: []string{"device"},
		},
		Help: "**Reads a Modbus device**, for every message or at an interval.\n\n" +
			"- **Values of the device**: `msg.payload` is an object with the values by name, `msg.units` has their units. With *A message for each value*, `msg.topic` is the name, `msg.payload` the value and `msg.unit` the unit.\n" +
			"- **A range of addresses**: `msg.payload` is an array of numbers (registers) or booleans (coils and discrete inputs), or a buffer. `msg.modbus` with `area` (`holding`, `input`, `coil`, `discrete`), `address` and `count` replaces the settings.\n\n" +
			"`msg.timestamp` is when the values were read, in ms since 1970. Keep it if the messages wait in a `queue`.\n\n" +
			"If one value cannot be read, there is no message but an error for `catch`; at an interval only one until the error changes or the device is back. `null` means that the device itself has no value (not a number). If reading takes longer than the interval, beats are skipped.",
	})
	if err != nil {
		panic(err)
	}
}
