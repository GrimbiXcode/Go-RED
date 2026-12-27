// Package leadergate provides the node that lets messages through only on the
// active server of a standby group.
//
// It belongs into a flow that also runs on the reserve
// (engine.FlowConfig.RunOnReserve). Such a flow keeps its connections and
// values up to date everywhere, and the gate in front of the nodes that act
// keeps two servers from giving the same command. It asks for every message
// whether the lease of this server still counts.
package leadergate

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"sync"
	"time"

	"github.com/GrimbiXcode/Go-RED/internal/nodes/base"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

// The outputs.
const (
	outActive = iota
	outReserve
)

// Values of the property takeover.
const (
	takeoverNothing = "nothing"
	takeoverLast    = "last"
)

// maxTopics bounds what is kept for a takeover.
const maxTopics = 1000

// lookEvery is how often the node looks whether something changed. A test
// shortens it.
var lookEvery = 200 * time.Millisecond

type kept struct {
	msg registry.Msg
	at  time.Time
}

// Node is a leader gate.
type Node struct {
	// Last sends the last message of each topic when this server takes over,
	// unless it is older than MaxAge (0: whatever its age).
	Last   bool
	MaxAge time.Duration

	mu    sync.Mutex
	kept  map[string]kept
	shown *bool
	now   func() time.Time
}

// Start implements registry.Starter: it notices a takeover without a message.
func (n *Node) Start(ctx context.Context, out registry.Output) error {
	rt, _ := base.Runtime(ctx)
	ticker := time.NewTicker(lookEvery)
	defer ticker.Stop()
	for {
		n.mu.Lock()
		leads := rt.Leads()
		n.show(rt, leads)
		if leads {
			n.takeOver(out)
		}
		n.mu.Unlock()
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
		}
	}
}

// Receive implements registry.InputNode.
func (n *Node) Receive(ctx context.Context, msg registry.Msg, out registry.Output) error {
	rt, _ := base.Runtime(ctx)
	topic, _ := msg["topic"].(string)
	n.mu.Lock() // also while sending, which does not wait, to keep the order
	defer n.mu.Unlock()
	leads := rt.Leads()
	n.show(rt, leads)
	if leads {
		delete(n.kept, topic) // this one is newer
		n.takeOver(out)
		out.Send(outActive, msg)
		return nil
	}
	if n.Last {
		n.keep(topic, msg)
	}
	out.Send(outReserve, msg)
	return nil
}

func (n *Node) keep(topic string, msg registry.Msg) {
	if n.kept == nil {
		n.kept = map[string]kept{}
	}
	if _, known := n.kept[topic]; !known && len(n.kept) >= maxTopics {
		oldest, at := "", time.Time{}
		for t, k := range n.kept {
			if at.IsZero() || k.at.Before(at) {
				oldest, at = t, k.at
			}
		}
		delete(n.kept, oldest)
	}
	n.kept[topic] = kept{registry.CloneMsg(msg), n.now()}
}

// takeOver sends what was kept, the oldest first.
func (n *Node) takeOver(out registry.Output) {
	if len(n.kept) == 0 {
		return
	}
	due := make([]kept, 0, len(n.kept))
	for _, k := range n.kept {
		if n.MaxAge == 0 || n.now().Sub(k.at) <= n.MaxAge {
			due = append(due, k)
		}
	}
	n.kept = nil
	slices.SortFunc(due, func(a, b kept) int { return cmp.Compare(a.at.UnixNano(), b.at.UnixNano()) })
	for _, k := range due {
		out.Send(outActive, k.msg)
	}
}

func (n *Node) show(rt *registry.NodeRuntime, leads bool) {
	if n.shown != nil && *n.shown == leads {
		return
	}
	n.shown = &leads
	if leads {
		rt.Status(registry.Status{Fill: "green", Shape: "dot", Text: "active"})
	} else {
		rt.Status(registry.Status{Fill: "grey", Shape: "ring", Text: "reserve"})
	}
}

// SetConfig implements registry.Node.
func (n *Node) SetConfig(config map[string]any) error {
	c := base.Config(config)
	switch takeover := c.String("takeover", takeoverNothing); takeover {
	case takeoverNothing, takeoverLast:
		n.Last = takeover == takeoverLast
	default:
		return fmt.Errorf("leader gate: unknown setting %q for a takeover", takeover)
	}
	age := c.Float("maxAge", 60)
	if !(age >= 0 && age <= 1e9) {
		return fmt.Errorf("leader gate: the age must be a number of seconds from 0")
	}
	n.MaxAge = time.Duration(age * float64(time.Second))
	return nil
}

func init() {
	err := registry.GetGlobalRegistry().RegisterFactory("leader gate", func() registry.Node { return &Node{now: time.Now} }, registry.NodeMetadata{
		ID:          "leader gate",
		Type:        "leader gate",
		Name:        "Leader gate",
		Description: "Lets messages through only on the active server of a standby group",
		Category:    "function",
		Inputs:      []registry.Port{{ID: "input", Name: "Input", Description: "Message, such as a command for a machine", Required: true}},
		Outputs: []registry.Port{
			{ID: "active", Name: "Active", Description: "Messages while this server is the active one", Required: true},
			{ID: "reserve", Name: "Reserve", Description: "Messages while another server is, or may be"},
		},
		ConfigSchema: registry.Schema{
			Properties: map[string]registry.Property{
				"takeover": {
					Type: "string", Default: takeoverNothing, Label: "When this server takes over", Order: 1, Widget: registry.WidgetSelect,
					Options: []registry.Option{{Value: takeoverNothing, Label: "Wait for the next message"}, {Value: takeoverLast, Label: "Send the last message of each topic"}},
				},
				"maxAge": {
					Type: "number", Default: float64(60), Min: base.FloatPtr(0), Label: "Not if older than (seconds)", Order: 2, Widget: registry.WidgetNumber,
					Description: "0 sends it whatever its age",
					VisibleWhen: &registry.Condition{Property: "takeover", Values: []string{takeoverLast}},
				},
			},
		},
		Help: "**Only the active server acts.** In a standby group, flows run on one server. A flow with *Also run on the reserve* in its settings runs on all of them, so its connections and values are ready when a server takes over. Put this node in front of everything that acts there: commands for machines, database entries, notifications.\n\n- Messages leave at *Active* on the active server, and at *Reserve* on the others, also when the hub does not answer.\n- On a server without a standby group everything leaves at *Active*.\n- *Send the last message of each topic* gives machines the current value at once after a takeover. The other server may have sent the same one before, so do not use it for messages that count or add something.\n\nThe node decides when a message comes. What takes long behind it may still be under way when another server takes over. It is no safety function.",
		Icon: "shield-check",
		Tags: []string{"function", "standby", "reserve", "leader", "fleet"},
	})
	if err != nil {
		panic(err)
	}
}
