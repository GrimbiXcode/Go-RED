package retry

import (
	"fmt"
	"time"

	"github.com/GrimbiXcode/Go-RED/internal/nodes/base"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

// Values of Node.Confirm.
const (
	ConfirmNext  = "next"
	ConfirmNodes = "nodes"
)

const maxAttempts = 100

// SetConfig implements registry.Node.
func (n *Node) SetConfig(config map[string]any) error {
	c := base.Config(config)
	n.Attempts = c.Int("attempts", 5)
	n.Pause = time.Duration(c.Int64("pauseMs", 1000)) * time.Millisecond
	n.MaxPause = time.Duration(c.Int64("maxPauseMs", 60000)) * time.Millisecond
	n.Confirm = c.String("confirm", ConfirmNext)
	n.Nodes = c.StringSlice("nodes")
	n.Timeout = time.Duration(c.Int64("timeoutMs", 60000)) * time.Millisecond
	switch {
	case n.Attempts < 1 || n.Attempts > maxAttempts:
		return fmt.Errorf("retry: between 1 and %d attempts are possible", maxAttempts)
	case n.Pause < 100*time.Millisecond:
		return fmt.Errorf("retry: the first pause must be 100 ms at least")
	case n.MaxPause < n.Pause:
		return fmt.Errorf("retry: the longest pause cannot be shorter than the first")
	case n.Confirm != ConfirmNext && n.Confirm != ConfirmNodes:
		return fmt.Errorf("retry: unknown value %q for confirm", n.Confirm)
	case n.Confirm == ConfirmNodes && len(n.Nodes) == 0:
		return fmt.Errorf("retry: choose the node that confirms the messages")
	case n.Timeout < time.Second:
		return fmt.Errorf("retry: the wait for the result must be a second at least")
	}
	return nil
}

func init() {
	number := func(v float64) *float64 { return base.FloatPtr(v) }
	err := registry.GetGlobalRegistry().RegisterFactory("retry", func() registry.Node { return &Node{} }, registry.NodeMetadata{
		ID:          "retry",
		Type:        "retry",
		Name:        "Retry",
		Description: "Sends a message again if the nodes behind fail on it",
		Category:    "flow-control",
		Icon:        "repeat",
		Tags:        []string{"flow", "error", "repeat", "backoff"},
		Inputs:      []registry.Port{{ID: "input", Name: "Input", Description: "Any message; msg.reset = true forgets those that wait", Required: true}},
		Outputs: []registry.Port{
			{ID: "output", Name: "Attempts", Description: "The message, again until it works", Required: true},
			{ID: "failed", Name: "Given up", Description: "After the last attempt; msg.retry.error says why"},
		},
		ConfigSchema: registry.Schema{Properties: map[string]registry.Property{
			"attempts": {Type: "number", Default: 5.0, Min: number(1), Max: number(maxAttempts), Label: "Attempts", Order: 1, Widget: registry.WidgetNumber,
				Description: "In all, with the first one"},
			"pauseMs": {Type: "number", Default: 1000.0, Min: number(100), Label: "First pause", Order: 2, Widget: registry.WidgetDuration, Unit: "ms",
				Description: "Doubles after each failure"},
			"maxPauseMs": {Type: "number", Default: 60000.0, Min: number(100), Label: "Longest pause", Order: 3, Widget: registry.WidgetDuration, Unit: "ms"},
			"confirm": {Type: "string", Default: ConfirmNext, Label: "It worked when", Order: 4, Widget: registry.WidgetSelect, Options: []registry.Option{
				{Value: ConfirmNext, Label: "The next node has finished"},
				{Value: ConfirmNodes, Label: "A chosen node has finished"},
			}},
			"nodes": {Type: "array", Default: []any{}, Label: "Nodes that confirm", Order: 5, Widget: registry.WidgetNodeSelect, Multiple: true,
				VisibleWhen: &registry.Condition{Property: "confirm", Values: []string{ConfirmNodes}},
				Description: "One of them is enough"},
			"timeoutMs": {Type: "number", Default: 60000.0, Min: number(1000), Label: "Wait for the result", Order: 6, Widget: registry.WidgetDuration, Unit: "ms",
				Description: "Longer than the work can take. Then it has failed"},
		}},
		Help: "**Repeats a message that failed**, for example because a server does not answer. The pause doubles after each failure and varies a little, so that not everything comes back at the same moment.\n\n" +
			"**When has it worked?** When the next node has finished without an error. `http request` only fails on an answer such as 500 if *An answer other than 2xx is an error* is on. If there are other nodes in between, such as `change`, choose the node that does the work; the message must reach it with `msg._retry`.\n\n" +
			"**After the last attempt** the message goes to the second output, with `msg.retry.error`. If nothing is connected there, this node reports the error: a `catch` node gets it, or the flow keeps the message under *Failed messages*. `catch` nodes do not hear of the attempts before.\n\n" +
			"**Each message is on its own.** One that waits does not hold up the others, so the order can change. Choose *One after another* as the order of this node if it matters.\n\n" +
			"An attempt can have done its work although it failed, for example when only the answer got lost. The receiver should cope with getting a message twice.\n\n" +
			"The messages are in memory. When the flow stops, those that wait fail. Use a `queue` for messages that must survive a restart or a long outage.\n\n" +
			"`msg.retry.attempt` is the number of the attempt. `msg.reset = true` forgets the messages that wait.",
	})
	if err != nil {
		panic(err)
	}
}
