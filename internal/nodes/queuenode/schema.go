package queuenode

import (
	"fmt"
	"time"

	"github.com/GrimbiXcode/Go-RED/internal/nodes/base"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

// Values of Node.Confirm and Node.Full.
const (
	ConfirmNext  = "next"
	ConfirmNodes = "nodes"

	FullReject = "reject"
	FullOldest = "oldest"
)

const (
	defaultMessages = 100000
	defaultMB       = 100
	maxParallel     = 100
)

// SetConfig implements registry.Node.
func (n *Node) SetConfig(config map[string]any) error {
	c := base.Config(config)
	n.Confirm = c.String("confirm", ConfirmNext)
	n.Nodes = c.StringSlice("nodes")
	n.Parallel = c.Int("parallel", 1)
	n.Timeout = time.Duration(c.Int64("timeoutMs", 60000)) * time.Millisecond
	n.Retry = time.Duration(c.Int64("retryMs", 1000)) * time.Millisecond
	n.Attempts = c.Int("attempts", 0)
	n.MaxMessages = c.Int("maxMessages", defaultMessages)
	n.MaxBytes = int64(c.Int("maxMB", defaultMB)) << 20
	n.MaxAge = time.Duration(c.Int64("maxAgeMs", 0)) * time.Millisecond
	n.Full = c.String("full", FullReject)
	if n.name = "queue"; c.Buffered() {
		n.name, n.buffer, n.Confirm, n.Timeout = "buffer", true, ConfirmNext, 0
	}
	switch {
	case n.Confirm != ConfirmNext && n.Confirm != ConfirmNodes:
		return fmt.Errorf("%s: unknown value %q for confirm", n.name, n.Confirm)
	case n.Confirm == ConfirmNodes && len(n.Nodes) == 0:
		return fmt.Errorf("%s: choose the node that confirms the messages", n.name)
	case n.Parallel < 1 || n.Parallel > maxParallel && !n.buffer:
		return fmt.Errorf("%s: between 1 and %d messages can be under way", n.name, maxParallel)
	case n.Timeout < time.Second && !n.buffer:
		return fmt.Errorf("%s: the wait for a confirmation must be a second at least", n.name)
	case n.Retry < 100*time.Millisecond:
		return fmt.Errorf("%s: the pause before the next attempt must be 100 ms at least", n.name)
	case n.Attempts < 0, n.MaxAge < 0:
		return fmt.Errorf("%s: limits cannot be negative", n.name)
	case n.MaxMessages < 1 || n.MaxBytes < 1:
		return fmt.Errorf("%s: the limits for messages and size must be 1 at least", n.name)
	case n.Full != FullReject && n.Full != FullOldest:
		return fmt.Errorf("%s: unknown value %q for full", n.name, n.Full)
	}
	return nil
}

func init() {
	number := func(v float64) *float64 { return base.FloatPtr(v) }
	err := registry.GetGlobalRegistry().RegisterFactory("queue", func() registry.Node { return &Node{} }, registry.NodeMetadata{
		ID:          "queue",
		Type:        "queue",
		Name:        "Queue",
		Description: "Keeps messages on disk until the next node has handled them",
		Category:    "storage",
		Icon:        "layers",
		Tags:        []string{"storage", "buffer", "retry", "offline", "store and forward"},
		Inputs:      []registry.Port{{ID: "input", Name: "Input", Description: "Message to keep; msg.reset = true empties the queue", Required: true}},
		Outputs: []registry.Port{
			{ID: "output", Name: "Messages", Description: "The oldest message, again until it is confirmed", Required: true},
			{ID: "refused", Name: "Not delivered", Description: "Messages that were given up; msg.queue.reason says why"},
		},
		ConfigSchema: registry.Schema{Properties: map[string]registry.Property{
			"confirm": {Type: "string", Default: ConfirmNext, Label: "Done when", Order: 1, Widget: registry.WidgetSelect, Options: []registry.Option{
				{Value: ConfirmNext, Label: "The next node has finished"},
				{Value: ConfirmNodes, Label: "A chosen node has finished"},
			}},
			"nodes": {Type: "array", Default: []any{}, Label: "Nodes that confirm", Order: 2, Widget: registry.WidgetNodeSelect, Multiple: true,
				VisibleWhen: &registry.Condition{Property: "confirm", Values: []string{ConfirmNodes}},
				Description: "One of them is enough"},
			"parallel": {Type: "number", Default: 1.0, Min: number(1), Max: number(maxParallel), Label: "Messages at a time", Order: 3, Widget: registry.WidgetNumber,
				Description: "With 1 the order is kept"},
			"timeoutMs": {Type: "number", Default: 60000.0, Min: number(1000), Label: "Wait for the confirmation", Group: "When it fails", Order: 4, Widget: registry.WidgetDuration, Unit: "ms",
				Description: "Longer than the work can take. Then it has failed"},
			"retryMs": {Type: "number", Default: 1000.0, Min: number(100), Label: "Pause before the next attempt", Group: "When it fails", Order: 5, Widget: registry.WidgetDuration, Unit: "ms",
				Description: "Doubles each time, up to a minute"},
			"attempts": {Type: "number", Default: 0.0, Min: number(0), Label: "Attempts", Group: "When it fails", Order: 6, Widget: registry.WidgetNumber,
				Description: "Then it goes to the second output. 0: until it works"},
			"maxMessages": {Type: "number", Default: float64(defaultMessages), Min: number(1), Label: "Messages at most", Group: "Limits", Order: 7, Widget: registry.WidgetNumber},
			"maxMB":       {Type: "number", Default: float64(defaultMB), Min: number(1), Label: "Size at most (MB)", Group: "Limits", Order: 8, Widget: registry.WidgetNumber},
			"full": {Type: "string", Default: FullReject, Label: "When it is full", Group: "Limits", Order: 9, Widget: registry.WidgetSelect, Options: []registry.Option{
				{Value: FullReject, Label: "Refuse new messages with an error"},
				{Value: FullOldest, Label: "Give up the oldest"},
			}},
			"maxAgeMs": {Type: "number", Default: 0.0, Min: number(0), Label: "Give up after", Group: "Limits", Order: 10, Widget: registry.WidgetDuration, Unit: "ms",
				Description: "Age of a message. 0 means never"},
		}},
		Help: "**Keeps messages on the disk of the server** and hands them on in order, each until it is handled. An outage of the network or of a server delays messages instead of losing them, and they survive a restart and a power failure.\n\n" +
			"**When is a message done?** When the next node has finished it without an error: `mqtt out` with QoS 1 when the broker has confirmed it, `http request` when the answer is there (turn on *An answer other than 2xx is an error* there). If there are other nodes in between, such as `change`, choose the node that does the work; the message must reach it with `msg._queue`.\n\n" +
			"**If it fails** or takes too long, the message is sent again after a pause, and the ones behind it wait. After a crash the last messages can come twice, so the receiver should cope with that.\n\n" +
			"**Second output.** Messages that were given up: after the last attempt, too old, or pushed out of a full queue. `msg.queue` has `reason` (`attempts`, `age`, `full`, `damaged`), `error`, `attempts` and `at`, the time the message came. If nothing is connected they count as lost. For long outages leave *Attempts* at 0.\n\n" +
			"Every message has `msg.queue.at` and `msg.queue.attempts`. `msg.reset = true` empties the queue. A connection that waits for an answer cannot be stored: answer an `http in` request beside the queue, not behind it. Messages are stored readable, not encrypted.\n\n" +
			"The messages of a deleted node are kept for seven days, in case it comes back.",
	})
	if err != nil {
		panic(err)
	}
}
