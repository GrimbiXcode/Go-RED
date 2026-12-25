// Package health provides the node with which a flow says whether it is
// healthy. The server shows it to probes and monitoring systems.
package health

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/GrimbiXcode/Go-RED/internal/nodes/base"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
	"github.com/GrimbiXcode/Go-RED/internal/typedvalue"
)

const (
	maxTopics = 1000
	maxText   = 200
	stateKey  = "checks"
)

// Fault is one thing that is wrong.
type Fault struct {
	Topic string    `json:"topic"`
	Text  string    `json:"text"`
	Since time.Time `json:"since"`
}

// Report is what a running health node says.
type Report struct {
	FlowID, NodeID string
	Name           string
	// Critical means that the server is not ready while there is a fault.
	Critical bool
	Faults   []Fault
}

var (
	reportsMu sync.Mutex
	reports   = map[*Node]Report{}
)

// Reports lists what all running health nodes say.
func Reports() []Report {
	reportsMu.Lock()
	defer reportsMu.Unlock()
	return slices.SortedFunc(maps.Values(reports), func(a, b Report) int {
		return strings.Compare(a.FlowID+"\x00"+a.NodeID, b.FlowID+"\x00"+b.NodeID)
	})
}

// check is the state of one topic, kept in the node's context.
type check struct {
	Topic string `json:"topic"`
	// Any stands for whatever comes first, as long as nothing came.
	Any     bool      `json:"any,omitempty"`
	Healthy bool      `json:"healthy"`
	Text    string    `json:"text"`
	Since   time.Time `json:"since"` // of the fault

	heard time.Time
}

// Node judges messages. Every msg.topic is a check of its own, and the node
// is healthy if all are.
type Node struct {
	Title     string
	Value     typedvalue.Value
	TrueFault bool // true means a fault
	Text      string
	Timeout   time.Duration
	Critical  bool
	// Pending is a fault until the first message.
	Pending bool
	Store   string

	mu      sync.Mutex
	rt      *registry.NodeRuntime
	checks  map[string]*check
	healthy bool
	closed  bool
	wake    chan struct{}
	now     func() time.Time
}

// Open implements registry.Opener: it goes on with what was said before.
func (n *Node) Open(rt *registry.NodeRuntime) error {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.rt = rt
	now := n.now()
	var kept []*check
	base.LoadState(n.store(), stateKey, &kept)
	for _, c := range kept {
		if c != nil && !c.Any {
			c.heard = now
			n.checks[c.Topic] = c
		}
	}
	if len(n.checks) == 0 && (n.Pending || n.Timeout > 0) {
		n.checks[""] = &check{Any: true, Healthy: !n.Pending, Text: "no message yet", Since: now, heard: now}
	}
	n.healthy = len(n.faults()) == 0
	n.publish()
	return nil
}

// Close implements registry.Closeable.
func (n *Node) Close() error {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.closed = true
	reportsMu.Lock()
	delete(reports, n)
	reportsMu.Unlock()
	return nil
}

func (n *Node) store() registry.ContextStore {
	return n.rt.Context(registry.ContextScopeNode, n.Store)
}

// faults needs n.mu.
func (n *Node) faults() []Fault {
	var out []Fault
	for _, topic := range slices.Sorted(maps.Keys(n.checks)) {
		if c := n.checks[topic]; !c.Healthy {
			out = append(out, Fault{c.Topic, c.Text, c.Since})
		}
	}
	return out
}

// publish shows the state everywhere. It needs n.mu.
func (n *Node) publish() {
	if n.closed {
		return
	}
	faults := n.faults()
	r := Report{Name: n.Title, Critical: n.Critical, Faults: faults}
	if n.rt != nil {
		r.FlowID, r.NodeID = n.rt.FlowID, n.rt.NodeID
	}
	reportsMu.Lock()
	reports[n] = r
	reportsMu.Unlock()
	s := registry.Status{Fill: "green", Shape: "dot", Text: "healthy"}
	switch {
	case len(faults) == 1:
		s = registry.Status{Fill: "red", Shape: "dot", Text: describe(faults[0])}
	case len(faults) > 1:
		s = registry.Status{Fill: "red", Shape: "dot", Text: fmt.Sprintf("%d faults", len(faults))}
	}
	n.rt.Status(s)
}

func describe(f Fault) string {
	if f.Topic == "" {
		return f.Text
	}
	return f.Topic + ": " + f.Text
}

// changed keeps and shows the state, and returns a message if the node
// became healthy or stopped being it. It needs n.mu.
func (n *Node) changed() []registry.Msg {
	base.KeepState(n.store(), stateKey, slices.Collect(maps.Values(n.checks)))
	n.publish()
	faults := n.faults()
	if n.healthy == (len(faults) == 0) {
		return nil
	}
	n.healthy = len(faults) == 0
	list := []any{}
	for _, f := range faults {
		list = append(list, map[string]any{"topic": f.Topic, "text": f.Text, "since": Stamp(f.Since)})
	}
	return []registry.Msg{{"topic": n.Title, "payload": n.healthy, "health": map[string]any{"healthy": n.healthy, "name": n.Title, "faults": list}}}
}

// Stamp writes a time as this package shows it.
func Stamp(t time.Time) string { return t.UTC().Format("2006-01-02T15:04:05.000Z") }

// set needs n.mu. It reports whether anything is different now.
func (c *check) set(healthy bool, text string, now time.Time) bool {
	if healthy {
		text = ""
	}
	if c.Healthy == healthy && c.Text == text {
		return false
	}
	if c.Healthy || healthy {
		c.Since = now
	}
	c.Healthy, c.Text = healthy, text
	return true
}

// Start implements registry.Starter: it notices when messages stay away.
func (n *Node) Start(ctx context.Context, out registry.Output) error {
	timer := time.NewTimer(time.Hour)
	defer timer.Stop()
	for {
		n.mu.Lock()
		send, next := n.expire(n.now())
		wait := time.Hour
		if !next.IsZero() {
			wait = max(0, next.Sub(n.now()))
		}
		n.mu.Unlock()
		for _, msg := range send {
			_ = registry.SendWait(ctx, out, 0, msg) // a loss is counted, otherwise the flow stops
		}
		timer.Reset(wait)
		select {
		case <-ctx.Done():
			return nil
		case <-timer.C:
		case <-n.wake:
		}
	}
}

// expire needs n.mu.
func (n *Node) expire(now time.Time) (send []registry.Msg, next time.Time) {
	if n.Timeout == 0 {
		return nil, time.Time{}
	}
	different := false
	for _, c := range n.checks {
		if due := c.heard.Add(n.Timeout); due.After(now) {
			if next.IsZero() || due.Before(next) {
				next = due
			}
		} else if c.set(false, "no message for more than "+base.DurationText(n.Timeout), now) {
			different = true
		}
	}
	if different {
		send = n.changed()
	}
	return send, next
}

// Receive implements registry.InputNode.
func (n *Node) Receive(ctx context.Context, msg registry.Msg, out registry.Output) error {
	topic, _ := msg["topic"].(string)
	if reset, ok := msg["reset"]; ok && reset != nil && reset != false {
		n.mu.Lock()
		if topic == "" {
			clear(n.checks)
		} else {
			delete(n.checks, topic)
		}
		send := n.changed()
		n.mu.Unlock()
		for _, m := range send {
			out.Send(0, m)
		}
		return nil
	}
	raw, err := n.Value.Resolve(base.Resolver(ctx, msg))
	if err != nil {
		return fmt.Errorf("health: %w", err)
	}
	value, ok := base.ToBool(raw)
	if f, isNumber := base.ToFloat(raw); isNumber && (f == 0 || f == 1) {
		value, ok = f == 1, true
	}
	if !ok {
		return fmt.Errorf("health: the value must be true or false, not %s", base.Quoted(raw))
	}
	healthy, text := value != n.TrueFault, "fault"
	if !healthy && n.Text != "" {
		text = base.RenderTemplate(n.Text, msg)
		if r := []rune(text); len(r) > maxText {
			text = string(r[:maxText-1]) + "…"
		}
	}

	n.mu.Lock()
	now := n.now()
	if first := n.checks[""]; first != nil && first.Any {
		delete(n.checks, "")
	}
	c := n.checks[topic]
	different := c == nil
	if c == nil {
		if len(n.checks) >= maxTopics {
			n.mu.Unlock()
			return fmt.Errorf("health: this node has %d topics already", maxTopics)
		}
		c = &check{Topic: topic, Healthy: true, Since: now}
		n.checks[topic] = c
	}
	c.heard = now
	if c.set(healthy, text, now) {
		different = true
	}
	var send []registry.Msg
	if different {
		send = n.changed()
		select {
		case n.wake <- struct{}{}:
		default:
		}
	}
	n.mu.Unlock()
	for _, m := range send {
		out.Send(0, m)
	}
	return nil
}

// SetConfig implements registry.Node.
func (n *Node) SetConfig(config map[string]any) error {
	c := base.Config(config)
	n.Title = strings.TrimSpace(c.String("title", ""))
	n.Value = typedvalue.Value{Type: typedvalue.TypeMsg, Value: "payload"}
	if raw, ok := config["value"]; ok {
		n.Value = base.ParseValue(raw)
	}
	switch meaning := c.String("meaning", "healthy"); meaning {
	case "healthy", "fault":
		n.TrueFault = meaning == "fault"
	default:
		return fmt.Errorf("health: unknown meaning %q", meaning)
	}
	n.Text = strings.TrimSpace(c.String("text", ""))
	n.Critical = c.Bool("critical", true)
	n.Pending = c.Bool("pending", false)
	n.Store = strings.TrimSpace(c.String("store", ""))
	timeout := c.Float("timeout", 0)
	if !(timeout >= 0 && timeout <= 366*24*3600) || timeout > 0 && timeout < 0.1 {
		return fmt.Errorf("health: the time without a message must be from 0.1 seconds to one year, or 0")
	}
	n.Timeout = time.Duration(timeout * float64(time.Second))
	n.checks, n.wake = map[string]*check{}, make(chan struct{}, 1)
	if n.now == nil {
		n.now = time.Now
	}
	return nil
}

func init() {
	err := registry.GetGlobalRegistry().RegisterFactory("health", func() registry.Node { return &Node{} }, registry.NodeMetadata{
		ID:          "health",
		Type:        "health",
		Name:        "Health",
		Description: "Says whether the flow is healthy, for probes and monitoring",
		Category:    "function",
		Inputs:      []registry.Port{{ID: "input", Name: "Input", Description: "Message that says healthy or not", Required: true}},
		Outputs:     []registry.Port{{ID: "output", Name: "Changed", Description: "The node became healthy, or stopped being it"}},
		ConfigSchema: registry.Schema{
			Properties: map[string]registry.Property{
				"title": {Type: "string", Label: "Title", Order: 1, Widget: registry.WidgetText, Default: "", Placeholder: "Meters", Description: "the name in the monitoring system"},
				"value": {
					Type: "object", Label: "Value", Order: 2, Widget: registry.WidgetTypedInput,
					Default:    map[string]any{"type": "msg", "value": "payload"},
					TypedInput: &registry.TypedInputOptions{Types: registry.ValueTypes, Default: "msg"},
				},
				"meaning": {
					Type: "string", Label: "True means", Order: 3, Widget: registry.WidgetSelect, Default: "healthy",
					Options: []registry.Option{{Value: "healthy", Label: "healthy"}, {Value: "fault", Label: "a fault"}},
				},
				"text": {
					Type: "string", Label: "Text of a fault", Order: 4, Widget: registry.WidgetText, Default: "", Placeholder: "{{payload}}",
				},
				"timeout": {
					Type: "number", Label: "Fault without a message for", Order: 5, Widget: registry.WidgetDuration, Unit: "s", Default: 0, Min: base.FloatPtr(0),
					Description: "0 waits for ever",
				},
				"pending":  {Type: "boolean", Label: "Fault until the first message", Order: 6, Widget: registry.WidgetBoolean, Default: false},
				"critical": {Type: "boolean", Label: "The server is not ready while there is a fault", Order: 7, Widget: registry.WidgetBoolean, Default: true},
				"store": {
					Type: "string", Label: "Context store", Order: 8, Widget: registry.WidgetText, Default: "", Placeholder: "default",
					Description: "one on disk keeps the state over a restart",
				},
			},
		},
		Help: `Says to the outside whether this flow does its work. Each ` + "`msg.topic`" + ` is a check of its own; the node is healthy if all of them are.

**Value** has to be true or false (or 1 or 0). For a ` + "`watchdog`" + ` choose ` + "`msg.watchdog.missing`" + `, for an ` + "`alarm`" + ` ` + "`msg.alarm.active`" + `, each with **True means** a fault, and wire all outputs of these nodes here.

**Where it shows**

- ` + "`/api/ready`" + ` answers 200, or 503 while a node with **The server is not ready** has a fault, or a flow that should run does not. A load balancer or Kubernetes can ask there without a login; what is wrong is only told to those who may read the flows.
- ` + "`/metrics`" + ` has ` + "`gored_health_status`" + ` for every node, 1 or 0.

Turn **The server is not ready** off for faults that only somebody should know about: a load balancer takes a server that is not ready out of service.

**Fault without a message for** treats silence as a fault, of every topic by itself.

**Output**: a message when the node changes, ` + "`msg.payload`" + ` true or false and ` + "`msg.health`" + ` with the ` + "`faults`" + `.

` + "`msg.reset`" + ` forgets ` + "`msg.topic`" + `, without a topic all. The state outlives a deploy; for a restart, choose a context store on disk.`,
		Icon: "activity",
		Tags: []string{"health", "ready", "readiness", "probe", "monitoring", "kubernetes", "prometheus"},
	})
	if err != nil {
		panic(err)
	}
}
