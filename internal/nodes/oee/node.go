// Package oee provides the node that calculates the overall equipment
// effectiveness of machines: availability × performance × quality, for each
// shift or day, with the reasons for stops.
package oee

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/GrimbiXcode/Go-RED/internal/nodes/base"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/workcalendar"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
	"github.com/GrimbiXcode/Go-RED/internal/typedvalue"
)

const (
	portNow = iota
	portEnded
)

const (
	maxTopics = 200
	keyPrefix = "oee " // and the topic, in the node's context
	// maxGap is how long a machine can be unheard of, while the server is
	// off, before it begins anew.
	maxGap = 31 * 24 * time.Hour

	perShift = "shift"
	perDay   = "day"
)

// The values a message can have.
const (
	fieldRunning = "running"
	fieldGood    = "good"
	fieldBad     = "bad"
	fieldReason  = "reason"
	fieldCycle   = "cycle"
)

var fields = []string{fieldRunning, fieldReason, fieldGood, fieldBad, fieldCycle}

// Node is an oee node; every msg.topic is a machine of its own.
type Node struct {
	calendarID string
	per        string
	cycle      float64
	skip       []string // reasons that are planned
	values     map[string]typedvalue.Value
	every      time.Duration
	late       time.Duration
	storeName  string

	now func() time.Time

	mu       sync.Mutex
	rt       *registry.NodeRuntime
	store    registry.ContextStore
	plan     plan
	machines map[string]*machine
}

// Open implements registry.Opener: it goes on with what was counted.
func (n *Node) Open(rt *registry.NodeRuntime) error {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.rt, n.store, n.machines = rt, rt.Context(registry.ContextScopeNode, n.storeName), map[string]*machine{}
	n.plan = plan{zone: time.Local, shifts: n.per == perShift}
	if n.calendarID != "" {
		calendar, err := workcalendar.Find(rt, n.calendarID)
		if err != nil {
			return fmt.Errorf("oee: %w", err)
		}
		n.plan.calendar, n.plan.zone = calendar, calendar.Location()
	}
	if n.store == nil {
		return nil
	}
	for _, key := range n.store.Keys() {
		if topic, ok := strings.CutPrefix(key, keyPrefix); ok {
			m := &machine{}
			if base.LoadState(n.store, key, m) && n.now().Sub(m.At) < maxGap {
				if m.Stops == nil {
					m.Stops = map[string]float64{}
				}
				n.machines[topic] = m
			}
		}
	}
	return nil
}

// Receive implements registry.InputNode.
func (n *Node) Receive(ctx context.Context, msg registry.Msg, _ registry.Output) error {
	topic, _ := msg["topic"].(string)
	if reset, there := msg["reset"]; there && reset != nil && reset != false {
		n.forget(topic)
		return nil
	}
	news, err := n.read(ctx, msg)
	if err != nil {
		return fmt.Errorf("oee: %w", err)
	}
	now := n.now()
	at, err := base.ReadingTime(msg, now)
	if err != nil {
		return fmt.Errorf("oee: %w", err)
	}
	if at.After(now) {
		at = now
	}

	n.mu.Lock()
	m := n.machines[topic]
	if m == nil {
		if len(n.machines) >= maxTopics {
			n.mu.Unlock()
			return fmt.Errorf("oee: this node has %d machines already", maxTopics)
		}
		m = &machine{At: at, Cycle: n.cycle}
		m.begin(nil)
		n.machines[topic] = m
	}
	var ended []result
	if at.After(m.At) || m.Period == nil {
		ended = n.plan.advance(m, later(at, m.At), n.skip)
	}
	_, planned, _ := n.plan.at(m.At)
	news.apply(m, planned)
	base.KeepState(n.store, keyPrefix+topic, m)
	n.mu.Unlock()
	n.report(topic, ended)
	return nil
}

func later(a, b time.Time) time.Time {
	if a.After(b) {
		return a
	}
	return b
}

// news is what a message says; nil for what it does not.
type news struct {
	running          *bool
	reason           *string
	good, bad, cycle *float64
}

func (n *Node) read(ctx context.Context, msg registry.Msg) (out news, err error) {
	resolver := base.Resolver(ctx, msg)
	known := false
	for _, field := range fields {
		raw, err := n.values[field].Resolve(resolver)
		if err != nil {
			return out, fmt.Errorf("%s: %w", field, err)
		}
		if raw == nil {
			continue
		}
		known = true
		switch field {
		case fieldRunning:
			v, ok := base.ToBool(raw)
			if number, is := base.ToReading(raw); !ok && is { // such as a speed
				v, ok = number != 0, true
			}
			if !ok {
				return out, fmt.Errorf("running is %s, not true or false", base.Quoted(raw))
			}
			out.running = &v
		case fieldReason:
			v := strings.TrimSpace(base.ToString(raw))
			out.reason = &v
		default:
			v, ok := base.ToReading(raw)
			if !ok {
				return out, fmt.Errorf("%s is not a number: %s", field, base.Quoted(raw))
			}
			switch field {
			case fieldGood:
				out.good = &v
			case fieldBad:
				out.bad = &v
			default:
				if v <= 0 {
					return out, fmt.Errorf("the ideal time for a piece must be more than 0, not %s", base.Quoted(raw))
				}
				out.cycle = &v
			}
		}
	}
	if !known {
		return out, errors.New("the message has none of the values: running, reason, good, bad or cycle")
	}
	return out, nil
}

// apply takes over the news. Pieces count only in planned time, as the times
// do.
func (news news) apply(m *machine, planned bool) {
	if news.cycle != nil {
		m.Cycle = *news.cycle
	}
	if news.running != nil && *news.running != m.Running {
		m.endStop()
		m.Running, m.Reason = *news.running, ""
	}
	if news.reason != nil && !m.Running && *news.reason != m.Reason {
		if m.Reason != "" { // one stop followed the other
			m.endStop()
		}
		m.Reason = *news.reason
	}
	if !planned || m.Period == nil {
		return
	}
	for count, add := range map[*float64]*float64{&m.Good: news.good, &m.Bad: news.bad} {
		if add != nil {
			// A correction can take pieces back.
			before := *count
			*count = max(before+*add, 0)
			m.Ideal = max(m.Ideal+(*count-before)*m.Cycle, 0)
		}
	}
}

func (n *Node) forget(topic string) {
	n.mu.Lock()
	defer n.mu.Unlock()
	for t := range n.machines {
		if topic == "" || t == topic {
			delete(n.machines, t)
			if n.store != nil {
				n.store.Delete(keyPrefix + t)
			}
		}
	}
	n.rt.Status(registry.Status{})
}

func (n *Node) report(topic string, ended []result) {
	for _, r := range ended {
		n.rt.Send(portEnded, registry.Msg{"topic": topic, "payload": r.oee, "oee": r.Map(true)})
	}
}

// Start implements registry.Starter: it sends how things are, and what came
// of the periods that ended.
func (n *Node) Start(ctx context.Context, _ registry.Output) error {
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	next := n.now().Add(n.every)
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
		}
		now := n.now()
		due := n.every > 0 && !now.Before(next)
		if due || next.After(now.Add(n.every)) { // the clock can be set
			next = now.Add(n.every)
		}
		n.tick(now, due)
	}
}

func (n *Node) tick(now time.Time, due bool) {
	n.mu.Lock()
	topics := make([]string, 0, len(n.machines))
	for t := range n.machines {
		topics = append(topics, t)
	}
	slices.Sort(topics)
	ended := map[string][]result{}
	var current []registry.Msg
	for _, topic := range topics {
		m := n.machines[topic]
		// Messages can come late, so a period ends a moment later.
		if m.ends.IsZero() {
			m.ends = n.plan.ends(m.At)
		}
		if end := m.ends; !end.IsZero() && !now.Before(end.Add(n.late)) {
			ended[topic] = n.plan.advance(m, end, n.skip)
			base.KeepState(n.store, keyPrefix+topic, m)
		}
		if !due {
			continue
		}
		view := m.clone()
		if now.After(view.At) {
			n.plan.advance(view, now, n.skip)
		}
		if view.Period == nil {
			continue
		}
		r := view.result(now, n.skip)
		current = append(current, registry.Msg{"topic": topic, "payload": r.oee, "oee": r.Map(false)})
	}
	if due {
		n.showLocked(current)
	}
	n.mu.Unlock()
	for _, topic := range topics {
		n.report(topic, ended[topic])
	}
	for _, m := range current {
		n.rt.Send(portNow, m)
	}
}

func (n *Node) showLocked(current []registry.Msg) {
	status := registry.Status{Fill: "grey", Shape: "ring", Text: "no shift now"}
	if len(current) > 0 {
		status = registry.Status{Fill: "blue", Shape: "dot", Text: fmt.Sprintf("%d machines", len(current))}
		if value, ok := current[0]["payload"].(float64); ok && len(current) == 1 {
			status.Text = fmt.Sprintf("%.1f %%", value)
		}
	}
	if len(n.machines) > 0 {
		n.rt.Status(status)
	}
}

// SetConfig implements registry.Node.
func (n *Node) SetConfig(config map[string]any) error {
	c := base.Config(config)
	n.calendarID, n.per = strings.TrimSpace(c.String("calendar", "")), c.String("per", perShift)
	n.cycle = c.Float("cycle", 0)
	n.skip = base.TrimmedList(c.StringSlice("planned"))
	n.every = time.Duration(c.Int64("every", 60)) * time.Second
	n.late = time.Duration(c.Int64("late", 5)) * time.Second
	n.storeName = strings.TrimSpace(c.String("store", ""))
	n.values = map[string]typedvalue.Value{}
	for _, field := range fields {
		key := field + "Value"
		v := typedvalue.Value{Type: typedvalue.TypeMsg, Value: "payload." + field}
		if c.Has(key) {
			v = base.ParseValue(config[key])
		}
		if err := v.Validate(); err != nil {
			return fmt.Errorf("oee: %s: %w", field, err)
		}
		n.values[field] = v
	}
	switch {
	case n.per != perShift && n.per != perDay:
		return fmt.Errorf("oee: unknown value %q for per", n.per)
	case n.per == perShift && n.calendarID == "":
		return errors.New("oee: results for each shift need a work calendar")
	case n.cycle <= 0:
		return errors.New("oee: the ideal time for a piece must be more than 0")
	case n.every < 0 || n.late < 0:
		return errors.New("oee: a time cannot be negative")
	}
	return nil
}
