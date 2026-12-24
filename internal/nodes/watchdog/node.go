// Package watchdog provides the node that tells when messages that should
// come stay away.
package watchdog

import (
	"context"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/GrimbiXcode/Go-RED/internal/nodes/base"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

// The outputs, and msg.watchdog.event.
const (
	outMissing = iota
	outBack

	eventMissing = "missing"
	eventBack    = "back"
)

const (
	maxTopics = 1000
	stateKey  = "topics"
)

// watch is one topic. The exported fields are kept in the node's context.
type watch struct {
	Topic string `json:"topic"`
	// Any stands for whatever comes first, as long as no topic is known.
	Any     bool      `json:"any,omitempty"`
	Missing bool      `json:"missing"`
	Last    time.Time `json:"last"` // zero if nothing came yet

	since    time.Time // the time runs from here
	told     time.Time // when it was last reported
	value    any
	hasValue bool
}

// Node watches messages by their topic.
type Node struct {
	Title   string
	Timeout time.Duration
	Repeat  time.Duration
	// Topics are the only ones to watch; empty means all that come.
	Topics []string
	// FromStart also reports what never came.
	FromStart bool
	// Changes counts only messages with another value.
	Changes bool
	Store   string

	mu      sync.Mutex
	rt      *registry.NodeRuntime
	watches map[string]*watch
	wake    chan struct{}
	now     func() time.Time
}

// Open implements registry.Opener: it goes on with what was missing before.
// The time starts anew, since nothing could come while the node was stopped.
func (n *Node) Open(rt *registry.NodeRuntime) error {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.rt = rt
	now := n.now()
	var kept []*watch
	base.LoadState(n.store(), stateKey, &kept)
	for _, w := range kept {
		if w == nil || len(n.Topics) > 0 && (w.Any || !slices.Contains(n.Topics, w.Topic)) {
			continue
		}
		w.since, w.told = now, now
		n.watches[w.Topic] = w
	}
	if n.FromStart {
		for _, topic := range n.Topics {
			if n.watches[topic] == nil {
				n.watches[topic] = &watch{Topic: topic, since: now}
			}
		}
		if len(n.watches) == 0 {
			n.watches[""] = &watch{Any: true, since: now}
		}
	}
	return nil
}

func (n *Node) store() registry.ContextStore {
	return n.rt.Context(registry.ContextScopeNode, n.Store)
}

// keep needs n.mu.
func (n *Node) keep() {
	base.KeepState(n.store(), stateKey, slices.Collect(maps.Values(n.watches)))
}

// Start implements registry.Starter: it waits for the next topic whose time
// is up.
func (n *Node) Start(ctx context.Context, out registry.Output) error {
	defer func() {
		n.mu.Lock()
		n.keep()
		n.mu.Unlock()
	}()
	timer := time.NewTimer(time.Hour)
	defer timer.Stop()
	for {
		n.mu.Lock()
		send, next := n.expire(n.now())
		wait := time.Hour
		if !next.IsZero() {
			wait = max(0, next.Sub(n.now()))
		}
		n.report()
		n.mu.Unlock()
		for _, msg := range send {
			_ = registry.SendWait(ctx, out, outMissing, msg) // a loss is counted, otherwise the flow stops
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

// expire returns the messages for what is missing now, and when to look
// again. It needs n.mu.
func (n *Node) expire(now time.Time) (send []registry.Msg, next time.Time) {
	changed := false
	for _, topic := range slices.Sorted(maps.Keys(n.watches)) {
		w := n.watches[topic]
		due := w.since.Add(n.Timeout)
		if w.Missing {
			if n.Repeat == 0 {
				continue
			}
			due = w.told.Add(n.Repeat)
		}
		if !due.After(now) {
			changed = changed || !w.Missing
			w.Missing, w.told = true, now
			send = append(send, n.message(w, eventMissing, now))
			if n.Repeat == 0 {
				continue
			}
			due = now.Add(n.Repeat)
		}
		if next.IsZero() || due.Before(next) {
			next = due
		}
	}
	if changed {
		n.keep()
	}
	return send, next
}

// Receive implements registry.InputNode.
func (n *Node) Receive(_ context.Context, msg registry.Msg, out registry.Output) error {
	topic, _ := msg["topic"].(string)
	if reset, ok := msg["reset"]; ok && reset != nil && reset != false {
		n.forget(topic)
		return nil
	}
	if len(n.Topics) > 0 && !slices.Contains(n.Topics, topic) {
		return nil
	}

	n.mu.Lock()
	now := n.now()
	var send []registry.Msg
	fresh := false
	if first := n.watches[""]; first != nil && first.Any {
		if first.Missing {
			send = append(send, n.message(first, eventBack, now))
		}
		delete(n.watches, "")
		fresh = true
	}
	w := n.watches[topic]
	if w == nil {
		if len(n.watches) >= maxTopics {
			n.mu.Unlock()
			return fmt.Errorf("watchdog: this node watches %d topics already", maxTopics)
		}
		w = &watch{Topic: topic}
		n.watches[topic], fresh = w, true
	}
	if n.Changes {
		same := w.hasValue && reflect.DeepEqual(w.value, msg["payload"])
		if same {
			n.mu.Unlock()
			return nil
		}
		// Not the message itself: the next node may change it.
		w.value, w.hasValue = registry.CloneValue(msg["payload"]), true
	}
	if w.Missing {
		send = append(send, n.message(w, eventBack, now))
		w.Missing, fresh = false, true
	}
	w.since, w.Last = now, now
	if fresh {
		n.keep()
		n.report()
		select {
		case n.wake <- struct{}{}:
		default:
		}
	}
	n.mu.Unlock()
	for _, m := range send {
		out.Send(outBack, m)
	}
	return nil
}

// forget drops a topic, or without one all.
func (n *Node) forget(topic string) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if topic == "" {
		clear(n.watches)
	} else {
		delete(n.watches, topic)
	}
	n.keep()
	n.report()
}

// message is what the node sends. For eventBack w is still as it was while
// nothing came.
func (n *Node) message(w *watch, event string, now time.Time) registry.Msg {
	title := strings.TrimSpace(n.Title + " " + w.Topic)
	if title == "" {
		title = "Watchdog"
	}
	info := map[string]any{"event": event, "missing": event == eventMissing, "name": n.Title, "topic": w.Topic, "time": stamp(now)}
	since := w.since
	if !w.Last.IsZero() {
		info["last"] = stamp(w.Last)
		since = w.Last
	}
	quiet := max(0, now.Sub(since))
	info["seconds"] = quiet.Seconds()
	text := title + ": "
	switch {
	case event == eventBack:
		text += "messages again after " + base.DurationText(quiet)
	case n.Changes && w.hasValue:
		text += "no new value for " + base.DurationText(quiet)
	default:
		text += "no message for " + base.DurationText(quiet)
	}
	return registry.Msg{"topic": w.Topic, "payload": text, "watchdog": info}
}

func stamp(t time.Time) string { return t.UTC().Format("2006-01-02T15:04:05.000Z") }

// report shows what is missing at the node. It needs n.mu.
func (n *Node) report() {
	var missing []string
	for topic, w := range n.watches {
		if w.Missing {
			missing = append(missing, topic)
		}
	}
	count := len(n.watches)
	if first := n.watches[""]; first != nil && first.Any {
		count = 0
	}
	s := registry.Status{Fill: "green", Shape: "dot", Text: fmt.Sprintf("%d topics", count)}
	switch {
	case len(missing) > 1:
		s = registry.Status{Fill: "red", Shape: "dot", Text: fmt.Sprintf("%d of %d missing", len(missing), count)}
	case len(missing) == 1:
		s = registry.Status{Fill: "red", Shape: "dot", Text: strings.TrimSpace("missing " + missing[0])}
	case count == 0:
		s = registry.Status{Fill: "grey", Shape: "ring", Text: "waiting"}
	case count == 1:
		s.Text = "ok"
	}
	n.rt.Status(s)
}

// SetConfig implements registry.Node.
func (n *Node) SetConfig(config map[string]any) error {
	c := base.Config(config)
	n.Title = strings.TrimSpace(c.String("title", ""))
	n.Store = strings.TrimSpace(c.String("store", ""))
	n.FromStart = c.Bool("fromStart", true)
	n.Changes = c.Bool("changes", false)
	n.Topics = nil
	for _, topic := range c.StringSlice("topics") {
		if topic = strings.TrimSpace(topic); topic != "" && !slices.Contains(n.Topics, topic) {
			n.Topics = append(n.Topics, topic)
		}
	}
	if len(n.Topics) > maxTopics {
		return fmt.Errorf("watchdog: more than %d topics", maxTopics)
	}
	timeout, repeat := c.Float("timeout", 60), c.Float("repeat", 0)
	const most = 366 * 24 * 3600
	if !(timeout >= 0.1 && timeout <= most) {
		return fmt.Errorf("watchdog: the time without a message must be from 0.1 seconds to one year")
	}
	if !(repeat >= 0 && repeat <= most) || repeat > 0 && repeat < 1 {
		return fmt.Errorf("watchdog: the time to report again must be from 1 second to one year, or 0")
	}
	n.Timeout, n.Repeat = time.Duration(timeout*float64(time.Second)), time.Duration(repeat*float64(time.Second))
	n.watches, n.wake = map[string]*watch{}, make(chan struct{}, 1)
	if n.now == nil {
		n.now = time.Now
	}
	return nil
}

func init() {
	err := registry.GetGlobalRegistry().RegisterFactory("watchdog", func() registry.Node { return &Node{} }, registry.NodeMetadata{
		ID:          "watchdog",
		Type:        "watchdog",
		Name:        "Watchdog",
		Description: "Tells when messages that should come stay away",
		Category:    "function",
		Inputs:      []registry.Port{{ID: "input", Name: "Input", Description: "The messages to watch", Required: true}},
		Outputs: []registry.Port{
			{ID: "missing", Name: "Missing", Description: "Nothing came for too long"},
			{ID: "back", Name: "Back", Description: "Messages come again"},
		},
		ConfigSchema: registry.Schema{
			Properties: map[string]registry.Property{
				"title": {Type: "string", Label: "Title", Order: 1, Widget: registry.WidgetText, Default: "", Placeholder: "Meters", Description: "begins the text of every message"},
				"timeout": {
					Type: "number", Label: "Missing after", Order: 2, Widget: registry.WidgetDuration, Unit: "s", Default: 60, Min: base.FloatPtr(0.1),
				},
				"changes": {Type: "boolean", Label: "A value that never changes is missing too", Order: 3, Widget: registry.WidgetBoolean, Default: false},
				"topics": {
					Type: "array", Label: "Topics", Order: 4, Widget: registry.WidgetStringList, Default: []any{},
					Description: "without any, every topic that came once",
				},
				"fromStart": {Type: "boolean", Label: "Report what never came", Order: 5, Widget: registry.WidgetBoolean, Default: true},
				"repeat": {
					Type: "number", Label: "Report again every", Order: 6, Widget: registry.WidgetDuration, Unit: "s", Default: 0, Min: base.FloatPtr(0),
					Description: "0 reports once",
				},
				"store": {
					Type: "string", Label: "Context store", Order: 7, Widget: registry.WidgetText, Default: "", Placeholder: "default",
					Description: "one on disk remembers the topics over a restart",
				},
			},
		},
		Help: `Watches messages that should come regularly: a meter every minute, a machine that says it is alive. Every ` + "`msg.topic`" + ` is watched for itself. Wire it beside the normal way of the messages; it does not pass them on.

**Output 1** sends once when nothing came for the time in **Missing after**, **output 2** when messages come again. ` + "`msg.payload`" + ` is a text, ready for an ` + "`e-mail`" + ` node. ` + "`msg.watchdog`" + ` has ` + "`event`" + ` (` + "`missing` or `back`), `missing` (true or false), `topic`, `last` and `seconds`" + `.

**Topics**: list those that must come, then one that never came is reported as well and all others are ignored. Without a list, a topic is watched from its first message on, and **Report what never came** means that no message came at all.

**A value that never changes** finds a sensor that hangs but still sends: only another ` + "`msg.payload`" + ` counts then. Choose a time in which the value surely changes.

` + "`msg.reset`" + ` forgets ` + "`msg.topic`" + `, for example a device that was taken away; without a topic all.

To acknowledge on the dashboard, wire both outputs to an ` + "`alarm`" + ` node that watches ` + "`msg.watchdog.missing`" + ` for true; to show it to a monitoring system, to a ` + "`health`" + ` node.

What counts is when a message arrives here, not ` + "`msg.timestamp`" + `. After a deploy or a restart the time starts anew; what was missing before is not reported again.`,
		Icon: "eye",
		Tags: []string{"watchdog", "timeout", "missing", "silence", "heartbeat", "alive", "monitoring", "dead man"},
	})
	if err != nil {
		panic(err)
	}
}
