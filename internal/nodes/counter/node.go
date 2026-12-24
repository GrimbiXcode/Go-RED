// Package counter provides the node that turns the readings of a meter into
// what was consumed.
package counter

import (
	"context"
	"fmt"
	"math"
	"strings"
	"sync"
	"time"

	"github.com/GrimbiXcode/Go-RED/internal/nodes/base"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
	"github.com/GrimbiXcode/Go-RED/internal/typedvalue"
)

// The outputs.
const (
	outCounted = iota
	outOther
)

const (
	maxTopics = 1000
	keyPrefix = "meter " // and the topic, in the node's context
)

// Node reads Value. Every msg.topic is a meter of its own.
type Node struct {
	Value typedvalue.Value
	Store string
	rules rules

	mu     sync.Mutex
	rt     *registry.NodeRuntime
	store  registry.ContextStore
	meters map[string]*meter
	status registry.Status
	now    func() time.Time
}

// Open implements registry.Opener: it goes on with the readings from before.
func (n *Node) Open(rt *registry.NodeRuntime) error {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.rt, n.store = rt, rt.Context(registry.ContextScopeNode, n.Store)
	if n.store == nil {
		return nil
	}
	for _, key := range n.store.Keys() {
		if topic, ok := strings.CutPrefix(key, keyPrefix); ok {
			m := &meter{}
			if base.LoadState(n.store, key, m) {
				n.meters[topic] = m
			}
		}
	}
	return nil
}

// Receive implements registry.InputNode.
func (n *Node) Receive(ctx context.Context, msg registry.Msg, out registry.Output) error {
	topic, _ := msg["topic"].(string)
	if reset, ok := msg["reset"]; ok && reset != nil && reset != false {
		n.forget(topic)
		return nil
	}
	raw, err := n.Value.Resolve(base.Resolver(ctx, msg))
	if err != nil {
		return fmt.Errorf("counter: %w", err)
	}
	value, ok := base.ToReading(raw)
	if !ok {
		return fmt.Errorf("counter: the reading is not a number: %s", base.Quoted(raw))
	}
	if n.rules.size > 0 && (value < 0 || value >= n.rules.size) {
		return fmt.Errorf("counter: the meter starts over at %s, so %s cannot be a reading", base.ToString(n.rules.size), base.ToString(value))
	}
	at, err := base.ReadingTime(msg, n.now())
	if err != nil {
		return fmt.Errorf("counter: %w", err)
	}

	n.mu.Lock()
	before := n.meters[topic]
	if before == nil && len(n.meters) >= maxTopics {
		n.mu.Unlock()
		return fmt.Errorf("counter: this node reads %d meters already", maxTopics)
	}
	m, res := n.rules.read(before, reading{value, at.UTC()})
	n.meters[topic] = m
	base.KeepState(n.store, keyPrefix+topic, m)
	n.report(topic, res)
	n.mu.Unlock()

	info := map[string]any{"event": res.event, "reading": value, "total": m.Total}
	if res.event != eventFirst {
		info["previous"] = res.previous.Value
	}
	if !res.counted {
		info["delta"] = 0.0
		msg["counter"] = info
		out.Send(outOther, msg)
		return nil
	}
	info["delta"] = res.delta
	if seconds := at.Sub(res.previous.At).Seconds(); seconds > 0 {
		info["seconds"] = seconds
		if res.event != eventReset {
			info["perHour"] = tidy(res.delta/seconds*3600, res.delta/seconds*3600*1e4)
		}
	}
	msg["payload"], msg["counter"] = res.delta, info
	out.Send(outCounted, msg)
	return nil
}

// forget starts anew: with one meter, or without a topic with all.
func (n *Node) forget(topic string) {
	n.mu.Lock()
	defer n.mu.Unlock()
	for t := range n.meters {
		if topic == "" || t == topic {
			delete(n.meters, t)
			if n.store != nil {
				n.store.Delete(keyPrefix + t)
			}
		}
	}
	n.show(registry.Status{})
}

// report shows readings that did not count. It needs n.mu.
func (n *Node) report(topic string, res result) {
	var s registry.Status
	switch res.event {
	case eventLower:
		s = registry.Status{Fill: "yellow", Shape: "ring", Text: "lower than before"}
	case eventJump:
		s = registry.Status{Fill: "yellow", Shape: "ring", Text: "more than possible"}
	}
	if s.Text != "" && topic != "" {
		s.Text = topic + ": " + s.Text
	}
	n.show(s)
}

func (n *Node) show(s registry.Status) {
	if s != n.status {
		n.status = s
		n.rt.Status(s)
	}
}

// SetConfig implements registry.Node.
func (n *Node) SetConfig(config map[string]any) error {
	c := base.Config(config)
	n.Value = typedvalue.Value{Type: typedvalue.TypeMsg, Value: "payload"}
	if raw, ok := config["value"]; ok {
		n.Value = base.ParseValue(raw)
	}
	n.Store = strings.TrimSpace(c.String("store", ""))
	n.meters = map[string]*meter{}
	if n.now == nil {
		n.now = time.Now
	}
	n.rules = rules{factor: 1}
	for key, to := range map[string]*float64{"factor": &n.rules.factor, "size": &n.rules.size, "perHour": &n.rules.perHour} {
		raw := config[key]
		if raw == nil || raw == "" {
			continue
		}
		f, ok := base.ToFloat(raw)
		if !ok || math.IsNaN(f) || math.IsInf(f, 0) || f < 0 {
			return fmt.Errorf("counter: %s must be a number that is not negative", key)
		}
		*to = f
	}
	if n.rules.factor == 0 {
		return fmt.Errorf("counter: the factor must not be 0")
	}
	n.rules.perHour /= n.rules.factor
	switch after := c.String("afterReset", "reading"); after {
	case "reading":
	case "zero":
		n.rules.fromZero = true
	default:
		return fmt.Errorf("counter: unknown setting %q for a meter that was reset", after)
	}
	return nil
}

func init() {
	err := registry.GetGlobalRegistry().RegisterFactory("counter", func() registry.Node { return &Node{} }, registry.NodeMetadata{
		ID:          "counter",
		Type:        "counter",
		Name:        "Counter",
		Description: "Turns the readings of a meter into what was consumed",
		Category:    "function",
		Inputs:      []registry.Port{{ID: "input", Name: "Input", Description: "Message with a reading", Required: true}},
		Outputs: []registry.Port{
			{ID: "output", Name: "Consumption", Description: "What was consumed since the last reading"},
			{ID: "other", Name: "Not counted", Description: "The first reading, and readings that cannot be right"},
		},
		ConfigSchema: registry.Schema{
			Properties: map[string]registry.Property{
				"value": {
					Type: "object", Label: "Reading", Order: 1, Widget: registry.WidgetTypedInput,
					Default:    map[string]any{"type": "msg", "value": "payload"},
					TypedInput: &registry.TypedInputOptions{Types: registry.ValueTypes, Default: "msg"},
				},
				"factor": {
					Type: "number", Label: "Factor", Order: 2, Widget: registry.WidgetNumber, Default: 1,
					Description: "for example 0.001 from Wh to kWh",
				},
				"size": {
					Type: "number", Label: "Starts over at", Order: 3, Widget: registry.WidgetNumber, Placeholder: "never", Min: base.FloatPtr(0),
					Description: "65536 for 16 bits, 1000000 for six digits",
				},
				"perHour": {
					Type: "number", Label: "At most per hour", Order: 4, Widget: registry.WidgetNumber, Placeholder: "unknown", Min: base.FloatPtr(0),
					Description: "after the factor; more at once is not counted",
				},
				"afterReset": {
					Type: "string", Label: "A meter that was reset", Order: 5, Widget: registry.WidgetSelect, Default: "reading",
					Options: []registry.Option{{Value: "reading", Label: "started at its first reading"}, {Value: "zero", Label: "started at 0"}},
				},
				"store": {
					Type: "string", Label: "Context store", Order: 6, Widget: registry.WidgetText, Default: "", Placeholder: "default",
					Description: "one on disk keeps the readings over a restart",
				},
			},
		},
		Help: `Meters for energy, water or parts only count up. This node sends what was added since the last reading.

**Output 1**: ` + "`msg.payload`" + ` is the consumption, ` + "`msg.counter`" + ` has ` + "`delta`" + ` (the same), ` + "`total`, `reading`, `previous`, `seconds`, `perHour`" + ` (kWh per hour are kW) and ` + "`event`" + `. Every ` + "`msg.topic`" + ` is a meter of its own. The time is ` + "`msg.timestamp`" + ` if there is one, otherwise now.

**Starts over at**: a meter with 16 bits goes from 65535 to 0. The node counts on; ` + "`event`" + ` is ` + "`overflow`" + `. This works if the meter counts less than a tenth of its range between two readings. **At most per hour**, if set, decides instead.

**Readings that cannot be right**, lower than before or more than possible at once, go to **output 2** with the event ` + "`lower` or `jump`" + ` and are not counted. The next reading decides:

- It fits the time before: the reading was wrong. Nothing is lost.
- It fits the odd one: the meter was reset or replaced. It counts from there, with the event ` + "`reset`" + `. What it counted between the last good reading and the reset is unknown.

The very first reading goes to output 2 as well (` + "`first`" + `).

` + "`msg.reset`" + ` forgets the meter of ` + "`msg.topic`" + ` and its total, without a topic all.

The readings outlive a new deploy. For them to outlive a restart, choose a context store on disk; then the consumption in between is counted too.`,
		Icon: "gauge",
		Tags: []string{"counter", "meter", "energy", "consumption", "delta", "overflow", "kwh"},
	})
	if err != nil {
		panic(err)
	}
}
