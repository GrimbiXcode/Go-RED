// Package opcuaread provides the "opcua read" node: it reads values of an
// OPC UA server, for every message or at an interval.
package opcuaread

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"time"

	"github.com/GrimbiXcode/Go-RED/internal/nodes/base"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/opcuaendpoint"
	"github.com/GrimbiXcode/Go-RED/internal/opcua"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

// What a node reads and sends.
const (
	readValues = "values"
	readNode   = "node"

	sendObject = "object"
	sendEach   = "each"
)

const minInterval = 10 * time.Millisecond

// Node holds the configuration.
type Node struct {
	endpoint string
	what     string
	names    []string
	address  opcua.Address
	output   string
	bad      string
	interval time.Duration
	changes  bool
	reporter opcuaendpoint.Reporter
}

// SetConfig implements registry.Node.
func (n *Node) SetConfig(config map[string]any) error {
	c := base.Config(config)
	n.endpoint, n.what, n.names = c.String("endpoint", ""), c.String("what", readValues), base.TrimmedList(c.StringSlice("names"))
	n.output, n.bad = c.String("output", sendObject), c.String("bad", opcuaendpoint.BadIsError)
	n.interval, n.changes = c.Duration("intervalMs", 0), c.Bool("changes", false)
	switch {
	case n.endpoint == "":
		return fmt.Errorf("opcua read: an OPC UA endpoint is required")
	case n.what != readValues && n.what != readNode:
		return fmt.Errorf("opcua read: unknown choice %q", n.what)
	case n.output != sendObject && n.output != sendEach:
		return fmt.Errorf("opcua read: unknown output %q", n.output)
	case n.bad != opcuaendpoint.BadIsError && n.bad != opcuaendpoint.BadIsNull:
		return fmt.Errorf("opcua read: unknown choice %q for bad values", n.bad)
	case n.interval < 0 || n.interval > 0 && n.interval < minInterval:
		return fmt.Errorf("opcua read: the interval must be at least %v", minInterval)
	}
	if id := c.String("nodeId", ""); n.what == readNode && id != "" {
		var err error
		if n.address, err = opcua.ParseAddress(id); err != nil {
			return fmt.Errorf("opcua read: %w", err)
		}
	}
	return nil
}

// reading is the result of one read.
type reading struct {
	at      time.Time
	of      []opcuaendpoint.Value
	results []opcua.Value
}

// targets are the values to read for msg, which is nil at an interval.
func (n *Node) targets(endpoint *opcuaendpoint.Node, msg registry.Msg) (of []opcuaendpoint.Value, list bool, err error) {
	if n.what == readValues {
		of, err = endpoint.Values(n.names)
		return of, false, err
	}
	switch id := msg["nodeId"].(type) {
	case nil:
		if n.address.IsZero() {
			return nil, false, errors.New("a node ID is missing, in the node or in msg.nodeId")
		}
		return []opcuaendpoint.Value{{Name: n.address.String(), Address: n.address}}, false, nil
	case string:
		of, err = parse([]any{id})
		return of, false, err
	case []any:
		if len(id) == 0 {
			return nil, true, errors.New("msg.nodeId is empty")
		}
		of, err = parse(id)
		return of, true, err
	}
	return nil, false, errors.New("msg.nodeId must be a text or an array of them")
}

func parse(ids []any) ([]opcuaendpoint.Value, error) {
	of := make([]opcuaendpoint.Value, len(ids))
	for i, id := range ids {
		text, ok := id.(string)
		if !ok {
			return nil, errors.New("msg.nodeId must be a text or an array of them")
		}
		a, err := opcua.ParseAddress(text)
		if err != nil {
			return nil, err
		}
		of[i] = opcuaendpoint.Value{Name: text, Address: a}
	}
	return of, nil
}

func (n *Node) read(ctx context.Context, endpoint *opcuaendpoint.Node, of []opcuaendpoint.Value) (*reading, error) {
	addresses := make([]opcua.Address, len(of))
	for i, v := range of {
		addresses[i] = v.Address
	}
	results, err := endpoint.Client().Read(ctx, addresses)
	if err != nil {
		return nil, err
	}
	if n.bad == opcuaendpoint.BadIsError {
		var problems []error
		for i, r := range results {
			if !r.Status.Good() {
				problems = append(problems, fmt.Errorf("%s: %w", of[i].Name, r.Status))
			}
		}
		if len(problems) > 0 {
			return nil, errors.Join(problems...)
		}
	}
	return &reading{at: time.Now(), of: of, results: results}, nil
}

func (r *reading) count() string {
	if len(r.of) == 1 {
		return "1 value"
	}
	return fmt.Sprintf("%d values", len(r.of))
}

func (r *reading) same(i int, before *reading) bool {
	return before != nil && before.results[i].Status == r.results[i].Status && reflect.DeepEqual(before.results[i].Value, r.results[i].Value)
}

func (r *reading) time(i int) float64 {
	if at := r.results[i].Time; !at.IsZero() {
		return float64(at.UnixMilli())
	}
	return float64(r.at.UnixMilli())
}

// messages puts the reading into msg. With before, it leaves out what is as
// it was then.
func (n *Node) messages(r, before *reading, list bool, msg registry.Msg) []registry.Msg {
	if n.what == readNode && !list {
		if r.same(0, before) {
			return nil
		}
		msg["payload"], msg["timestamp"] = r.results[0].Value, r.time(0)
		opcuaendpoint.Quality(msg, r.results[0])
		return []registry.Msg{msg}
	}
	if n.what == readValues && n.output == sendEach {
		var out []registry.Msg
		for i, v := range r.of {
			if r.same(i, before) {
				continue
			}
			m := registry.CloneMsg(msg)
			m["topic"], m["payload"], m["timestamp"] = v.Name, r.results[i].Value, r.time(i)
			if v.Unit != "" {
				m["unit"] = v.Unit
			}
			opcuaendpoint.Quality(m, r.results[i])
			out = append(out, m)
		}
		return out
	}
	news := before == nil
	values, units, quality := map[string]any{}, map[string]any{}, map[string]any{}
	array := make([]any, len(r.of))
	for i, v := range r.of {
		news = news || !r.same(i, before)
		values[v.Name], array[i] = r.results[i].Value, r.results[i].Value
		if v.Unit != "" {
			units[v.Name] = v.Unit
		}
		if q := r.results[i].Status.Quality(); q != "good" {
			quality[v.Name] = q
		}
	}
	if !news {
		return nil
	}
	msg["payload"], msg["timestamp"] = values, float64(r.at.UnixMilli())
	if list {
		msg["payload"] = array
	}
	delete(msg, "status")
	delete(msg, "quality")
	if len(units) > 0 {
		msg["units"] = units
	}
	if len(quality) > 0 {
		msg["quality"] = quality
	}
	return []registry.Msg{msg}
}

// Start implements registry.Starter: it reads at the interval, if there is
// one.
func (n *Node) Start(ctx context.Context, out registry.Output) error {
	endpoint, rt, err := opcuaendpoint.Find(ctx, n.endpoint)
	var of []opcuaendpoint.Value
	if err == nil && (n.what == readValues || n.interval > 0) {
		of, _, err = n.targets(endpoint, nil)
	}
	if err != nil {
		return fmt.Errorf("opcua read: %w", err)
	}
	base.WarnTarget(ctx, endpoint.Target())
	if n.interval == 0 {
		return nil
	}
	ticker := time.NewTicker(n.interval)
	defer ticker.Stop()
	var last *reading
	for {
		r, err := n.read(ctx, endpoint, of)
		switch {
		case ctx.Err() != nil:
			return nil
		case err != nil:
			// Once per failure: a machine that is off for a night must not
			// fill the log.
			if n.reporter.Report(rt, "", err) {
				rt.Error(fmt.Errorf("opcua read: %w", err), registry.Msg{"topic": "", "payload": nil})
			}
		default:
			n.reporter.Report(rt, r.count(), nil)
			var before *reading
			if n.changes {
				before = last
			}
			last = r
			for _, msg := range n.messages(r, before, false, registry.Msg{}) {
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
	endpoint, rt, err := opcuaendpoint.Find(ctx, n.endpoint)
	if err != nil {
		return fmt.Errorf("opcua read: %w", err)
	}
	of, list, err := n.targets(endpoint, msg)
	if err != nil {
		return fmt.Errorf("opcua read: %w", err)
	}
	r, err := n.read(ctx, endpoint, of)
	if err != nil {
		n.reporter.Report(rt, "", err)
		return fmt.Errorf("opcua read: %w", err)
	}
	n.reporter.Report(rt, r.count(), nil)
	for _, m := range n.messages(r, nil, list, msg) {
		out.Send(0, m)
	}
	return nil
}

func init() {
	when := func(property string, values ...string) *registry.Condition {
		return &registry.Condition{Property: property, Values: values}
	}
	nodeID := opcuaendpoint.NodeIDProperty("Node ID", opcua.ClassVariable, 5)
	nodeID.VisibleWhen, nodeID.Description = when("what", readNode), "Empty: from msg.nodeId"
	err := registry.GetGlobalRegistry().RegisterFactory("opcua read", func() registry.Node { return &Node{} }, registry.NodeMetadata{
		ID:          "opcua read",
		Type:        "opcua read",
		Name:        "OPC UA read",
		Description: "Reads values of an OPC UA server",
		Category:    "protocol",
		Icon:        "gauge",
		Tags:        []string{"opc", "opcua", "opc-ua", "plc", "sps", "poll", "industrial"},
		Inputs:      []registry.Port{{ID: "input", Name: "Input", Description: "Reads for every message"}},
		Outputs:     []registry.Port{{ID: "output", Name: "Output", Description: "The values", Required: true}},
		ConfigSchema: registry.Schema{
			Properties: map[string]registry.Property{
				"endpoint": opcuaendpoint.Property(1),
				"what": {Type: "string", Default: readValues, Label: "Read", Order: 2, Widget: registry.WidgetSelect, Options: []registry.Option{
					{Value: readValues, Label: "Values of the endpoint"}, {Value: readNode, Label: "A node ID"}}},
				"names": {Type: "array", Default: []any{}, Label: "Names", Order: 3, Widget: registry.WidgetStringList, Placeholder: "speed", VisibleWhen: when("what", readValues),
					Description: "Empty: all values of the endpoint"},
				"output": {Type: "string", Default: sendObject, Label: "Send", Order: 4, Widget: registry.WidgetSelect, VisibleWhen: when("what", readValues), Options: []registry.Option{
					{Value: sendObject, Label: "One message with all values"}, {Value: sendEach, Label: "A message for each value"}}},
				"nodeId":     nodeID,
				"bad":        opcuaendpoint.BadProperty(6),
				"intervalMs": {Type: "number", Default: float64(0), Min: base.FloatPtr(0), Label: "Read every", Group: "Repeat", Order: 7, Widget: registry.WidgetDuration, Unit: "ms", Description: "0: only for a message"},
				"changes":    {Type: "boolean", Default: false, Label: "Send only changes", Group: "Repeat", Order: 8, Widget: registry.WidgetBoolean, Description: "Not for reads started by a message"},
			},
			Required: []string{"endpoint"},
		},
		Help: "**Reads values of an OPC UA server**, for every message or at an interval. To hear of changes, `opcua subscribe` is quicker and easier on the server.\n\n" +
			"- **Values of the endpoint**: `msg.payload` is an object with the values by name, `msg.units` has their units. With *A message for each value*, `msg.topic` is the name, `msg.payload` the value and `msg.unit` the unit.\n" +
			"- **A node ID**: `msg.payload` is the value. `msg.nodeId` replaces the setting; an array of node IDs gives an array of values.\n\n" +
			"`msg.timestamp` is when the value was so by the clock of the server, in ms since 1970; for an object it is when Go-RED read it.\n\n" +
			"**Bad values**: a server says how good a value is. If a sensor is broken or a node ID is wrong, there is an error for `catch`; at an interval only one until the error changes. With *Send null*, the message has `null` for the value, `msg.quality` (`good`, `uncertain` or `bad`; for an object only those that are not good) and, for a single value, `msg.status` with the reason.\n\n" +
			"**Types**: numbers are numbers, whole ones beyond 2^53 keep every digit. Dates are dates, byte strings are buffers, enumerations are numbers. Structures that the maker of the server defined come as an object with `type` and the bytes in `body`.",
	})
	if err != nil {
		panic(err)
	}
}
