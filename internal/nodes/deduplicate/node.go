// Package deduplicate provides the node that drops messages that came
// before: those with the same key within a time window.
package deduplicate

import (
	"container/list"
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/GrimbiXcode/Go-RED/internal/nodes/base"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
	"github.com/GrimbiXcode/Go-RED/internal/typedvalue"
)

const (
	portNew = iota
	portRepeated
)

const (
	stateKey = "seen"
	keyInfo  = "duplicate"
	maxLimit = 100000
)

// saveEvery is how often changes are kept. A test shortens it.
var saveEvery = 2 * time.Second

// seen is a key that came. The times are in ms since the epoch.
type seen struct {
	Key   string `json:"k"`
	First int64  `json:"f"`
	Last  int64  `json:"l"`
	Count int    `json:"n"`
	ID    string `json:"m,omitempty"` // msg._msgid of the first one

	// kept is set after a start: a queue node before may send the message
	// again without knowing that it was under way.
	kept bool
}

// Node is a deduplicate node; the exported fields are its configuration.
type Node struct {
	Key    typedvalue.Value
	Window time.Duration
	// Extend counts the window from the last repetition, not from the first
	// message.
	Extend bool
	Limit  int
	Store  string

	now func() time.Time

	mu sync.Mutex
	rt *registry.NodeRuntime
	// order has the keys by the end of their window, the next one first.
	order   *list.List // of *seen
	keys    map[string]*list.Element
	changed bool
	stopped bool // nobody saves any more but the last results
	dropped int
	shown   int
}

// Open implements registry.Opener: it goes on with the keys of before.
func (n *Node) Open(rt *registry.NodeRuntime) error {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.rt = rt
	n.clearLocked()
	var kept []*seen
	base.LoadState(n.store(), stateKey, &kept)
	for _, s := range kept {
		if s != nil && n.keys[s.Key] == nil {
			s.kept = true
			n.keys[s.Key] = n.order.PushBack(s)
		}
	}
	n.changed = false
	return nil
}

func (n *Node) store() registry.ContextStore {
	return n.rt.Context(registry.ContextScopeNode, n.Store)
}

func (n *Node) clearLocked() {
	n.order, n.keys, n.changed = list.New(), map[string]*list.Element{}, true
}

// Start implements registry.Starter: it keeps the keys in the context.
func (n *Node) Start(ctx context.Context, _ registry.Output) error {
	ticker := time.NewTicker(saveEvery)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			n.mu.Lock()
			n.stopped = true
			n.saveLocked()
			n.mu.Unlock()
			return nil
		case <-ticker.C:
			n.save()
		}
	}
}

func (n *Node) save() {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.expireLocked(n.now())
	if n.dropped != n.shown {
		n.shown = n.dropped
		n.rt.Status(registry.Status{Fill: "grey", Shape: "dot", Text: fmt.Sprintf("%d repeated", n.dropped)})
	}
	n.saveLocked()
}

func (n *Node) saveLocked() {
	if !n.changed {
		return
	}
	n.changed = false
	all := make([]*seen, 0, n.order.Len())
	for e := n.order.Front(); e != nil; e = e.Next() {
		all = append(all, e.Value.(*seen))
	}
	base.KeepState(n.store(), stateKey, all)
}

// expireLocked forgets the keys whose window is over.
func (n *Node) expireLocked(now time.Time) {
	for e := n.order.Front(); e != nil; e = n.order.Front() {
		s := e.Value.(*seen)
		from := s.First
		if n.Extend {
			from = s.Last
		}
		age := now.UnixMilli() - from
		if age >= 0 && age < n.Window.Milliseconds() && n.order.Len() <= n.Limit {
			return // a negative age means that the clock was set back
		}
		n.forgetLocked(e)
	}
}

func (n *Node) forgetLocked(e *list.Element) {
	n.order.Remove(e)
	delete(n.keys, e.Value.(*seen).Key)
	n.changed = true
}

// Receive implements registry.InputNode.
func (n *Node) Receive(ctx context.Context, msg registry.Msg, _ registry.Output) error {
	if reset, _ := msg["reset"].(bool); reset {
		n.mu.Lock()
		n.clearLocked()
		n.mu.Unlock()
		return nil
	}
	value, err := n.Key.Resolve(base.Resolver(ctx, msg))
	if err != nil {
		return fmt.Errorf("deduplicate: the key: %w", err)
	}
	if value == nil || value == "" {
		return registry.Permanent(errors.New("deduplicate: the message has no key"))
	}
	key, err := base.Fingerprint(value)
	if err != nil {
		return registry.Permanent(fmt.Errorf("deduplicate: %w", err))
	}
	id, _ := msg["_msgid"].(string)

	n.mu.Lock()
	now := n.now()
	n.expireLocked(now)
	if e := n.keys[key]; e != nil {
		s := e.Value.(*seen)
		if id == "" || s.ID != id || !s.kept && !base.SentAgain(msg) {
			s.Count++
			s.Last = now.UnixMilli()
			if n.Extend {
				n.order.MoveToBack(e)
			}
			n.changed = true
			n.dropped++
			msg[keyInfo] = map[string]any{"first": float64(s.First), "count": float64(s.Count)}
			rt := n.rt
			n.mu.Unlock()
			rt.Send(portRepeated, msg)
			return nil
		}
		s.kept = false // the message that came first, again: it did not get through
	} else {
		n.keys[key] = n.order.PushBack(&seen{Key: key, First: now.UnixMilli(), Last: now.UnixMilli(), Count: 1, ID: id})
		n.changed = true
	}
	e := n.keys[key]
	n.expireLocked(now) // the limit
	n.mu.Unlock()

	err = n.rt.ForwardTracked(portNew, msg, registry.Tracking{Done: func(err error) {
		if err != nil { // the next one is no repetition
			n.mu.Lock()
			if n.keys[key] == e {
				n.forgetLocked(e)
				if n.stopped {
					n.saveLocked()
				}
			}
			n.mu.Unlock()
		}
	}})
	if errors.Is(err, registry.ErrNotWired) {
		return nil
	}
	return err
}

// SetConfig implements registry.Node.
func (n *Node) SetConfig(config map[string]any) error {
	c := base.Config(config)
	n.Key = typedvalue.Value{Type: typedvalue.TypeMsg, Value: "payload"}
	if c.Has("key") {
		n.Key = base.ParseValue(config["key"])
	}
	n.Window = time.Duration(c.Int64("windowMs", 60000)) * time.Millisecond
	n.Extend, n.Limit, n.Store = c.Bool("extend", false), c.Int("limit", 10000), strings.TrimSpace(c.String("store", ""))
	switch {
	case n.Key.Type != typedvalue.TypeMsg && n.Key.Type != typedvalue.TypeJSONata:
		return fmt.Errorf("deduplicate: the key must be a property of the message or an expression")
	case n.Window <= 0:
		return fmt.Errorf("deduplicate: the time must be longer than 0")
	case n.Limit < 1 || n.Limit > maxLimit:
		return fmt.Errorf("deduplicate: between 1 and %d keys are possible", maxLimit)
	}
	if err := n.Key.Validate(); err != nil {
		return fmt.Errorf("deduplicate: the key: %w", err)
	}
	return nil
}

func init() {
	err := registry.GetGlobalRegistry().RegisterFactory("deduplicate", func() registry.Node { return &Node{now: time.Now} }, registry.NodeMetadata{
		ID:          "deduplicate",
		Type:        "deduplicate",
		Name:        "Deduplicate",
		Description: "Drops messages that came before",
		Category:    "function",
		Icon:        "filter",
		Tags:        []string{"function", "duplicate", "repeat", "once"},
		Inputs:      []registry.Port{{ID: "input", Name: "Input", Description: "Any message; msg.reset = true forgets all keys", Required: true}},
		Outputs: []registry.Port{
			{ID: "output", Name: "New", Description: "The first message with a key", Required: true},
			{ID: "repeated", Name: "Repeated", Description: "The others; msg.duplicate has first and count"},
		},
		ConfigSchema: registry.Schema{Properties: map[string]registry.Property{
			"key": {Type: "object", Default: map[string]any{"type": "msg", "value": "payload"}, Label: "Key", Order: 1, Widget: registry.WidgetTypedInput,
				TypedInput: &registry.TypedInputOptions{Types: []string{"msg", "jsonata"}, Default: "msg"}, Description: "Messages with an equal one are the same"},
			"windowMs": {Type: "number", Default: 60000.0, Min: base.FloatPtr(1), Label: "Within", Order: 2, Widget: registry.WidgetDuration, Unit: "ms"},
			"extend":   {Type: "boolean", Default: false, Label: "Start the time again with each repetition", Order: 3, Widget: registry.WidgetBoolean},
			"limit": {Type: "number", Default: 10000.0, Min: base.FloatPtr(1), Max: base.FloatPtr(maxLimit), Label: "Keys at most", Order: 4, Widget: registry.WidgetNumber,
				Description: "Then the oldest is forgotten"},
			"store": {Type: "string", Default: "", Label: "Context store", Placeholder: "default", Order: 5, Widget: registry.WidgetText,
				Description: "one on disk keeps the keys over a restart"},
		}},
		Help: "**Lets each message through once.** A message with the same key as one before leaves at the second output, or disappears if nothing is connected there. The key is a value that names what happened, such as an order number, a scanned code or `msg.payload` itself. An expression can combine several: `topic & \"/\" & payload.id`.\n\n" +
			"After the time a key counts as new. *Start the time again with each repetition* keeps a code away for as long as a scanner reads it over and over.\n\n" +
			"**If something fails.** When the next node fails on a message, its key is forgotten, so that the message can come again. What a `queue` or `retry` node before sends again passes, too.\n\n" +
			"A message without a key is an error. The node remembers a fingerprint of the key, not the key. Two servers do not know the keys of each other. `filter` compares with the last value instead; it is for measured values that did not change.\n\n" +
			"`msg.duplicate.first` is when the key came first (ms), `count` how often it came. `msg.reset = true` forgets all keys.",
	})
	if err != nil {
		panic(err)
	}
}
