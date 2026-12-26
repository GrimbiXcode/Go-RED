// Package escalate provides the node that passes an alarm on step by step
// until somebody takes care of it or it is over.
package escalate

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/GrimbiXcode/Go-RED/internal/msgcodec"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/base"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/oncall"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

const (
	maxSteps  = 50
	maxTopics = 1000
	stateKey  = "escalations"

	levelAlarm   = "alarm"
	levelWarning = "warning"

	// msg.escalation.event
	eventStep   = "step"
	eventRepeat = "repeat"
	eventEnded  = "ended"
)

// step is one output.
type step struct {
	name string
	port int
	// after is the time since the beginning.
	after time.Duration
	// onCall is an "on-call" node, or "".
	onCall string
	// alarms leaves warnings out.
	alarms bool
}

// told is an output that has got the message, and for whom.
type told struct {
	Port   int            `json:"port"`
	OnCall map[string]any `json:"onCall,omitempty"`
}

// escalation is the one of a topic. The exported fields are kept in the
// node's context.
type escalation struct {
	Topic   string          `json:"topic"`
	Since   time.Time       `json:"since"`
	Warning bool            `json:"warning,omitempty"`
	Message json.RawMessage `json:"message"` // the newest one, see msgcodec
	// Done are the ports of the steps that are over.
	Done []int `json:"done,omitempty"`
	// Told are all that have to know when it ends.
	Told []told `json:"told,omitempty"`
	// Last is the port of the last step, and At when it was told.
	Last int       `json:"last"`
	At   time.Time `json:"at"`
}

// Node escalates messages by their topic.
type Node struct {
	// Repeat is how often the last step is repeated; 0: never.
	Repeat  time.Duration
	TellEnd bool
	Store   string
	steps   []step // by time

	mu    sync.Mutex
	rt    *registry.NodeRuntime
	open  map[string]*escalation
	later []outgoing // ends that Start sends
	wake  chan struct{}
	now   func() time.Time
}

type outgoing struct {
	port int
	msg  registry.Msg
	// undo is called when the flow stops before the message is sent.
	undo func()
}

// Open implements registry.Opener: it goes on with what was open before.
func (n *Node) Open(rt *registry.NodeRuntime) error {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.rt = rt
	var kept []*escalation
	base.LoadState(rt.Context(registry.ContextScopeNode, n.Store), stateKey, &kept)
	for _, e := range kept {
		if e != nil {
			n.open[e.Topic] = e
		}
	}
	return nil
}

// Start implements registry.Starter: it sends each step when its time has
// come.
func (n *Node) Start(ctx context.Context, out registry.Output) error {
	timer := time.NewTimer(time.Hour)
	defer timer.Stop()
	for {
		n.mu.Lock()
		now := n.now()
		send := n.later
		n.later = nil
		wait := time.Hour
		for _, e := range n.sorted() {
			due, next := n.due(e, now)
			send = append(send, due...)
			if !next.IsZero() {
				wait = min(wait, max(0, next.Sub(now)))
			}
		}
		if len(send) > 0 {
			n.keep()
		}
		n.report()
		n.mu.Unlock()
		for i, o := range send {
			if registry.SendWait(ctx, out, o.port, o.msg) == nil || ctx.Err() == nil {
				continue // sent, or lost and counted
			}
			// The flow stops: after a restart it is their turn again.
			n.mu.Lock()
			for _, o := range slices.Backward(send[i:]) {
				if o.undo != nil {
					o.undo()
				}
			}
			n.keep()
			n.mu.Unlock()
			return nil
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

// sorted returns what is open, the oldest first. It needs n.mu.
func (n *Node) sorted() []*escalation {
	return slices.SortedFunc(maps.Values(n.open), func(a, b *escalation) int {
		return cmp.Or(a.Since.Compare(b.Since), strings.Compare(a.Topic, b.Topic))
	})
}

// applies reports whether s is for e.
func (s step) applies(e *escalation) bool { return !s.alarms || !e.Warning }

// due returns the messages of e whose time has come, and when to look
// again. It needs n.mu.
func (n *Node) due(e *escalation, now time.Time) (send []outgoing, next time.Time) {
	skipped := false // nobody was there for the step before
	for i, s := range n.steps {
		if !s.applies(e) || slices.Contains(e.Done, s.port) {
			continue
		}
		at := e.Since.Add(s.after)
		if at.After(now) && !skipped {
			return send, at
		}
		person, ok := n.person(s, now)
		if skipped = !ok; skipped {
			if slices.ContainsFunc(n.steps[i+1:], func(s step) bool { return s.applies(e) && !slices.Contains(e.Done, s.port) }) {
				e.Done = append(e.Done, s.port)
				continue
			}
			n.rt.Warn(fmt.Sprintf("escalate: %s: nobody is on call for step %q, the last one; it is sent without a person", e.Topic, s.name))
		}
		before := *e
		e.Done = append(slices.Clone(e.Done), s.port)
		e.tell(s.port, person)
		e.Last, e.At = s.port, now
		send = append(send, outgoing{s.port, n.message(e, eventStep, s, person, now), func() { *e = before }})
	}
	if n.Repeat == 0 || e.At.IsZero() {
		return send, time.Time{}
	}
	i := slices.IndexFunc(n.steps, func(s step) bool { return s.port == e.Last })
	if i < 0 || !n.steps[i].applies(e) {
		return send, time.Time{} // the step is gone, or not for a warning
	}
	if again := e.At.Add(n.Repeat); again.After(now) {
		return send, again
	}
	s, before := n.steps[i], *e
	person, _ := n.person(s, now)
	e.tell(s.port, person)
	e.At = now
	return append(send, outgoing{s.port, n.message(e, eventRepeat, s, person, now), func() { *e = before }}), now.Add(n.Repeat)
}

// person is who is on call for s; false if there should be somebody.
func (n *Node) person(s step, now time.Time) (map[string]any, bool) {
	if s.onCall == "" {
		return nil, true
	}
	schedule, err := oncall.Find(n.rt, s.onCall)
	if err != nil {
		n.rt.Warn(fmt.Sprintf("escalate: step %q: %s", s.name, err))
		return nil, false
	}
	p, ok := schedule.OnCall(now)
	if !ok {
		return nil, false
	}
	return p.Map(), true
}

func (e *escalation) tell(port int, person map[string]any) {
	same := func(t told) bool {
		return t.Port == port && (t.OnCall == nil && person == nil || t.OnCall != nil && person != nil && t.OnCall["name"] == person["name"])
	}
	if !slices.ContainsFunc(e.Told, same) {
		e.Told = append(slices.Clone(e.Told), told{port, person})
	}
}

// message is the newest message of e for a step.
func (n *Node) message(e *escalation, event string, s step, person map[string]any, now time.Time) registry.Msg {
	msg, err := msgcodec.Decode(e.Message)
	if err != nil { // the kept state was changed by hand
		msg = registry.Msg{"payload": e.Topic}
	}
	return n.address(msg, e, event, s, person, now)
}

func (n *Node) address(msg registry.Msg, e *escalation, event string, s step, person map[string]any, now time.Time) registry.Msg {
	msg["topic"] = e.Topic
	msg["escalation"] = map[string]any{
		"event": event, "step": s.port + 1, "name": s.name, "since": stamp(e.Since), "time": stamp(now),
		"seconds": max(0, now.Sub(e.Since)).Seconds(),
	}
	delete(msg, "onCall")
	if person != nil {
		msg["onCall"] = maps.Clone(person)
		if email, _ := person["email"].(string); email != "" {
			msg["to"] = email
		}
	}
	return msg
}

func stamp(t time.Time) string { return t.UTC().Format("2006-01-02T15:04:05.000Z") }

// What a message does.
const (
	begins = iota
	changes
	ends
	nothing
)

// read says what msg does and why.
func read(msg registry.Msg) (does int, warning bool, reason string) {
	if alarm, ok := msg["alarm"].(map[string]any); ok {
		event, _ := alarm["event"].(string)
		warning = alarm["level"] == levelWarning
		switch event {
		case "raised":
			return begins, warning, ""
		case "lowered":
			return changes, warning, ""
		case "cleared", "acknowledged", "shelved":
			return ends, false, event
		case "unshelved": // raised follows if it is still there
			return nothing, false, ""
		}
	}
	if watched, ok := msg["watchdog"].(map[string]any); ok && watched["missing"] == false {
		return ends, false, "back"
	}
	if msg["acknowledge"] == true {
		return ends, false, "acknowledged"
	}
	if reset, ok := msg["reset"]; ok && reset != nil && reset != false {
		return ends, false, "reset"
	}
	return begins, msg["level"] == levelWarning, ""
}

// speaks reports whether msg comes from a node that says itself, for one
// topic, what happened, and is not a command.
func speaks(msg registry.Msg) bool {
	_, alarm := msg["alarm"].(map[string]any)
	_, watchdog := msg["watchdog"].(map[string]any)
	return alarm || watchdog
}

// Receive implements registry.InputNode.
func (n *Node) Receive(_ context.Context, msg registry.Msg, _ registry.Output) error {
	topic, _ := msg["topic"].(string)
	does, warning, reason := read(msg)
	n.mu.Lock()
	defer n.mu.Unlock()
	switch does {
	case nothing:
		return nil
	case ends:
		about := speaks(msg)
		for _, e := range n.sorted() {
			// Without a topic a command is for all, an alarm only for itself.
			if e.Topic == topic || topic == "" && !about {
				n.end(e, msg, reason)
			}
		}
	default:
		e := n.open[topic]
		if e == nil && does == changes {
			return nil // somebody has taken care of it
		}
		// The connection of an HTTP request cannot be kept, and need not be.
		raw, _, err := msgcodec.Encode(msg, "req", "res")
		if err != nil {
			return registry.Permanent(fmt.Errorf("escalate: the message cannot be kept: %w", err))
		}
		if e == nil {
			if len(n.open) >= maxTopics {
				return fmt.Errorf("escalate: %d topics are open already", maxTopics)
			}
			e = &escalation{Topic: topic, Since: n.now(), Last: -1}
			n.open[topic] = e
		} else if e.Warning && !warning {
			// Worse than before: it begins anew.
			e.Since, e.Done, e.Last, e.At = n.now(), nil, -1, time.Time{}
		}
		e.Message, e.Warning = raw, warning
	}
	n.keep()
	select {
	case n.wake <- struct{}{}:
	default:
	}
	return nil
}

// end closes e and tells everybody who has heard of it. It needs n.mu.
func (n *Node) end(e *escalation, cause registry.Msg, reason string) {
	delete(n.open, e.Topic)
	if !n.TellEnd {
		return
	}
	now := n.now()
	for _, t := range e.Told {
		i := slices.IndexFunc(n.steps, func(s step) bool { return s.port == t.Port })
		if i < 0 {
			continue // the step is gone
		}
		s := n.steps[i]
		var msg registry.Msg
		if speaks(cause) {
			msg = n.address(registry.CloneMsg(cause), e, eventEnded, s, t.OnCall, now)
		} else {
			msg = n.message(e, eventEnded, s, t.OnCall, now)
			msg["payload"] = base.ToString(msg["payload"]) + ": " + reason
			msg["level"] = "info"
		}
		msg["escalation"].(map[string]any)["reason"] = reason
		n.later = append(n.later, outgoing{port: s.port, msg: msg})
	}
}

// keep needs n.mu.
func (n *Node) keep() {
	store := n.rt.Context(registry.ContextScopeNode, n.Store)
	if store == nil {
		return
	}
	if len(n.open) == 0 {
		store.Delete(stateKey)
		return
	}
	base.KeepState(store, stateKey, slices.Collect(maps.Values(n.open)))
}

// report shows at the node how far it has gone. It needs n.mu.
func (n *Node) report() {
	s := registry.Status{Fill: "green", Shape: "dot", Text: "nothing open"}
	if len(n.open) > 0 {
		furthest := 0
		for _, e := range n.open {
			for i, s := range n.steps {
				if s.port == e.Last {
					furthest = max(furthest, i+1)
				}
			}
		}
		s = registry.Status{Fill: "red", Shape: "dot", Text: fmt.Sprintf("%d open, step %d", len(n.open), furthest)}
	}
	n.rt.Status(s)
}

// SetConfig implements registry.Node.
func (n *Node) SetConfig(config map[string]any) error {
	c := base.Config(config)
	n.TellEnd, n.Store = c.Bool("tellEnd", true), strings.TrimSpace(c.String("store", ""))
	repeat := c.Float("repeat", 0)
	const most = 366 * 24 * 3600
	if !(repeat >= 0 && repeat <= most) || repeat > 0 && repeat < 1 {
		return fmt.Errorf("escalate: the time to repeat must be from 1 second to one year, or 0")
	}
	n.Repeat = time.Duration(repeat * float64(time.Second))
	n.steps = nil
	for i, raw := range c.Slice("steps") {
		m, _ := raw.(map[string]any)
		r := base.Config(m)
		s := step{name: strings.TrimSpace(r.String("name", "")), port: i, onCall: r.String("onCall", ""), alarms: r.String("level", "") == levelAlarm}
		if s.name == "" {
			s.name = fmt.Sprint(i + 1)
		}
		after := r.Float("after", 0)
		if !(after >= 0 && after <= most) {
			return fmt.Errorf("escalate: step %d: the time must be from 0 to one year", i+1)
		}
		s.after = time.Duration(after * float64(time.Second))
		n.steps = append(n.steps, s)
	}
	if len(n.steps) == 0 || len(n.steps) > maxSteps {
		return fmt.Errorf("escalate: there must be 1 to %d steps", maxSteps)
	}
	slices.SortStableFunc(n.steps, func(a, b step) int { return cmp.Compare(a.after, b.after) })
	n.open, n.wake = map[string]*escalation{}, make(chan struct{}, 1)
	if n.now == nil {
		n.now = time.Now
	}
	return nil
}
