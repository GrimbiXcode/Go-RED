// Package alarm provides the node that watches a value and tells once when
// an alarm begins and when it is over.
package alarm

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"math"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/GrimbiXcode/Go-RED/internal/nodes/base"
	"github.com/GrimbiXcode/Go-RED/internal/notices"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
	"github.com/GrimbiXcode/Go-RED/internal/typedvalue"
)

// The outputs.
const (
	outRaised = iota
	outCleared
	outOther
)

const (
	// maxTopics limits what the node remembers.
	maxTopics = 1000
	// maxShelved: an alarm that is switched off gets forgotten.
	maxShelved = 7 * 24 * time.Hour
	maxDelay   = 24 * time.Hour
	stateKey   = "alarms"
)

var errTooMany = fmt.Errorf("alarm: %d topics have an alarm already", maxTopics)

// Node watches Value. Every msg.topic has an alarm of its own.
type Node struct {
	Name      string
	Value     typedvalue.Value
	Unit      string
	Text      string
	ClearText string
	Notice    bool
	Dashboard string
	Store     string
	rules     rules

	mu     sync.Mutex
	rt     *registry.NodeRuntime
	alarms map[string]*alarm
	status registry.Status
	serial int
	closed bool
	// later are events that no message caused; the loop of Start sends them.
	later []outgoing
	wake  chan struct{}
	now   func() time.Time
}

type outgoing struct {
	port int
	msg  registry.Msg
}

// Open implements registry.Opener: it goes on with the alarms from before.
func (n *Node) Open(rt *registry.NodeRuntime) error {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.rt = rt
	if store := rt.Context(registry.ContextScopeNode, n.Store); store != nil {
		if kept, ok := store.Get(stateKey); ok {
			raw, err := json.Marshal(kept)
			var list []*alarm
			if err == nil {
				err = json.Unmarshal(raw, &list)
			}
			if err != nil {
				slog.Warn("alarm: the kept state is not readable and is ignored", "flow", rt.FlowID, "node", rt.NodeID, "error", err)
			}
			for _, a := range list {
				if a != nil {
					n.alarms[a.Topic] = a
				}
			}
		}
	}
	return nil
}

// Start implements registry.Starter: it shows the alarms and acts when
// something happens without a message.
func (n *Node) Start(ctx context.Context, out registry.Output) error {
	rt, _ := base.Runtime(ctx)
	defer func() {
		n.mu.Lock()
		n.closed = true
		n.mu.Unlock()
		rt.WithdrawNotices("")
	}()
	n.mu.Lock()
	for _, a := range n.alarms {
		if a.serial == 0 { // from before, no message has changed it yet
			n.show(a)
		}
	}
	n.report()
	n.mu.Unlock()
	timer := time.NewTimer(time.Hour)
	defer timer.Stop()
	for {
		n.mu.Lock()
		now, next := n.now(), time.Time{}
		for _, a := range n.alarms {
			due := n.rules.due(a)
			if !due.IsZero() && !due.After(now) {
				var events []event
				before := a.Current
				if a.shelved() && !a.ShelvedUntil.After(now) {
					events = a.unshelve("", now)
				}
				if len(a.waiting) > 0 {
					events = append(events, n.rules.update(a, a.current(), now)...)
				}
				n.later = append(n.later, n.settle(a, before, events, nil)...)
				due = n.rules.due(a)
			}
			if !due.IsZero() && (next.IsZero() || due.Before(next)) {
				next = due
			}
		}
		send := n.later
		n.later = nil
		n.mu.Unlock()
		for _, o := range send {
			_ = registry.SendWait(ctx, out, o.port, o.msg) // a loss is counted, otherwise the flow stops
		}
		wait := time.Hour
		if !next.IsZero() {
			wait = max(0, next.Sub(now))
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

// Receive implements registry.InputNode.
func (n *Node) Receive(ctx context.Context, msg registry.Msg, out registry.Output) error {
	topic, _ := msg["topic"].(string)
	command, isCommand, err := parseCommand(msg)
	if err != nil {
		return err
	}
	var value any
	if !isCommand {
		raw, err := n.Value.Resolve(base.Resolver(ctx, msg))
		if err != nil {
			return fmt.Errorf("alarm: %w", err)
		}
		if value, err = n.judgeable(raw); err != nil {
			return err
		}
	}

	n.mu.Lock()
	var send []outgoing
	if isCommand {
		send = n.command(command, topic, msg)
	} else {
		a := n.alarms[topic]
		if a == nil {
			a = &alarm{Topic: topic}
			if all := n.alarms[""]; all != nil && all.All {
				a.ShelvedUntil = all.ShelvedUntil
			}
		}
		before := a.Current
		events := n.rules.update(a, value, n.now())
		if n.alarms[topic] == nil && (a.active() || len(a.waiting) > 0) {
			if len(n.alarms) >= maxTopics {
				n.mu.Unlock()
				return errTooMany
			}
			n.alarms[topic] = a
		}
		if len(a.waiting) > 0 || a.active() {
			a.latest = registry.CloneMsg(msg)
			a.latest[valueKey] = value
		}
		send = n.settle(a, before, events, msg)
		if !n.rules.due(a).IsZero() {
			n.poke()
		}
	}
	n.mu.Unlock()
	for _, o := range send {
		out.Send(o.port, o.msg)
	}
	return nil
}

// valueKey holds the judged value in alarm.latest; it is never sent.
const valueKey = "\x00value"

// current is the newest value of the alarm.
func (a *alarm) current() any {
	if v, ok := a.latest[valueKey]; ok {
		return v
	}
	return a.Value
}

func (n *Node) poke() {
	select {
	case n.wake <- struct{}{}:
	default:
	}
}

// judgeable turns a value into what the conditions compare.
func (n *Node) judgeable(raw any) (any, error) {
	if len(n.rules.conditions) == 1 && n.rules.conditions[0].side == "" {
		if v, ok := raw.(bool); ok {
			return v, nil
		}
		switch raw {
		case "true":
			return true, nil
		case "false":
			return false, nil
		}
		if f, ok := base.ToFloat(raw); ok && (f == 0 || f == 1) {
			return f == 1, nil
		}
		return nil, fmt.Errorf("alarm: the value must be true or false, not %s", short(raw))
	}
	if text, ok := raw.(string); ok {
		if f, err := strconv.ParseFloat(strings.TrimSpace(text), 64); err == nil {
			raw = f
		}
	}
	if _, isBool := raw.(bool); !isBool {
		if f, ok := base.ToFloat(raw); ok && !math.IsNaN(f) && !math.IsInf(f, 0) {
			return f, nil
		}
	}
	return nil, fmt.Errorf("alarm: the value is not a number: %s", short(raw))
}

func short(v any) string {
	if v == nil {
		return "nothing"
	}
	text := []rune(base.ToString(v))
	if len(text) > 40 {
		text = append(text[:40], '…')
	}
	return strconv.Quote(string(text))
}

type command struct {
	acknowledge bool
	shelve      time.Duration // 0 = not asked for, -1 = unshelve
	user        string
}

// parseCommand reads msg.acknowledge and msg.shelve.
func parseCommand(msg registry.Msg) (command, bool, error) {
	c := command{}
	c.acknowledge, _ = msg["acknowledge"].(bool)
	if raw, ok := msg["shelve"]; ok && raw != nil {
		seconds, isNumber := base.ToFloat(raw)
		if raw == false {
			seconds, isNumber = 0, true
		}
		if !isNumber || !(seconds >= 0 && seconds <= maxShelved.Seconds()) {
			return c, false, fmt.Errorf("alarm: msg.shelve must be the seconds to stay silent, at most 7 days, or 0 to end that")
		}
		c.shelve = time.Duration(seconds * float64(time.Second))
		if c.shelve == 0 {
			c.shelve = -1
		}
	}
	c.user, _ = msg["user"].(string)
	if auth, ok := msg["auth"].(map[string]any); ok && c.user == "" {
		c.user, _ = auth["subject"].(string)
	}
	return c, c.acknowledge || c.shelve != 0, nil
}

// command runs a command for a topic, or for all if there is none. It needs
// n.mu.
func (n *Node) command(c command, topic string, msg registry.Msg) []outgoing {
	if n.alarms[topic] == nil && c.shelve > 0 && (topic == "" || len(n.alarms) < maxTopics) {
		// Silent before something happens: for maintenance.
		n.alarms[topic] = &alarm{Topic: topic}
	}
	var list []*alarm
	for _, a := range n.alarms {
		if topic == "" || a.Topic == topic {
			list = append(list, a)
		}
	}
	slices.SortFunc(list, func(a, b *alarm) int { return strings.Compare(a.Topic, b.Topic) })
	now := n.now()
	var send []outgoing
	for _, a := range list {
		var events []event
		if c.acknowledge {
			events = a.ack(c.user, now)
		}
		switch {
		case c.shelve > 0:
			events = append(events, a.shelve(now.Add(c.shelve), c.user, now)...)
			a.All = topic == ""
		case c.shelve < 0:
			events = append(events, a.unshelve(c.user, now)...)
		}
		send = append(send, n.settle(a, a.Current, events, msg)...)
	}
	n.poke()
	return send
}

// acknowledge is the button of the notice with the number serial.
func (n *Node) acknowledge(topic string, serial int, by registry.Answer) {
	n.mu.Lock()
	defer n.mu.Unlock()
	a := n.alarms[topic]
	if a == nil || a.serial != serial || n.closed {
		return
	}
	n.later = append(n.later, n.settle(a, a.Current, a.ack(by.User, n.now()), nil)...)
	n.poke()
}

// settle keeps and shows what became of an alarm whose condition was before,
// and makes the messages for it from msg, or from the newest one with a
// value. It needs n.mu.
func (n *Node) settle(a *alarm, before string, events []event, msg registry.Msg) []outgoing {
	if a.idle() {
		delete(n.alarms, a.Topic)
	}
	if len(events) == 0 && a.Current == before {
		return nil
	}
	n.serial++
	a.serial = n.serial
	n.keep()
	n.show(a)
	n.report()
	if msg == nil {
		msg = a.latest
	}
	var send []outgoing
	for _, e := range events {
		out := registry.CloneMsg(msg)
		if out == nil {
			out = registry.Msg{}
		}
		for _, key := range []string{valueKey, "acknowledge", "shelve"} {
			delete(out, key)
		}
		out["topic"] = a.Topic
		out["alarm"] = n.describe(e)
		out["payload"] = n.text(e, out)
		port := outOther
		switch e.kind {
		case eventRaised:
			port = outRaised
		case eventCleared:
			port = outCleared
		}
		send = append(send, outgoing{port, out})
	}
	return send
}

// describe is msg.alarm.
func (n *Node) describe(e event) map[string]any {
	a := e.a
	d := map[string]any{
		"event": e.kind, "name": n.Name, "topic": a.Topic, "level": string(a.Level), "value": a.Value, "unit": n.Unit,
		"active": a.active(), "acknowledged": a.Acknowledged, "open": a.Open, "time": stamp(e.at),
	}
	if !a.Since.IsZero() {
		d["since"] = stamp(a.Since)
	}
	if c, ok := n.rules.find(a.Last); ok && c.side != "" {
		d["limit"], d["side"] = c.limit, c.side
	}
	if a.shelved() {
		d["shelvedUntil"] = stamp(a.ShelvedUntil)
	}
	if e.user != "" {
		d["user"] = e.user
	}
	return d
}

func stamp(t time.Time) string { return t.UTC().Format("2006-01-02T15:04:05.000Z") }

// text is the text for an event.
func (n *Node) text(e event, msg registry.Msg) string {
	own := n.Text
	if e.kind == eventCleared {
		own = n.ClearText
	}
	if own != "" {
		return base.RenderTemplate(own, msg)
	}
	title := n.title(e.a.Topic)
	switch e.kind {
	case eventRaised, eventLowered:
		return title + ": " + string(e.a.Level) + n.numbers(&e.a, ", ")
	case eventShelved:
		return title + ": shelved until " + stamp(e.a.ShelvedUntil)
	case eventCleared:
		text := title + ": back to normal"
		if _, isNumber := e.a.Value.(float64); isNumber {
			text += ", " + n.number(e.a.Value)
		}
		return text
	}
	return title + ": " + e.kind
}

func (n *Node) title(topic string) string {
	switch {
	case n.Name == "" && topic == "":
		return "Alarm"
	case n.Name == "":
		return topic
	case topic == "":
		return n.Name
	}
	return n.Name + " " + topic
}

func (n *Node) number(v any) string {
	return strings.TrimSpace(base.ToString(v) + " " + n.Unit)
}

// numbers is ", 231 °C (limit 220 °C)", or nothing without a limit.
func (n *Node) numbers(a *alarm, before string) string {
	c, ok := n.rules.find(a.Last)
	if !ok || c.side == "" {
		return ""
	}
	return fmt.Sprintf("%s%s (limit %s)", before, n.number(a.Value), n.number(c.limit))
}

// show puts the alarm on the dashboards. It needs n.mu.
func (n *Node) show(a *alarm) {
	if !n.Notice {
		return
	}
	key := "topic " + a.Topic
	if a.shelved() || !a.active() && !a.Open {
		n.rt.WithdrawNotices(key)
		return
	}
	kind := eventRaised
	if !a.active() {
		kind = eventCleared
	}
	e := a.event(kind, "", n.now())
	var text string
	if own := n.Text; own != "" && kind == eventRaised || n.ClearText != "" && kind == eventCleared {
		msg := registry.CloneMsg(a.latest)
		if msg == nil {
			msg = registry.Msg{}
		}
		msg["topic"], msg["alarm"] = a.Topic, n.describe(e)
		text = n.text(e, msg)
	} else {
		text = strings.TrimPrefix(n.text(e, nil), n.title(a.Topic)+": ")
	}
	notice := registry.Notice{
		Audience: registry.Audience{Dashboard: n.Dashboard}, Key: key, Level: string(a.Level), Title: clip(n.title(a.Topic), 200), Text: clip(text, 2000),
		At: a.Since, Acknowledged: a.Acknowledged, AcknowledgedBy: a.AcknowledgedBy,
	}
	if a.Open {
		topic, serial := a.Topic, a.serial
		notice.Acknowledge = func(by registry.Answer) { n.acknowledge(topic, serial, by) }
	}
	if err := n.rt.Notify(notice); err != nil {
		n.rt.Warn("alarm: no notice: " + err.Error())
	}
}

func clip(text string, most int) string {
	if r := []rune(text); len(r) > most {
		return string(r[:most-1]) + "…"
	}
	return text
}

// keep stores the state in the node's context. It needs n.mu.
func (n *Node) keep() {
	store := n.rt.Context(registry.ContextScopeNode, n.Store)
	if store == nil {
		return
	}
	list := []*alarm{}
	for _, a := range n.alarms {
		list = append(list, a)
	}
	if len(list) == 0 {
		store.Delete(stateKey)
		return
	}
	raw, err := json.Marshal(list)
	var plain any
	if err == nil {
		err = json.Unmarshal(raw, &plain)
	}
	if err != nil {
		slog.Error("alarm: the state cannot be kept", "error", err)
		return
	}
	store.Set(stateKey, plain)
}

// report shows the counts at the node. It needs n.mu.
func (n *Node) report() {
	var alarms, warnings, open, shelved int
	for _, a := range n.alarms {
		switch {
		case a.shelved():
			shelved++
			continue
		case a.active() && a.Level == notices.LevelAlarm:
			alarms++
		case a.active():
			warnings++
		}
		if a.Open {
			open++
		}
	}
	status := registry.Status{Fill: "green", Shape: "dot", Text: "normal"}
	var parts []string
	for _, p := range []struct {
		count int
		one   string
		many  string
	}{{alarms, "alarm", "alarms"}, {warnings, "warning", "warnings"}, {open, "to acknowledge", "to acknowledge"}, {shelved, "shelved", "shelved"}} {
		if p.count == 1 {
			parts = append(parts, "1 "+p.one)
		} else if p.count > 1 {
			parts = append(parts, strconv.Itoa(p.count)+" "+p.many)
		}
	}
	if len(parts) > 0 {
		status.Text = strings.Join(parts, ", ")
	}
	switch {
	case alarms > 0:
		status.Fill = "red"
	case warnings > 0 || open > 0:
		status.Fill = "yellow"
	case shelved > 0:
		status.Fill = "grey"
	}
	if status != n.status {
		n.status = status
		n.rt.Status(status)
	}
}

// SetConfig implements registry.Node.
func (n *Node) SetConfig(config map[string]any) error {
	c := base.Config(config)
	n.Name = strings.TrimSpace(c.String("title", ""))
	n.Unit = strings.TrimSpace(c.String("unit", ""))
	n.Text = strings.TrimSpace(c.String("text", ""))
	n.ClearText = strings.TrimSpace(c.String("clearText", ""))
	n.Store = strings.TrimSpace(c.String("store", ""))
	n.Notice = c.Bool("notice", true)
	n.Value = typedvalue.Value{Type: typedvalue.TypeMsg, Value: "payload"}
	if raw, ok := config["value"]; ok {
		n.Value = base.ParseValue(raw)
	}
	n.Dashboard = strings.TrimSpace(c.String("dashboard", ""))
	n.alarms = map[string]*alarm{}
	n.wake = make(chan struct{}, 1)
	if n.now == nil {
		n.now = time.Now
	}

	r := rules{acknowledge: c.Bool("acknowledge", true)}
	switch mode := c.String("mode", modeLimits); mode {
	case modeTrue:
		level := notices.Level(c.String("level", string(notices.LevelAlarm)))
		if level != notices.LevelAlarm && level != notices.LevelWarning {
			return fmt.Errorf("alarm: unknown level %q", level)
		}
		r.conditions = []condition{{id: "true", level: level}}
	case modeLimits:
		last := math.Inf(1)
		all := []condition{
			{"alarmHigh", notices.LevelAlarm, "high", 0}, {"warnHigh", notices.LevelWarning, "high", 0},
			{"warnLow", notices.LevelWarning, "low", 0}, {"alarmLow", notices.LevelAlarm, "low", 0},
		}
		for _, limit := range all {
			raw := config[limit.id]
			if raw == nil || raw == "" {
				continue
			}
			f, ok := base.ToFloat(raw)
			if !ok || math.IsNaN(f) || math.IsInf(f, 0) {
				return fmt.Errorf("alarm: a limit is not a number")
			}
			if f >= last {
				return fmt.Errorf("alarm: the limits must fall: alarm above, warning above, warning below, alarm below")
			}
			last, limit.limit = f, f
			if limit.level == notices.LevelAlarm {
				// The most urgent first.
				r.conditions = append([]condition{limit}, r.conditions...)
			} else {
				r.conditions = append(r.conditions, limit)
			}
		}
		if len(r.conditions) == 0 {
			return fmt.Errorf("alarm: there is no limit")
		}
		r.hysteresis = number(config["hysteresis"])
		if !(r.hysteresis >= 0) || math.IsInf(r.hysteresis, 0) {
			return fmt.Errorf("alarm: the hysteresis must not be negative")
		}
	default:
		return fmt.Errorf("alarm: unknown mode %q", mode)
	}
	for key, to := range map[string]*time.Duration{"onDelay": &r.onDelay, "offDelay": &r.offDelay} {
		f := number(config[key])
		if !(f >= 0 && f <= maxDelay.Seconds()) {
			return fmt.Errorf("alarm: a delay must be between 0 and 24 hours")
		}
		*to = time.Duration(f * float64(time.Second))
	}
	n.rules = r
	return nil
}

func number(v any) float64 {
	f, _ := base.ToFloat(v)
	return f
}
