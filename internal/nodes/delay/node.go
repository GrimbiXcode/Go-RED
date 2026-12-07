// Package delay provides the Delay node implementation.
//
// Two modes: "delay" (the default) holds every message for a fixed
// duration before sending it on; "rate" queues messages and releases them
// at a steady rate (RateLimit messages per RateIntervalMs), either queuing
// every message (FIFO) or, if DropIntermediate is set, keeping only the
// most recently queued one - matching Node-RED's rate-limit node's "queue"
// vs. "just the latest message" modes. Node-RED's "random delay" and
// "delay each message additionally" variants are not implemented (see
// docs/NODE_PALETTE_PLAN.md).
//
// Both modes are asynchronous: Receive returns at once and defers the
// message's completion (registry.Defer) until it is sent. "delay" mode
// arms a timer per message, so a delay is not bounded by the engine's
// execution timeout and holds no execution slot; "rate" mode queues and
// Start releases the queue on a ticker. Close drops whatever is pending.
package delay

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/GrimbiXcode/Go-RED/internal/nodes/base"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

// errStopped completes messages that arrive or are pending while the node
// stops.
var errStopped = errors.New("delay: node stopped")

// Node holds a Delay node's configuration and pending messages.
type Node struct {
	Mode string
	// DelayMs is how long each message is held in "delay" mode.
	DelayMs int64
	// RateLimit messages are released per RateIntervalMs in "rate" mode.
	RateLimit      int
	RateIntervalMs int64
	// DropIntermediate keeps only the newest queued message in "rate" mode.
	DropIntermediate bool

	mu     sync.Mutex
	closed bool
	timers map[*time.Timer]func(error) // delay mode: pending timer -> completion
	queue  []pending                   // rate mode
}

// pending is a queued message with its completion and the output to use.
type pending struct {
	msg  registry.Msg
	out  registry.Output
	done func(error)
}

// Receive implements registry.InputNode.
func (n *Node) Receive(ctx context.Context, msg registry.Msg, out registry.Output) error {
	done := registry.Defer(ctx)
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.closed {
		return errStopped
	}
	if n.Mode == "rate" {
		if n.DropIntermediate {
			for _, p := range n.queue {
				p.done(nil) // replaced by a newer message: handled, not failed
			}
			n.queue = n.queue[:0]
		}
		n.queue = append(n.queue, pending{msg: msg, out: out, done: done})
		return nil
	}

	if n.timers == nil {
		n.timers = make(map[*time.Timer]func(error))
	}
	var timer *time.Timer
	timer = time.AfterFunc(time.Duration(n.DelayMs)*time.Millisecond, func() {
		n.mu.Lock()
		_, live := n.timers[timer]
		delete(n.timers, timer)
		n.mu.Unlock()
		if live {
			out.Send(0, msg)
			done(nil)
		}
	})
	n.timers[timer] = done
	return nil
}

// Start releases queued messages in "rate" mode until ctx is cancelled; in
// "delay" mode there is nothing to run and it returns at once.
func (n *Node) Start(ctx context.Context, _ registry.Output) error {
	if n.Mode != "rate" {
		return nil
	}
	ticker := time.NewTicker(n.releaseInterval())
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
			if next, ok := n.dequeue(); ok {
				next.out.Send(0, next.msg)
				next.done(nil)
			}
		}
	}
}

// Close drops every pending message.
func (n *Node) Close() error {
	n.mu.Lock()
	n.closed = true
	timers, queue := n.timers, n.queue
	n.timers, n.queue = nil, nil
	n.mu.Unlock()

	for timer, done := range timers {
		timer.Stop()
		done(errStopped)
	}
	for _, p := range queue {
		p.done(errStopped)
	}
	return nil
}

// Pending reports how many messages wait for their timer or in the queue.
func (n *Node) Pending() int {
	n.mu.Lock()
	defer n.mu.Unlock()
	return len(n.timers) + len(n.queue)
}

func (n *Node) dequeue() (pending, bool) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if len(n.queue) == 0 {
		return pending{}, false
	}
	next := n.queue[0]
	n.queue = n.queue[1:]
	return next, true
}

func (n *Node) releaseInterval() time.Duration {
	limit := n.RateLimit
	if limit < 1 {
		limit = 1
	}
	interval := time.Duration(n.RateIntervalMs) * time.Millisecond / time.Duration(limit)
	if interval <= 0 {
		interval = time.Millisecond
	}
	return interval
}

// Validate checks the configuration.
func (n *Node) Validate() error {
	switch n.Mode {
	case "", "delay", "rate":
	default:
		return fmt.Errorf("delay: unsupported mode %q", n.Mode)
	}
	if n.DelayMs < 0 {
		return fmt.Errorf("delay: delayMs cannot be negative")
	}
	if n.RateLimit < 0 {
		return fmt.Errorf("delay: rateLimit cannot be negative")
	}
	if n.RateIntervalMs < 0 {
		return fmt.Errorf("delay: rateIntervalMs cannot be negative")
	}
	return nil
}

// SetConfig implements registry.Node.
func (n *Node) SetConfig(config map[string]interface{}) error {
	c := base.Config(config)
	n.Mode = c.String("mode", "delay")
	if n.Mode == "" {
		n.Mode = "delay"
	}
	n.DelayMs = c.Int64("delayMs", 5000)
	n.RateLimit = c.Int("rateLimit", 1)
	n.RateIntervalMs = c.Int64("rateIntervalMs", 1000)
	n.DropIntermediate = c.Bool("dropIntermediate", n.DropIntermediate)
	return n.Validate()
}

func init() {
	reg := registry.GetGlobalRegistry()
	err := reg.RegisterFactory("delay", func() registry.Node {
		return &Node{Mode: "delay", DelayMs: 5000, RateLimit: 1, RateIntervalMs: 1000}
	}, registry.NodeMetadata{
		ID:          "delay",
		Type:        "delay",
		Name:        "Delay",
		Description: "Holds each message for a fixed delay, or releases queued messages at a steady rate",
		Category:    "function",
		Inputs: []registry.Port{
			{ID: "input", Name: "Input", Description: "Message to delay or rate-limit", Required: true},
		},
		Outputs: []registry.Port{
			{ID: "output", Name: "Output", Description: "Delayed or rate-limited message", Required: true},
		},
		ConfigSchema: registry.Schema{
			Properties: map[string]registry.Property{
				"mode": {
					Type:        "string",
					Description: "delay (fixed hold per message) or rate (steady release rate)",
					Default:     "delay",
					Label:       "Mode",
					Order:       1,
					Widget:      "select",
					Options:     []registry.Option{{Value: "delay", Label: "Delay each message"}, {Value: "rate", Label: "Rate limit"}},
				},
				"delayMs": {
					Type:        "number",
					Description: "Delay in milliseconds (delay mode)",
					Default:     float64(5000),
					Min:         base.FloatPtr(0),
					Label:       "Delay",
					Order:       2,
					Widget:      "duration",
					Unit:        "ms",
					VisibleWhen: &registry.Condition{Property: "mode", Values: []string{"delay"}},
				},
				"rateLimit": {
					Type:        "number",
					Description: "Messages released per rateIntervalMs (rate mode)",
					Default:     float64(1),
					Min:         base.FloatPtr(1),
					Label:       "Messages",
					Order:       3,
					Widget:      "number",
					VisibleWhen: &registry.Condition{Property: "mode", Values: []string{"rate"}},
				},
				"rateIntervalMs": {
					Type:        "number",
					Description: "Interval in milliseconds rateLimit applies to (rate mode)",
					Default:     float64(1000),
					Min:         base.FloatPtr(1),
					Label:       "per",
					Order:       4,
					Widget:      "duration",
					Unit:        "ms",
					VisibleWhen: &registry.Condition{Property: "mode", Values: []string{"rate"}},
				},
				"dropIntermediate": {
					Type:        "boolean",
					Description: "rate mode: keep only the most recently queued message instead of queuing every one",
					Default:     false,
					Label:       "Drop intermediate messages",
					Order:       5,
					Widget:      "boolean",
					VisibleWhen: &registry.Condition{Property: "mode", Values: []string{"rate"}},
				},
			},
		},
		Help: "**Delays each message** by a fixed time, or **limits the rate** to a number of messages per interval (queueing or dropping the rest).",
		Icon: "timer",
		Tags: []string{"function", "delay", "rate-limit", "timing"},
	})
	if err != nil {
		panic(err)
	}
}
