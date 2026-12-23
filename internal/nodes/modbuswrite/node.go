// Package modbuswrite provides the "modbus write" node: it writes
// msg.payload to a Modbus device.
package modbuswrite

import (
	"context"
	"encoding/binary"
	"fmt"
	"log/slog"
	"maps"
	"math"
	"slices"
	"strconv"

	"github.com/GrimbiXcode/Go-RED/internal/modbus"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/base"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/modbusdevice"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

const (
	writeTags  = "tags"
	writeRange = "range"
)

// Node holds the configuration.
type Node struct {
	device   string
	what     string
	names    []string
	area     string
	address  int
	reporter modbusdevice.Reporter
}

// SetConfig implements registry.Node.
func (n *Node) SetConfig(config map[string]any) error {
	c := base.Config(config)
	n.device, n.what, n.names = c.String("device", ""), c.String("what", writeTags), base.TrimmedList(c.StringSlice("tags"))
	n.area, n.address = c.String("area", modbus.Holding), c.Int("address", 0)
	switch {
	case n.device == "":
		return fmt.Errorf("modbus write: a Modbus device is required")
	case n.what != writeTags && n.what != writeRange:
		return fmt.Errorf("modbus write: unknown choice %q", n.what)
	case n.area != modbus.Holding && n.area != modbus.Coil:
		return fmt.Errorf("modbus write: only holding registers and coils can be written")
	}
	return nil
}

// Start implements registry.Starter: what cannot work shows at once.
func (n *Node) Start(ctx context.Context, _ registry.Output) error {
	device, rt, err := modbusdevice.Find(ctx, n.device)
	if err == nil && n.what == writeTags {
		_, err = device.Tags(n.names)
	}
	if err != nil {
		return fmt.Errorf("modbus write: %w", err)
	}
	if device.MayWrite(n.what == writeRange) != nil {
		rt.Status(registry.Status{Fill: "red", Shape: "ring", Text: "writing is not allowed"})
	} else if device.Target() != "" {
		base.WarnTarget(ctx, device.Target())
	}
	return nil
}

// Receive implements registry.InputNode. Everything is checked before the
// first value is written.
func (n *Node) Receive(ctx context.Context, msg registry.Msg, out registry.Output) error {
	device, rt, err := modbusdevice.Find(ctx, n.device)
	if err != nil {
		return fmt.Errorf("modbus write: %w", err)
	}
	if err := device.MayWrite(n.what == writeRange); err != nil {
		return fmt.Errorf("modbus write: %w", err)
	}
	var written map[string]any // for the log
	if n.what == writeTags {
		var writes []modbus.Write
		if writes, written, err = n.values(device, msg); err != nil {
			return fmt.Errorf("modbus write: %w", err)
		}
		err = device.Write(ctx, writes)
	} else {
		registers, coils, invalid := raw(n.area, msg["payload"])
		if invalid != nil {
			return fmt.Errorf("modbus write: %w", invalid)
		}
		written = map[string]any{n.area + " " + strconv.Itoa(n.address): msg["payload"]}
		err = device.WriteRange(ctx, n.address, registers, coils)
	}
	n.reporter.Report(rt, "written", err)
	if err != nil {
		slog.Warn("modbus write failed", "flow", rt.FlowID, "node", rt.NodeID, "device", n.device, "values", written, "err", err)
		return fmt.Errorf("modbus write: %w", err)
	}
	slog.Info("modbus write", "flow", rt.FlowID, "node", rt.NodeID, "device", n.device, "values", written)
	out.Send(0, msg)
	return nil
}

// values are the writes for a message: an object in msg.payload has values
// by name; any other payload is the value of the only name of the node, or of
// msg.topic.
func (n *Node) values(device *modbusdevice.Node, msg registry.Msg) ([]modbus.Write, map[string]any, error) {
	allowed, err := device.Tags(n.names)
	if err != nil {
		return nil, nil, err
	}
	byName := make(map[string]modbus.Tag, len(allowed))
	for _, t := range allowed {
		byName[t.Name] = t
	}
	values, ok := msg["payload"].(map[string]any)
	if !ok {
		name, _ := msg["topic"].(string)
		if len(n.names) == 1 {
			name = n.names[0]
		}
		if name == "" {
			return nil, nil, fmt.Errorf("msg.payload must be an object with values by name, or msg.topic the name of the value")
		}
		values = map[string]any{name: msg["payload"]}
	}
	if len(values) == 0 {
		return nil, nil, fmt.Errorf("msg.payload has no values")
	}
	for _, name := range slices.Sorted(maps.Keys(values)) {
		if _, ok := byName[name]; !ok {
			return nil, nil, fmt.Errorf("%q is not a value this node writes", name)
		}
	}
	var writes []modbus.Write
	for _, t := range allowed { // in the order of the lists, not a random one
		value, ok := values[t.Name]
		if !ok {
			continue
		}
		w, err := prepare(t, value)
		if err != nil {
			return nil, nil, err
		}
		writes = append(writes, w)
	}
	return writes, values, nil
}

func prepare(t modbus.Tag, value any) (modbus.Write, error) {
	switch {
	case t.IsText():
		if s, ok := value.(string); ok {
			return t.Prepare(s)
		}
		return modbus.Write{}, fmt.Errorf("%s: needs a text", t.Name)
	case t.IsBool():
		if on, ok := toBool(value); ok {
			return t.Prepare(on)
		}
		return modbus.Write{}, fmt.Errorf("%s: needs true or false", t.Name)
	}
	number, ok := base.ParseFloat(value)
	if !ok {
		return modbus.Write{}, fmt.Errorf("%s: needs a number", t.Name)
	}
	return t.Prepare(number)
}

// toBool also takes 0 and 1.
func toBool(value any) (on, ok bool) {
	if f, isNumber := base.ToFloat(value); isNumber {
		return f == 1, f == 0 || f == 1
	}
	return base.ToBool(value)
}

// raw are the registers or coils for a payload: a value, an array of them,
// or a buffer with two bytes for each register.
func raw(area string, payload any) (registers []byte, coils []bool, err error) {
	if data, ok := payload.([]byte); ok && area == modbus.Holding {
		if len(data) == 0 || len(data)%2 != 0 {
			return nil, nil, fmt.Errorf("a buffer needs two bytes for each register")
		}
		return data, nil, nil
	}
	list, ok := payload.([]any)
	if !ok {
		list = []any{payload}
	}
	if len(list) == 0 {
		return nil, nil, fmt.Errorf("msg.payload is empty")
	}
	for i, value := range list {
		if area == modbus.Coil {
			on, ok := toBool(value)
			if !ok {
				return nil, nil, fmt.Errorf("value %d must be true or false", i+1)
			}
			coils = append(coils, on)
			continue
		}
		number, ok := base.ParseFloat(value)
		if !ok || number != math.Trunc(number) || number < math.MinInt16 || number > math.MaxUint16 {
			return nil, nil, fmt.Errorf("value %d must be a whole number from -32768 to 65535", i+1)
		}
		registers = binary.BigEndian.AppendUint16(registers, uint16(int32(number)))
	}
	return registers, coils, nil
}

func init() {
	when := func(value string) *registry.Condition {
		return &registry.Condition{Property: "what", Values: []string{value}}
	}
	err := registry.GetGlobalRegistry().RegisterFactory("modbus write", func() registry.Node { return &Node{} }, registry.NodeMetadata{
		ID:          "modbus write",
		Type:        "modbus write",
		Name:        "Modbus write",
		Description: "Writes values to a Modbus device",
		Category:    "protocol",
		Icon:        "sliders-horizontal",
		Tags:        []string{"modbus", "plc", "sps", "register", "coil", "setpoint", "industrial"},
		Inputs:      []registry.Port{{ID: "input", Name: "Input", Description: "The values to write", Required: true}},
		Outputs:     []registry.Port{{ID: "output", Name: "Output", Description: "The message, once the device has confirmed"}},
		ConfigSchema: registry.Schema{
			Properties: map[string]registry.Property{
				"device": modbusdevice.Property(1),
				"what": {Type: "string", Default: writeTags, Label: "Write", Order: 2, Widget: registry.WidgetSelect, Options: []registry.Option{
					{Value: writeTags, Label: "Values of the device"}, {Value: writeRange, Label: "Addresses"}}},
				"tags": {Type: "array", Default: []any{}, Label: "Names", Order: 3, Widget: registry.WidgetStringList, Placeholder: "setpoint", VisibleWhen: when(writeTags),
					Description: "What messages may write; empty: all values"},
				"area": {Type: "string", Default: modbus.Holding, Label: "Kind", Order: 4, Widget: registry.WidgetSelect, VisibleWhen: when(writeRange), Options: []registry.Option{
					{Value: modbus.Holding, Label: "Holding registers"}, {Value: modbus.Coil, Label: "Coils"}}},
				"address": {Type: "number", Default: float64(0), Min: base.FloatPtr(0), Max: base.FloatPtr(65536), Label: "First address", Order: 5, Widget: registry.WidgetNumber, VisibleWhen: when(writeRange)},
			},
			Required: []string{"device"},
		},
		Help: "**Writes `msg.payload` to a Modbus device** and sends the message on when the device has confirmed. The Modbus device must allow it (*Flows may write*).\n\n" +
			"- **Values of the device**: `msg.payload` is the value if the node has one name, or `msg.topic` is the name. An object writes several values by name, one after the other in the order of the list.\n" +
			"- **Addresses**: a value, an array or a buffer, written from the first address on in one request.\n\n" +
			"All values are checked before the first one is written. A number that does not fit the type is an error and not cut off.\n\n" +
			"**A write is never repeated by itself.** When no answer comes, the device may have carried it out all the same; the error says so. A `queue` in front repeats failed writes: use it for setpoints, not for commands that must happen once. A single bit of a register needs a device that knows function 22.",
	})
	if err != nil {
		panic(err)
	}
}
