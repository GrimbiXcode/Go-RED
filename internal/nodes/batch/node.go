// Package batch provides the Batch node implementation.
//
// Batch groups incoming messages into one combined message whose payload
// is an array of the buffered payloads, in one of two modes:
//   - "count" (the default): flush once Count messages have arrived.
//   - "interval": flush whatever is buffered every IntervalMs from Start
//     (registry.Starter, the same ticker-and-flush shape
//     internal/nodes/delay's rate mode uses).
//
// Node-RED's overlap option (repeating some messages across consecutive
// batches) is not implemented (see docs/NODE_PALETTE_PLAN.md, Phase 4).
package batch

import (
	"context"
	"fmt"
	"sync"
	"time"

	"github.com/GrimbiXcode/Go-RED/internal/nodes/base"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

// Node holds a Batch node's configuration and buffer.
type Node struct {
	// Mode is "count" or "interval".
	Mode string
	// Count is the buffer size that triggers a flush in "count" mode.
	Count int
	// IntervalMs is the flush period in "interval" mode.
	IntervalMs int64

	mu     sync.Mutex
	buffer []registry.Msg
}

// Receive buffers input. In "count" mode it sends a combined message on
// port 0 once Count messages have accumulated (and nothing otherwise); in
// "interval" mode it never sends - Start flushes the buffer on its own
// schedule instead.
func (n *Node) Receive(ctx context.Context, input registry.Msg, out registry.Output) error {
	if n.Mode == "interval" {
		n.mu.Lock()
		n.buffer = append(n.buffer, input)
		n.mu.Unlock()
		return nil
	}

	n.mu.Lock()
	n.buffer = append(n.buffer, input)
	var flushed []registry.Msg
	if len(n.buffer) >= n.Count {
		flushed = n.buffer
		n.buffer = nil
	}
	n.mu.Unlock()

	if flushed != nil {
		out.Send(0, assemble(flushed))
	}
	return nil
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
			n.mu.Lock()
			flushed := n.buffer
			n.buffer = nil
			n.mu.Unlock()
			if len(flushed) > 0 {
				out.Send(0, assemble(flushed))
			}
		}
	}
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
func assemble(msgs []registry.Msg) registry.Msg {
	payloads := make([]interface{}, len(msgs))
	for i, m := range msgs {
		payloads[i] = m["payload"]
	}
	// The combined message otherwise takes its non-payload fields (topic,
	// etc.) from the first buffered message, same as Join does for its
	// reassembled message.
	out := msgs[0]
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
					Type:        "string",
					Description: "count (flush at N messages) or interval (flush every intervalMs)",
					Default:     "count",
					Label:       "Mode",
					Order:       1,
					Widget:      "select",
					Options:     []registry.Option{{Value: "count", Label: "Number of messages"}, {Value: "interval", Label: "Time interval"}},
				},
				"count": {
					Type:        "number",
					Description: "Messages per batch (count mode)",
					Default:     float64(10),
					Min:         base.FloatPtr(1),
					Label:       "Count",
					Order:       2,
					Widget:      "number",
					VisibleWhen: &registry.Condition{Property: "mode", Values: []string{"count"}},
				},
				"intervalMs": {
					Type:        "number",
					Description: "Flush period in milliseconds (interval mode)",
					Default:     float64(1000),
					Min:         base.FloatPtr(1),
					Label:       "Interval",
					Order:       3,
					Widget:      "duration",
					Unit:        "ms",
					VisibleWhen: &registry.Condition{Property: "mode", Values: []string{"interval"}},
				},
			},
		},
		Help: "**Collects messages into batches.** Emits one message with `msg.payload` as an array, either every *n* messages or every interval.",
		Icon: "layers",
		Tags: []string{"flow-control", "batch", "sequence"},
	})
	if err != nil {
		panic(err)
	}
}
