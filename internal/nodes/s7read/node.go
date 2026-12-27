// Package s7read provides the "s7 read" node: it reads values of a Siemens
// S7 controller, for every message or at an interval.
package s7read

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"reflect"
	"time"

	"github.com/GrimbiXcode/Go-RED/internal/nodes/base"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/s7plc"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
	"github.com/GrimbiXcode/Go-RED/internal/s7"
)

// What a node reads and sends.
const (
	readTags  = "tags"
	readRange = "range"

	sendObject = "object"
	sendEach   = "each"
)

const minInterval = 10 * time.Millisecond

// Node holds the configuration.
type Node struct {
	plc      string
	what     string
	names    []string
	address  string
	count    int
	output   string
	interval time.Duration
	changes  bool
	reporter s7plc.Reporter
}

// SetConfig implements registry.Node.
func (n *Node) SetConfig(config map[string]any) error {
	c := base.Config(config)
	n.plc, n.what, n.names = c.String("plc", ""), c.String("what", readTags), base.TrimmedList(c.StringSlice("tags"))
	n.address, n.count, n.output = c.String("address", ""), c.Int("count", 1), c.String("output", sendObject)
	n.interval, n.changes = c.Duration("intervalMs", 0), c.Bool("changes", false)
	switch {
	case n.plc == "":
		return errors.New("s7 read: an S7 controller is required")
	case n.what != readTags && n.what != readRange:
		return fmt.Errorf("s7 read: unknown choice %q", n.what)
	case n.output != sendObject && n.output != sendEach:
		return fmt.Errorf("s7 read: unknown output %q", n.output)
	case n.interval < 0 || n.interval > 0 && n.interval < minInterval:
		return fmt.Errorf("s7 read: the interval must be at least %v", minInterval)
	}
	if n.what == readRange && (n.address != "" || n.interval > 0) {
		if _, err := s7plc.ParseStart(n.address); err != nil {
			return fmt.Errorf("s7 read: %w", err)
		}
	}
	return nil
}

// reading is the result of one read.
type reading struct {
	at     time.Time
	tags   []s7.Tag
	values map[string]any // by tag
	raw    []byte         // of a range
}

// read reads what the settings say, or msg.s7 for a range.
func (n *Node) read(ctx context.Context, plc *s7plc.Node, instead any) (*reading, error) {
	r := &reading{}
	var err error
	if n.what == readTags {
		if r.tags, err = plc.Tags(n.names); err == nil {
			r.values, err = plc.Read(ctx, r.tags)
		}
	} else {
		var rng s7.Range
		if rng, err = n.requested(instead); err == nil {
			r.raw, err = plc.ReadRange(ctx, rng)
		}
	}
	r.at = time.Now()
	return r, err
}

func (n *Node) requested(value any) (s7.Range, error) {
	address, count := n.address, n.count
	if value != nil {
		fields, ok := value.(map[string]any)
		if !ok {
			return s7.Range{}, errors.New("msg.s7 must be an object with address and count")
		}
		if v, there := fields["address"]; there {
			if address, ok = v.(string); !ok {
				return s7.Range{}, errors.New("msg.s7.address must be a text")
			}
		}
		if v, there := fields["count"]; there {
			if count, ok = base.ToInt(v); !ok {
				return s7.Range{}, errors.New("msg.s7.count must be a number")
			}
		}
	}
	rng, err := s7plc.ParseStart(address)
	rng.Length = count
	return rng, err
}

func (r *reading) count() string {
	n, what := len(r.tags), "value"
	if r.raw != nil {
		n, what = len(r.raw), "byte"
	}
	if n == 1 {
		return "1 " + what
	}
	return fmt.Sprintf("%d %ss", n, what)
}

// messages puts the reading into msg. With before, it leaves out what is as
// it was then.
func (n *Node) messages(r, before *reading, msg registry.Msg) []registry.Msg {
	msg["timestamp"] = float64(r.at.UnixMilli())
	if n.what == readRange {
		if before != nil && bytes.Equal(before.raw, r.raw) {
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
	plc, rt, err := s7plc.Find(ctx, n.plc)
	if err == nil && n.what == readTags {
		_, err = plc.Tags(n.names)
	}
	if err != nil {
		return fmt.Errorf("s7 read: %w", err)
	}
	base.WarnTarget(ctx, plc.Target())
	if n.interval == 0 {
		return nil
	}
	ticker := time.NewTicker(n.interval)
	defer ticker.Stop()
	var last *reading
	for {
		r, err := n.read(ctx, plc, nil)
		switch {
		case ctx.Err() != nil:
			return nil
		case err != nil:
			// Once per failure: a controller that is off for a night must not
			// fill the log.
			if n.reporter.Report(rt, "", err) {
				rt.Error(fmt.Errorf("s7 read: %w", err), registry.Msg{"topic": "", "payload": nil})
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
	plc, rt, err := s7plc.Find(ctx, n.plc)
	if err != nil {
		return fmt.Errorf("s7 read: %w", err)
	}
	r, err := n.read(ctx, plc, msg["s7"])
	if err != nil {
		n.reporter.Report(rt, "", err)
		return fmt.Errorf("s7 read: %w", err)
	}
	n.reporter.Report(rt, r.count(), nil)
	for _, m := range n.messages(r, nil, msg) {
		out.Send(0, m)
	}
	return nil
}

func init() {
	when := func(property string, values ...string) *registry.Condition {
		return &registry.Condition{Property: property, Values: values}
	}
	err := registry.GetGlobalRegistry().RegisterFactory("s7 read", func() registry.Node { return &Node{} }, registry.NodeMetadata{
		ID:          "s7 read",
		Type:        "s7 read",
		Name:        "S7 read",
		Description: "Reads values of a Siemens S7 controller",
		Category:    "protocol",
		Icon:        "gauge",
		Tags:        []string{"s7", "siemens", "simatic", "plc", "sps", "data block", "poll", "industrial"},
		Inputs:      []registry.Port{{ID: "input", Name: "Input", Description: "Reads for every message"}},
		Outputs:     []registry.Port{{ID: "output", Name: "Output", Description: "The values", Required: true}},
		ConfigSchema: registry.Schema{
			Properties: map[string]registry.Property{
				"plc": s7plc.Property(1),
				"what": {Type: "string", Default: readTags, Label: "Read", Order: 2, Widget: registry.WidgetSelect, Options: []registry.Option{
					{Value: readTags, Label: "Values of the controller"}, {Value: readRange, Label: "Bytes from an address"}}},
				"tags": {Type: "array", Default: []any{}, Label: "Names", Order: 3, Widget: registry.WidgetStringList, Placeholder: "temperature", VisibleWhen: when("what", readTags),
					Description: "Empty: all values of the controller"},
				"output": {Type: "string", Default: sendObject, Label: "Send", Order: 4, Widget: registry.WidgetSelect, VisibleWhen: when("what", readTags), Options: []registry.Option{
					{Value: sendObject, Label: "One message with all values"}, {Value: sendEach, Label: "A message for each value"}}},
				"address":    {Type: "string", Default: "", Label: "First address", Order: 5, Widget: registry.WidgetText, Placeholder: "DB1.DBB0", VisibleWhen: when("what", readRange)},
				"count":      {Type: "number", Default: float64(1), Min: base.FloatPtr(1), Max: base.FloatPtr(65536), Label: "Bytes", Order: 6, Widget: registry.WidgetNumber, VisibleWhen: when("what", readRange)},
				"intervalMs": {Type: "number", Default: float64(0), Min: base.FloatPtr(0), Label: "Read every", Group: "Repeat", Order: 7, Widget: registry.WidgetDuration, Unit: "ms", Description: "0: only for a message"},
				"changes":    {Type: "boolean", Default: false, Label: "Send only changes", Group: "Repeat", Order: 8, Widget: registry.WidgetBoolean, Description: "Not for reads started by a message"},
			},
			Required: []string{"plc"},
		},
		Help: "**Reads a Siemens S7 controller**, for every message or at an interval.\n\n" +
			"- **Values of the controller**: `msg.payload` is an object with the values by name, `msg.units` has their units. With *A message for each value*, `msg.topic` is the name, `msg.payload` the value and `msg.unit` the unit.\n" +
			"- **Bytes from an address**: `msg.payload` is a buffer, for a `buffer parser`. `msg.s7` with `address` and `count` replaces the settings.\n\n" +
			"`msg.timestamp` is when the values were read, in ms since 1970. Keep it if the messages wait in a `queue`.\n\n" +
			"If one value cannot be read, there is no message but an error for `catch`; at an interval only one until the error changes or the controller is back. `null` means that there is no value: a REAL that is not a number, or a date never set. If reading takes longer than the interval, beats are skipped. Values that do not fit into one request may be from different cycles of the controller.",
	})
	if err != nil {
		panic(err)
	}
}
