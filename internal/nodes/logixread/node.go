// Package logixread provides the "logix read" node: it reads values of
// an Allen-Bradley Logix controller, for every message or at an interval.
package logixread

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"time"

	"github.com/GrimbiXcode/Go-RED/internal/logix"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/base"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/logixplc"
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
	plc      string
	names    []string
	output   string
	interval time.Duration
	changes  bool
	reporter logixplc.Reporter
}

// SetConfig implements registry.Node.
func (n *Node) SetConfig(config map[string]any) error {
	c := base.Config(config)
	n.plc, n.names = c.String("plc", ""), base.TrimmedList(c.StringSlice("tags"))
	n.output = c.String("output", sendObject)
	n.interval, n.changes = c.Duration("intervalMs", 0), c.Bool("changes", false)
	switch {
	case n.plc == "":
		return errors.New("logix read: a Logix controller is required")
	case n.output != sendObject && n.output != sendEach:
		return fmt.Errorf("logix read: unknown output %q", n.output)
	case n.interval < 0 || n.interval > 0 && n.interval < minInterval:
		return fmt.Errorf("logix read: the interval must be at least %v", minInterval)
	}
	return nil
}

// reading is the result of one read.
type reading struct {
	at     time.Time
	tags   []logix.Tag
	values map[string]any // by tag
}

func (n *Node) read(ctx context.Context, plc *logixplc.Node) (*reading, error) {
	r := &reading{}
	var err error
	if r.tags, err = plc.Tags(n.names); err == nil {
		r.values, err = plc.Read(ctx, r.tags)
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
	plc, rt, err := logixplc.Find(ctx, n.plc)
	if err == nil {
		_, err = plc.Tags(n.names)
	}
	if err != nil {
		return fmt.Errorf("logix read: %w", err)
	}
	base.WarnTarget(ctx, plc.Target())
	if n.interval == 0 {
		return nil
	}
	ticker := time.NewTicker(n.interval)
	defer ticker.Stop()
	var last *reading
	for {
		r, err := n.read(ctx, plc)
		switch {
		case ctx.Err() != nil:
			return nil
		case err != nil:
			// Once per failure: a controller that is off for a night must not
			// fill the log.
			if n.reporter.Report(rt, "", err) {
				rt.Error(fmt.Errorf("logix read: %w", err), registry.Msg{"topic": "", "payload": nil})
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
	plc, rt, err := logixplc.Find(ctx, n.plc)
	if err != nil {
		return fmt.Errorf("logix read: %w", err)
	}
	r, err := n.read(ctx, plc)
	if err != nil {
		n.reporter.Report(rt, "", err)
		return fmt.Errorf("logix read: %w", err)
	}
	n.reporter.Report(rt, r.count(), nil)
	for _, m := range n.messages(r, nil, msg) {
		out.Send(0, m)
	}
	return nil
}

func init() {
	err := registry.GetGlobalRegistry().RegisterFactory("logix read", func() registry.Node { return &Node{} }, registry.NodeMetadata{
		ID:          "logix read",
		Type:        "logix read",
		Name:        "Logix read",
		Description: "Reads values of an Allen-Bradley Logix controller",
		Category:    "protocol",
		Icon:        "gauge",
		Tags:        []string{"logix", "ethernet/ip", "cip", "allen-bradley", "rockwell", "controllogix", "compactlogix", "plc", "sps", "tag", "poll", "industrial"},
		Inputs:      []registry.Port{{ID: "input", Name: "Input", Description: "Reads for every message"}},
		Outputs:     []registry.Port{{ID: "output", Name: "Output", Description: "The values", Required: true}},
		ConfigSchema: registry.Schema{
			Properties: map[string]registry.Property{
				"plc": logixplc.Property(1),
				"tags": {Type: "array", Default: []any{}, Label: "Names", Order: 3, Widget: registry.WidgetStringList, Placeholder: "temperature",
					Description: "Empty: all values of the controller"},
				"output": {Type: "string", Default: sendObject, Label: "Send", Order: 4, Widget: registry.WidgetSelect, Options: []registry.Option{
					{Value: sendObject, Label: "One message with all values"}, {Value: sendEach, Label: "A message for each value"}}},
				"intervalMs": {Type: "number", Default: float64(0), Min: base.FloatPtr(0), Label: "Read every", Group: "Repeat", Order: 7, Widget: registry.WidgetDuration, Unit: "ms", Description: "0: only for a message"},
				"changes":    {Type: "boolean", Default: false, Label: "Send only changes", Group: "Repeat", Order: 8, Widget: registry.WidgetBoolean, Description: "Not for reads started by a message"},
			},
			Required: []string{"plc"},
		},
		Help: "**Reads an Allen-Bradley Logix controller** over EtherNet/IP, for every message or at an interval.\n\n" +
			"`msg.payload` is an object with the values by name, `msg.units` has their units. With *A message for each value*, `msg.topic` is the name, `msg.payload` the value and `msg.unit` the unit. Several elements of an array are a list, *Bytes* are a buffer.\n\n" +
			"`msg.timestamp` is when the values were read, in ms since 1970. Keep it if the messages wait in a `queue`.\n\n" +
			"If one value cannot be read, there is no message but an error for `catch`; at an interval only one until the error changes or the controller is back. `null` is a REAL that is not a number. If reading takes longer than the interval, beats are skipped. The program of the controller runs on while it answers, so values may be from different scans.",
	})
	if err != nil {
		panic(err)
	}
}
