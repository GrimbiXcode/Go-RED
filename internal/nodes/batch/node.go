// Package batch provides the Batch node implementation.
//
// Batch groups incoming messages into one combined message whose payload
// is an array of the buffered payloads, in one of two modes:
//   - "count" (the default): flush once Count messages have arrived. The
//     last Overlap of them are in the next batch, too, as in Node-RED.
//   - "interval": flush whatever is buffered every IntervalMs from Start.
//     With WindowMs a batch has the messages of a longer time.
package batch

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/GrimbiXcode/Go-RED/internal/nodes/base"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

type arrival struct {
	msg registry.Msg
	at  time.Time
}

// Node holds a Batch node's configuration and buffer.
type Node struct {
	// Mode is "count" or "interval".
	Mode string
	// Count is the buffer size that triggers a flush in "count" mode, Overlap
	// how many of them stay for the next batch.
	Count, Overlap int
	// IntervalMs is the flush period in "interval" mode, WindowMs how far a
	// batch reaches back; not more than IntervalMs: to the batch before.
	IntervalMs, WindowMs int64

	mu     sync.Mutex
	buffer []arrival
}

// Receive buffers input. In "count" mode it sends a combined message on
// port 0 once Count messages have accumulated (and nothing otherwise); in
// "interval" mode it never sends - Start flushes the buffer on its own
// schedule instead.
func (n *Node) Receive(_ context.Context, input registry.Msg, out registry.Output) error {
	n.mu.Lock()
	n.buffer = append(n.buffer, arrival{input, time.Now()})
	var flushed registry.Msg
	if n.Mode != "interval" && len(n.buffer) >= n.Count {
		flushed = n.takeLocked(min(n.Overlap, len(n.buffer)-1))
	}
	n.mu.Unlock()

	if flushed != nil {
		out.Send(0, flushed)
	}
	return nil
}

// takeLocked combines what is buffered and keeps the last messages of it.
func (n *Node) takeLocked(keep int) registry.Msg {
	all := n.buffer
	n.buffer = nil
	if keep > 0 { // the flow may change what it gets
		for _, a := range all[len(all)-keep:] {
			n.buffer = append(n.buffer, arrival{registry.CloneMsg(a.msg), a.at})
		}
	}
	return assemble(all)
}

// Start flushes whatever is buffered every IntervalMs, in "interval" mode
// only. In "count" mode there's nothing to do on a schedule; Start simply
// waits for ctx to be cancelled. Either way, whatever is still buffered
// when ctx ends is dropped (the flow is being undeployed).
func (n *Node) Start(ctx context.Context, out registry.Output) error {
	defer n.clearBuffer()
	if n.Mode != "interval" {
		<-ctx.Done()
		return nil
	}

	ticker := time.NewTicker(time.Duration(n.IntervalMs) * time.Millisecond)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
			if flushed := n.window(time.Now()); flushed != nil {
				out.Send(0, flushed)
			}
		}
	}
}

// window returns the batch that is due at now, nil without messages.
func (n *Node) window(now time.Time) registry.Msg {
	n.mu.Lock()
	defer n.mu.Unlock()
	keep := 0
	if n.WindowMs > n.IntervalMs {
		oldest := now.Add(-time.Duration(n.WindowMs) * time.Millisecond)
		for len(n.buffer) > 0 && !n.buffer[0].at.After(oldest) {
			n.buffer = n.buffer[1:]
		}
		keep = len(n.buffer)
	}
	if len(n.buffer) == 0 {
		return nil
	}
	return n.takeLocked(keep)
}

// Close drops any buffered messages (registry.Closeable): the engine calls
// it after Start has returned, so this only matters for a node that was
// never started (a failed Deploy).
func (n *Node) Close() error {
	n.clearBuffer()
	return nil
}

func (n *Node) clearBuffer() {
	n.mu.Lock()
	n.buffer = nil
	n.mu.Unlock()
}

// assemble combines the buffered messages (owned by the node) into one.
func assemble(msgs []arrival) registry.Msg {
	payloads := make([]interface{}, len(msgs))
	for i, m := range msgs {
		payloads[i] = m.msg["payload"]
	}
	// The combined message otherwise takes its non-payload fields (topic,
	// etc.) from the first buffered message, same as Join does for its
	// reassembled message.
	out := msgs[0].msg
	out["payload"] = payloads
	return out
}

// Validate checks the configuration.
func (n *Node) Validate() error {
	switch n.Mode {
	case "", "count", "interval":
	default:
		return fmt.Errorf("batch: unsupported mode %q", n.Mode)
	}
	if n.Count < 0 {
		return fmt.Errorf("batch: count cannot be negative")
	}
	if n.IntervalMs < 0 {
		return fmt.Errorf("batch: intervalMs cannot be negative")
	}
	if n.WindowMs < 0 || n.Overlap < 0 {
		return errors.New("batch: what batches have in common cannot be negative")
	}
	if n.Mode != "interval" && n.Overlap > 0 && n.Overlap >= n.Count {
		return fmt.Errorf("batch: a batch of %d messages cannot begin with %d of the last one", n.Count, n.Overlap)
	}
	return nil
}

// SetConfig implements registry.Node.
func (n *Node) SetConfig(config map[string]interface{}) error {
	n.Mode = "count"
	if m, ok := config["mode"].(string); ok && m != "" {
		n.Mode = m
	}
	n.Count = 10
	if c, ok := config["count"].(float64); ok {
		n.Count = int(c)
	}
	n.IntervalMs = 1000
	if i, ok := config["intervalMs"].(float64); ok {
		n.IntervalMs = int64(i)
	}
	n.Overlap = int(base.Config(config).Int64("overlap", 0))
	n.WindowMs = base.Config(config).Int64("windowMs", 0)
	return n.Validate()
}

func init() {
	reg := registry.GetGlobalRegistry()
	err := reg.RegisterFactory("batch", func() registry.Node {
		return &Node{Mode: "count", Count: 10, IntervalMs: 1000}
	}, registry.NodeMetadata{
		ID:          "batch",
		Type:        "batch",
		Name:        "Batch",
		Description: "Groups messages into one combined message, by count or on a fixed interval",
		Category:    "flow-control",
		Inputs: []registry.Port{
			{ID: "input", Name: "Input", Description: "Message to buffer", Required: true},
		},
		Outputs: []registry.Port{
			{ID: "output", Name: "Output", Description: "Combined message: payload is an array of the buffered payloads", Required: true},
		},
		ConfigSchema: registry.Schema{
			Properties: map[string]registry.Property{
				"mode": {
					Type:    "string",
					Default: "count",
					Label:   "Mode",
					Order:   1,
					Widget:  "select",
					Options: []registry.Option{{Value: "count", Label: "Number of messages"}, {Value: "interval", Label: "Time interval"}},
				},
				"count": {
					Type:        "number",
					Default:     float64(10),
					Min:         base.FloatPtr(1),
					Label:       "Messages per batch",
					Order:       2,
					Widget:      "number",
					VisibleWhen: &registry.Condition{Property: "mode", Values: []string{"count"}},
				},
				"intervalMs": {
					Type:        "number",
					Default:     float64(1000),
					Min:         base.FloatPtr(1),
					Label:       "Interval",
					Order:       3,
					Widget:      "duration",
					Unit:        "ms",
					VisibleWhen: &registry.Condition{Property: "mode", Values: []string{"interval"}},
				},
				"overlap": {Type: "number", Default: 0.0, Min: base.FloatPtr(0), Label: "Of these, from the last batch", Order: 4, Widget: registry.WidgetNumber,
					Description: "0: every message is in one batch only", VisibleWhen: &registry.Condition{Property: "mode", Values: []string{"count"}}},
				"windowMs": {Type: "number", Default: 0.0, Min: base.FloatPtr(0), Label: "Messages of the last", Order: 5, Widget: registry.WidgetDuration, Unit: "ms",
					Description: "0: those since the last batch", VisibleWhen: &registry.Condition{Property: "mode", Values: []string{"interval"}}},
			},
		},
		Help: "**Collects messages into batches.** Emits one message with `msg.payload` as an array, either every *n* messages or every interval.\n\n**Overlapping batches.** With 10 messages, 9 of them from the last batch, each message makes a batch with the ten latest, for example for a moving average. With an interval of a minute and messages of the last ten minutes, one comes every minute with all of that time. A batch without messages is not sent.",
		Icon: "layers",
		Tags: []string{"flow-control", "batch", "sequence"},
	})
	if err != nil {
		panic(err)
	}
}
