// Package statemachine provides the node that keeps in which state something
// is, such as a machine: which event leads from which state to which, and how
// long each lasted.
package statemachine

import (
	"context"
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/GrimbiXcode/Go-RED/internal/nodes/base"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
	"github.com/GrimbiXcode/Go-RED/internal/typedvalue"
)

const (
	portChanged = iota
	portSame
)

// Values of transition.on.
const (
	onEvent     = "event"
	onCondition = "condition"
)

const (
	maxTopics = 1000
	keyPrefix = "machine " // and the topic, in the node's context
	// eventTimeout and eventReset are the events of the node's own.
	eventTimeout = "timeout"
	eventReset   = "reset"
	resetTotals  = "totals"
)

// state is a row of the states. After limit (0: never) it goes to then.
type state struct {
	name  string
	limit time.Duration
	then  string
}

type transition struct {
	from, to  string // from "": every state
	event     string
	condition *typedvalue.Value // instead of the event
}

// machine is the state of one topic.
type machine struct {
	State string    `json:"state"`
	Since time.Time `json:"since"`
	// Seconds are those of the states that are over, from Begun on.
	Seconds map[string]float64 `json:"seconds"`
	Begun   time.Time          `json:"begun"`
	Changes int                `json:"changes"`
}

// totals adds the state that lasts until now.
func (m *machine) totals(now time.Time) map[string]any {
	out := make(map[string]any, len(m.Seconds)+1)
	for name, seconds := range m.Seconds {
		out[name] = millis(seconds)
	}
	out[m.State] = millis(m.Seconds[m.State] + m.lasted(now))
	return out
}

// millis rounds seconds to milliseconds.
func millis(seconds float64) float64 { return math.Round(seconds*1000) / 1000 }

// lasted is how long the state lasts, as far as it counts for the totals.
func (m *machine) lasted(now time.Time) float64 {
	from := m.Since
	if m.Begun.After(from) {
		from = m.Begun
	}
	return max(now.Sub(from).Seconds(), 0)
}

// Node is a state machine; every msg.topic is a machine of its own.
type Node struct {
	event       typedvalue.Value
	states      []state
	transitions []transition
	storeName   string
	now         func() time.Time

	mu       sync.Mutex
	rt       *registry.NodeRuntime
	store    registry.ContextStore
	machines map[string]*machine
	wake     chan struct{} // the next limit has changed
	told     registry.Status
}

// Open implements registry.Opener: it goes on with the states of before.
func (n *Node) Open(rt *registry.NodeRuntime) error {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.rt, n.store = rt, rt.Context(registry.ContextScopeNode, n.storeName)
	n.machines, n.wake = map[string]*machine{}, make(chan struct{}, 1)
	if n.store == nil {
		return nil
	}
	for _, key := range n.store.Keys() {
		topic, ok := strings.CutPrefix(key, keyPrefix)
		m := &machine{}
		// A state that was taken out of the list begins anew.
		if ok && base.LoadState(n.store, key, m) && n.find(m.State) != nil {
			n.machines[topic] = m
		}
	}
	n.showLocked()
	return nil
}

func (n *Node) find(name string) *state {
	for i := range n.states {
		if n.states[i].name == name {
			return &n.states[i]
		}
	}
	return nil
}

func (n *Node) keepLocked(topic string, m *machine) {
	base.KeepState(n.store, keyPrefix+topic, m)
}

// Receive implements registry.InputNode.
func (n *Node) Receive(ctx context.Context, msg registry.Msg, _ registry.Output) error {
	topic, _ := msg["topic"].(string)
	if reset, there := msg["reset"]; there && reset != nil && reset != false {
		n.reset(msg, topic, reset == resetTotals)
		return nil
	}
	now := n.now()
	at, err := base.ReadingTime(msg, now)
	if err != nil {
		return fmt.Errorf("state machine: %w", err)
	}
	if at.After(now) {
		at = now
	}

	n.mu.Lock()
	m := n.machines[topic]
	if m == nil {
		if len(n.machines) >= maxTopics {
			n.mu.Unlock()
			return fmt.Errorf("state machine: this node has %d topics already", maxTopics)
		}
		m = &machine{State: n.states[0].name, Since: at, Begun: at, Seconds: map[string]float64{}}
		n.machines[topic] = m
		n.keepLocked(topic, m)
	}
	// A limit that is over comes before the message, also if the timer is late.
	out := n.expireLocked(topic, m, at)
	if at.Before(m.Since) {
		at = m.Since // it came late; a state cannot end before it began
	}
	msg["state"] = m.info("", "", 0, at)
	to, event, err := n.choose(ctx, msg, m.State)
	port := portSame
	if err == nil && to != "" {
		n.changeLocked(topic, m, msg, to, event, at)
		msg["payload"] = to
		port = portChanged
	}
	n.showLocked()
	n.mu.Unlock()
	n.signal()

	n.send(out)
	if err != nil {
		return fmt.Errorf("state machine: %w", err)
	}
	n.rt.Send(port, msg)
	return nil
}

// choose returns the state to change into, "" to stay, and what led there.
func (n *Node) choose(ctx context.Context, msg registry.Msg, from string) (to, event string, err error) {
	resolver := base.Resolver(ctx, msg)
	raw, err := n.event.Resolve(resolver)
	if err != nil {
		return "", "", fmt.Errorf("the event: %w", err)
	}
	if raw != nil {
		event = base.ToString(raw)
	}
	for i, t := range n.transitions {
		if t.from != "" && t.from != from || t.to == from {
			continue
		}
		if t.condition == nil {
			if raw != nil && t.event == event {
				return t.to, event, nil
			}
			continue
		}
		value, err := t.condition.Resolve(resolver)
		if err != nil {
			return "", "", fmt.Errorf("the condition of transition %d: %w", i+1, err)
		}
		if yes, ok := value.(bool); value != nil && !ok {
			return "", "", fmt.Errorf("the condition of transition %d is %s, not true or false", i+1, base.Quoted(value))
		} else if yes {
			return t.to, t.condition.Value, nil
		}
	}
	return "", "", nil
}

// info is msg.state.
func (m *machine) info(previous, event string, seconds float64, now time.Time) map[string]any {
	out := map[string]any{"name": m.State, "since": float64(m.Since.UnixMilli()), "totals": m.totals(now), "from": float64(m.Begun.UnixMilli()), "changes": float64(m.Changes)}
	if previous != "" {
		out["previous"], out["event"], out["seconds"] = previous, event, millis(seconds)
	} else {
		out["seconds"] = millis(max(now.Sub(m.Since).Seconds(), 0))
	}
	return out
}

func (n *Node) changeLocked(topic string, m *machine, msg registry.Msg, to, event string, at time.Time) {
	previous, seconds := m.State, max(at.Sub(m.Since).Seconds(), 0)
	m.Seconds[previous] += m.lasted(at)
	m.State, m.Since = to, at
	m.Changes++
	n.keepLocked(topic, m)
	msg["state"] = m.info(previous, event, seconds, at)
}

// expireLocked makes the changes whose time has come and returns their
// messages.
func (n *Node) expireLocked(topic string, m *machine, now time.Time) (out []registry.Msg) {
	for range len(n.states) + 1 { // states that lead to each other must not go on for ever
		s := n.find(m.State)
		if s.limit <= 0 || now.Before(m.Since.Add(s.limit)) {
			break
		}
		msg := registry.Msg{"payload": s.then, "topic": topic}
		n.changeLocked(topic, m, msg, s.then, eventTimeout, m.Since.Add(s.limit))
		out = append(out, msg)
	}
	return out
}

// reset begins anew, with one machine or without a topic with all. With
// totals only the times begin anew, after a message with the old ones.
func (n *Node) reset(msg registry.Msg, topic string, totals bool) {
	n.mu.Lock()
	now := n.now()
	var out []registry.Msg
	var same []registry.Msg
	for _, t := range n.topicsLocked() {
		if topic != "" && t != topic {
			continue
		}
		m := n.machines[t]
		out = append(out, n.expireLocked(t, m, now)...)
		report := registry.CloneMsg(msg)
		delete(report, "reset")
		report["topic"], report["payload"] = t, m.State
		if totals {
			report["state"] = m.info("", "", 0, now)
			same = append(same, report)
		} else if m.State != n.states[0].name {
			n.changeLocked(t, m, report, n.states[0].name, eventReset, now)
			report["payload"] = m.State
			out = append(out, report)
		} else {
			m.Since = now
		}
		m.Seconds, m.Begun, m.Changes = map[string]float64{}, now, 0
		n.keepLocked(t, m)
	}
	n.showLocked()
	n.mu.Unlock()
	n.signal()
	n.send(out)
	for _, m := range same {
		n.rt.Send(portSame, m)
	}
}

func (n *Node) topicsLocked() []string {
	all := make([]string, 0, len(n.machines))
	for t := range n.machines {
		all = append(all, t)
	}
	slices.Sort(all)
	return all
}

func (n *Node) send(changes []registry.Msg) {
	for _, m := range changes {
		n.rt.Send(portChanged, m)
	}
}

func (n *Node) signal() {
	select {
	case n.wake <- struct{}{}:
	default:
	}
}

// Start implements registry.Starter: it ends the states that have a limit.
func (n *Node) Start(ctx context.Context, _ registry.Output) error {
	for {
		n.mu.Lock()
		now, wait := n.now(), time.Minute // the clock can be set
		var out []registry.Msg
		for _, topic := range n.topicsLocked() {
			m := n.machines[topic]
			out = append(out, n.expireLocked(topic, m, now)...)
			if limit := n.find(m.State).limit; limit > 0 {
				wait = min(wait, max(m.Since.Add(limit).Sub(now), time.Millisecond))
			}
		}
		if len(out) > 0 {
			n.showLocked()
		}
		n.mu.Unlock()
		n.send(out)
		timer := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			timer.Stop()
			return nil
		case <-timer.C:
		case <-n.wake:
			timer.Stop()
		}
	}
}

func (n *Node) showLocked() {
	status := registry.Status{}
	switch len(n.machines) {
	case 0:
	case 1:
		for _, m := range n.machines {
			status = registry.Status{Fill: "blue", Shape: "dot", Text: m.State}
		}
	default:
		count := map[string]int{}
		for _, m := range n.machines {
			count[m.State]++
		}
		var parts []string
		for _, s := range n.states {
			if count[s.name] > 0 {
				parts = append(parts, fmt.Sprintf("%d %s", count[s.name], s.name))
			}
		}
		status = registry.Status{Fill: "blue", Shape: "dot", Text: strings.Join(parts, ", ")}
	}
	if status != n.told {
		n.told = status
		n.rt.Status(status)
	}
}

// SetConfig implements registry.Node.
func (n *Node) SetConfig(config map[string]any) error {
	c := base.Config(config)
	n.event = typedvalue.Value{Type: typedvalue.TypeMsg, Value: "payload"}
	if c.Has("event") {
		n.event = base.ParseValue(config["event"])
	}
	if err := n.event.Validate(); err != nil {
		return fmt.Errorf("state machine: the event: %w", err)
	}
	n.storeName, n.states, n.transitions = strings.TrimSpace(c.String("store", "")), nil, nil
	text := func(c base.Config, key string) string { return strings.TrimSpace(c.String(key, "")) }
	for i, raw := range c.Slice("states") {
		r, _ := raw.(map[string]any)
		s := state{name: text(r, "name"), limit: time.Duration(base.Config(r).Float("limit", 0) * float64(time.Second)), then: text(r, "then")}
		switch {
		case s.name == "":
			return fmt.Errorf("state machine: state %d has no name", i+1)
		case n.find(s.name) != nil:
			return fmt.Errorf("state machine: there are two states %q", s.name)
		case s.limit < 0:
			return fmt.Errorf("state machine: %s cannot last less than nothing", s.name)
		}
		n.states = append(n.states, s)
	}
	if len(n.states) == 0 {
		return errors.New("state machine: a state is required")
	}
	for _, s := range n.states {
		if s.limit > 0 && (n.find(s.then) == nil || s.then == s.name) {
			return fmt.Errorf("state machine: %s ends after a time: choose another state that follows, not %q", s.name, s.then)
		}
	}
	for i, raw := range c.Slice("transitions") {
		r, _ := raw.(map[string]any)
		t := transition{from: text(r, "from"), to: text(r, "to"), event: text(r, "event")}
		wrap := func(err error) error { return fmt.Errorf("state machine: transition %d: %w", i+1, err) }
		if t.from != "" && n.find(t.from) == nil {
			return wrap(fmt.Errorf("there is no state %q", t.from))
		}
		if n.find(t.to) == nil {
			return wrap(fmt.Errorf("there is no state %q", t.to))
		}
		switch on := base.Config(r).String("on", onEvent); on {
		case onEvent:
			if t.event == "" {
				return wrap(errors.New("it has no event"))
			}
		case onCondition:
			t.condition = &typedvalue.Value{Type: typedvalue.TypeJSONata, Value: text(r, "condition")}
			if t.condition.Value == "" {
				return wrap(errors.New("it has no condition"))
			}
			if err := t.condition.Validate(); err != nil {
				return wrap(err)
			}
		default:
			return wrap(fmt.Errorf("unknown value %q for on", on))
		}
		n.transitions = append(n.transitions, t)
	}
	return nil
}

func init() {
	on := func(v string) *registry.Condition { return &registry.Condition{Property: "on", Values: []string{v}} }
	row := func(name string, limit float64, then string) map[string]any {
		return map[string]any{"name": name, "limit": limit, "then": then}
	}
	arrow := func(from, event, to string) map[string]any {
		return map[string]any{"from": from, "on": onEvent, "event": event, "condition": "", "to": to}
	}
	err := registry.GetGlobalRegistry().RegisterFactory("state machine", func() registry.Node { return &Node{now: time.Now} }, registry.NodeMetadata{
		ID:          "state machine",
		Type:        "state machine",
		Name:        "State machine",
		Description: "Keeps states, their changes and how long they last",
		Category:    "function",
		Icon:        "workflow",
		Tags:        []string{"function", "state", "machine", "transition", "duration", "downtime"},
		Inputs:      []registry.Port{{ID: "input", Name: "Input", Description: "Events; msg.reset = true begins anew, \"totals\" only the times", Required: true}},
		Outputs: []registry.Port{
			{ID: "output", Name: "Changed", Description: "The new state in msg.payload, more in msg.state", Required: true},
			{ID: "same", Name: "No change", Description: "Messages that changed nothing, with msg.state"},
		},
		ConfigSchema: registry.Schema{Required: []string{"states"}, Properties: map[string]registry.Property{
			"states": {Type: "array", Label: "States", Order: 1, Widget: registry.WidgetList, Description: "The first one is the beginning",
				Default: []any{row("stopped", 0, ""), row("running", 0, "")},
				Items: &registry.Schema{Properties: map[string]registry.Property{
					"name":  {Type: "string", Default: "", Label: "Name", Order: 1, Widget: registry.WidgetText},
					"limit": {Type: "number", Default: 0.0, Min: base.FloatPtr(0), Label: "Ends after (0: never)", Order: 2, Widget: registry.WidgetDuration, Unit: "s"},
					"then":  {Type: "string", Default: "", Label: "State that follows then", Order: 3, Widget: registry.WidgetText},
				}}},
			"transitions": {Type: "array", Label: "Transitions", Order: 2, Widget: registry.WidgetList, Description: "The first one that fits counts",
				Default: []any{arrow("stopped", "start", "running"), arrow("running", "stop", "stopped")},
				Items: &registry.Schema{Properties: map[string]registry.Property{
					"from": {Type: "string", Default: "", Label: "From", Placeholder: "every state", Order: 1, Widget: registry.WidgetText},
					"on": {Type: "string", Default: onEvent, Label: "When", Order: 2, Widget: registry.WidgetSelect, Options: []registry.Option{
						{Value: onEvent, Label: "The event is"}, {Value: onCondition, Label: "An expression is true"},
					}},
					"event":     {Type: "string", Default: "", Label: "Event", Order: 3, Widget: registry.WidgetText, VisibleWhen: on(onEvent)},
					"condition": {Type: "string", Default: "", Label: "Expression (JSONata)", Placeholder: "payload.speed > 0", Order: 4, Widget: registry.WidgetText, VisibleWhen: on(onCondition)},
					"to":        {Type: "string", Default: "", Label: "To", Order: 5, Widget: registry.WidgetText},
				}}},
			"event": {Type: "object", Default: map[string]any{"type": "msg", "value": "payload"}, Label: "Event", Order: 3, Widget: registry.WidgetTypedInput,
				TypedInput: &registry.TypedInputOptions{Types: []string{"msg", "jsonata"}, Default: "msg"}, Description: "Where a message has it"},
			"store": {Type: "string", Default: "", Label: "Context store", Placeholder: "default", Order: 4, Widget: registry.WidgetText,
				Description: "one on disk keeps the states over a restart"},
		}},
		Help: "**In which state is the machine, and since when?** Name the states and what leads from one to another: an event, by default the text in `msg.payload`, or an expression such as `payload.speed > 0`. Every `msg.topic` is a machine of its own.\n\n" +
			"A change leaves at the first output with the new state in `msg.payload`. What changes nothing leaves at the second one with `msg.payload` as it was. Both have `msg.state`:\n\n" +
			"- `name` and `since` (ms); after a change `previous`, `event` and `seconds`, how long that lasted, otherwise the seconds until now\n- `totals`: the seconds in each state since `from`, and the number of `changes`\n\n" +
			"**After a time.** A state can end on its own: *waiting* becomes *stopped* after five minutes. The event is `timeout` then.\n\n" +
			"**Times for each shift.** `msg.reset = \"totals\"`, for example from a `scheduler` when a shift ends, sends the totals at the second output and counts from zero, without changing the state. `msg.reset = true` goes back to the first state. Without a topic both are for all.\n\n" +
			"`msg.timestamp` is the time of an event if there is one. An event that arrives after a later one counts from that one on. While the server is off the state goes on, and its time counts. Choose a context store on disk to keep it.\n\n" +
			"This node watches a machine. It is no replacement for the control or a safety function.",
	})
	if err != nil {
		panic(err)
	}
}
