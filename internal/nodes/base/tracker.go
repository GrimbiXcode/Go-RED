package base

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

// Values of Confirmation.Confirm.
const (
	ConfirmTaken = "taken"
	ConfirmNext  = "next"
	ConfirmNodes = "nodes"
)

// Confirmation is when a source tells the other side, a broker for example,
// that a message has arrived; Nodes and Timeout belong to ConfirmNodes.
type Confirmation struct {
	Confirm string
	Nodes   []string
	Timeout time.Duration
}

// ReadConfirmation reads the settings that AddConfirmation describes. standard
// is what a node without them does.
func ReadConfirmation(c Config, standard string) Confirmation {
	return Confirmation{
		Confirm: c.String("confirm", standard),
		Nodes:   c.StringSlice("nodes"),
		Timeout: time.Duration(c.Int64("timeoutMs", 60000)) * time.Millisecond,
	}
}

// Validate checks the settings.
func (c Confirmation) Validate() error {
	switch c.Confirm {
	case "", ConfirmTaken, ConfirmNext:
	case ConfirmNodes:
		if len(c.Nodes) == 0 {
			return errors.New("choose the node that confirms the messages")
		}
		if c.Timeout < time.Second {
			return errors.New("the wait for the confirmation must be a second at least")
		}
	default:
		return fmt.Errorf("unknown value %q for confirm", c.Confirm)
	}
	return nil
}

// AddConfirmation adds the settings to the properties of a node; order is the
// first free place.
func AddConfirmation(properties map[string]registry.Property, order int, standard, description string) map[string]registry.Property {
	nodes := &registry.Condition{Property: "confirm", Values: []string{ConfirmNodes}}
	properties["confirm"] = registry.Property{Type: "string", Default: standard, Label: "Acknowledge to the broker when", Order: order, Widget: registry.WidgetSelect,
		Options: []registry.Option{
			{Value: ConfirmTaken, Label: "The flow has taken the message"},
			{Value: ConfirmNext, Label: "The next node has finished"},
			{Value: ConfirmNodes, Label: "A chosen node has finished"},
		}, Description: description}
	properties["nodes"] = registry.Property{Type: "array", Default: []any{}, Label: "Nodes that confirm", Order: order + 1, Widget: registry.WidgetNodeSelect, Multiple: true,
		VisibleWhen: nodes, Description: "One of them is enough"}
	properties["timeoutMs"] = registry.Property{Type: "number", Default: 60000.0, Min: FloatPtr(1000), Label: "Wait at most", Order: order + 2, Widget: registry.WidgetDuration, Unit: "ms",
		VisibleWhen: nodes, Description: "Then the message is acknowledged with an error"}
	return properties
}

// trackerStopWait is how long a stop waits for the messages under way.
const trackerStopWait = 2 * time.Second

// Tracker follows messages through the flow and acknowledges them when they
// are handled. One that failed is handled, too: the other side would send it
// again and again. Only what a stop interrupts goes back to it.
type Tracker struct {
	name string // of the node type, for errors
	key  string // the property of a message with "<node>/<message>"
	Confirmation
	rt *registry.NodeRuntime

	mu       sync.Mutex
	last     int64
	open     map[int64]*tracked
	none     chan struct{} // closed when open is empty; set by end
	stopping bool
}

type tracked struct {
	receipt Receipt
	timer   *time.Timer
}

// NewTracker makes the tracker of a node with ConfirmNext or ConfirmNodes. Call
// it in registry.Opener.Open, before other nodes run.
func NewTracker(name, key string, c Confirmation, rt *registry.NodeRuntime) *Tracker {
	// Not the numbers of the time before a deploy: a late confirmation must
	// not find another message.
	t := &Tracker{name: name, key: key, Confirmation: c, rt: rt, last: time.Now().UnixNano(), open: map[int64]*tracked{}}
	if c.Confirm == ConfirmNodes {
		rt.OnComplete(func(evt registry.NodeCompleteEvent) {
			if id, ok := t.token(evt.Msg); ok && slices.Contains(c.Nodes, evt.NodeID) {
				t.done(id, true)
			}
		})
		rt.OnFailure(func(evt registry.NodeErrorEvent) {
			if id, ok := t.token(evt.Msg); ok {
				t.interrupted(id)
			}
		})
	}
	return t
}

func (t *Tracker) token(msg registry.Msg) (id int64, ours bool) {
	s, _ := msg[t.key].(string)
	node, number, ok := strings.Cut(s, "/")
	if !ok || node != t.rt.NodeID {
		return 0, false
	}
	id, err := strconv.ParseInt(number, 36, 64)
	return id, err == nil
}

// Send passes a message on; it waits while the flow is full.
func (t *Tracker) Send(ctx context.Context, msg registry.Msg, r Receipt) {
	t.mu.Lock()
	t.last++
	id := t.last
	m := &tracked{receipt: r}
	t.open[id] = m
	if t.Confirm == ConfirmNodes {
		msg[t.key] = t.rt.NodeID + "/" + strconv.FormatInt(id, 36)
		m.timer = time.AfterFunc(t.Timeout, func() {
			if t.interrupted(id) && !t.ending() {
				t.rt.Error(fmt.Errorf("%s: no chosen node has finished a message on %v within %s", t.name, msg["topic"], t.Timeout), nil)
			}
		})
	}
	t.mu.Unlock()
	err := t.rt.SendTracked(ctx, 0, msg, registry.Tracking{Done: func(err error) {
		if err != nil {
			t.interrupted(id)
		} else if t.Confirm == ConfirmNext {
			t.done(id, true)
		}
	}})
	if err == nil {
		return
	}
	if m := t.take(id); m != nil {
		switch {
		case ctx.Err() != nil:
			giveBack(t.rt, m.receipt)
			return
		case !errors.Is(err, registry.ErrNotWired):
			t.rt.Lost(1) // the flow is set to lose messages
		}
		m.receipt.Ack()
	}
}

func (t *Tracker) take(id int64) *tracked {
	t.mu.Lock()
	defer t.mu.Unlock()
	m := t.open[id]
	if m == nil {
		return nil
	}
	if m.timer != nil {
		m.timer.Stop()
	}
	delete(t.open, id)
	if t.none != nil && len(t.open) == 0 {
		close(t.none)
		t.none = nil
	}
	return m
}

// done ends a message and reports whether it was still open.
func (t *Tracker) done(id int64, handled bool) bool {
	m := t.take(id)
	if m == nil {
		return false
	}
	if handled {
		m.receipt.Ack()
	} else {
		m.receipt.Return()
	}
	return true
}

// interrupted ends a message that a node failed on or that took too long,
// and reports whether it was still open. While the flow stops, that is
// because of the stop.
func (t *Tracker) interrupted(id int64) bool { return t.done(id, !t.ending()) }

func (t *Tracker) ending() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.stopping
}

// End waits a moment for the messages under way and gives back the others.
func (t *Tracker) End() {
	t.mu.Lock()
	t.stopping = true
	if len(t.open) == 0 {
		t.mu.Unlock()
		return
	}
	none := make(chan struct{})
	t.none = none
	t.mu.Unlock()
	select {
	case <-none:
	case <-time.After(trackerStopWait):
	}
	t.mu.Lock()
	var left []int64
	for id := range t.open {
		left = append(left, id)
	}
	t.mu.Unlock()
	slices.Sort(left)
	for _, id := range left {
		t.done(id, false)
	}
}
