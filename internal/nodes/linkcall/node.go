// Package linkcall provides the Link Call node: it hands its input to a
// Link In node (of its own or of another running flow) and sends on its
// output whatever comes back from a Link Out node in "return" mode at the
// end of that path, like calling a function. A call that does not return
// within the timeout fails with an error a catch node can handle.
//
// The call is recorded on the message as a stack in msg._linkSource (so
// called paths can call further): every entry names the calling node and
// a random event ID. Return (used by Link Out in return mode) pops the
// last entry and resumes the waiting call.
package linkcall

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/GrimbiXcode/Go-RED/internal/nodes/base"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
	"github.com/google/uuid"
)

// Link types.
const (
	LinkStatic  = "static"
	LinkDynamic = "dynamic"
)

// SourceKey is the message property holding the call stack.
const SourceKey = "_linkSource"

// DefaultTimeout is Node-RED's default.
const DefaultTimeout = 30 * time.Second

// ErrTimeout is reported when a call does not return in time.
var ErrTimeout = errors.New("link call: timeout, no message came back from a return link")

// Node is the Link Call node.
type Node struct {
	// Links holds the static target: a Link In node ID, or
	// "flowID:nodeID" in another flow.
	Links []string
	// LinkType is static (Links) or dynamic (msg.target names the Link In
	// node by ID or name).
	LinkType string
	// Timeout bounds the wait for the return; 0 waits forever.
	Timeout time.Duration
}

// pendingCall is one call waiting for its return.
type pendingCall struct {
	owner *Node
	out   registry.Output
	timer *time.Timer
}

var (
	mu      sync.Mutex
	pending = map[string]*pendingCall{}
)

// Receive starts a call: it records the call on the message and delivers
// it to the target. The message comes out of the node when it returns.
func (n *Node) Receive(ctx context.Context, msg registry.Msg, out registry.Output) error {
	rt, ok := base.Runtime(ctx)
	if !ok {
		return errors.New("link call: not running in a flow")
	}
	target, err := n.target(rt, msg)
	if err != nil {
		return err
	}

	event := uuid.NewString()
	stack, _ := msg[SourceKey].([]any)
	msg[SourceKey] = append(append([]any(nil), stack...), map[string]any{
		"id":    rt.NodeID,
		"flow":  rt.FlowID,
		"event": event,
	})

	call := &pendingCall{owner: n, out: out}
	mu.Lock()
	pending[event] = call
	if n.Timeout > 0 {
		failed := registry.CloneMsg(msg)
		popSource(failed)
		call.timer = time.AfterFunc(n.Timeout, func() {
			if take(event) != nil {
				rt.Error(ErrTimeout, failed)
			}
		})
	}
	mu.Unlock()

	if !rt.Deliver(target, msg) {
		take(event)
		return fmt.Errorf("link call: link in node %q is not available", target)
	}
	return nil
}

func (n *Node) target(rt *registry.NodeRuntime, msg registry.Msg) (string, error) {
	if n.LinkType == LinkDynamic {
		name, _ := msg["target"].(string)
		if name == "" {
			return "", errors.New("link call: msg.target names no link in node")
		}
		return rt.FindLink(name)
	}
	if len(n.Links) == 0 {
		return "", errors.New("link call: no link in node selected")
	}
	return n.Links[0], nil
}

// take removes and returns the pending call for event, stopping its timer.
func take(event string) *pendingCall {
	mu.Lock()
	defer mu.Unlock()
	call := pending[event]
	if call == nil {
		return nil
	}
	delete(pending, event)
	if call.timer != nil {
		call.timer.Stop()
	}
	return call
}

// popSource removes the last call entry of msg and returns its event ID.
func popSource(msg registry.Msg) string {
	stack, _ := msg[SourceKey].([]any)
	if len(stack) == 0 {
		return ""
	}
	last, _ := stack[len(stack)-1].(map[string]any)
	if rest := stack[:len(stack)-1]; len(rest) > 0 {
		msg[SourceKey] = rest
	} else {
		delete(msg, SourceKey)
	}
	event, _ := last["event"].(string)
	return event
}

// Return resumes the call msg belongs to (the last entry of
// msg._linkSource): the calling Link Call node sends msg on its output.
// It reports false when msg was not part of a call or the call is gone
// (timed out, or its flow was redeployed).
func Return(msg registry.Msg) bool {
	event := popSource(msg)
	if event == "" {
		return false
	}
	call := take(event)
	if call == nil {
		return false
	}
	call.out.Send(0, msg)
	return true
}

// Close drops the node's pending calls (registry.Closeable): their flow is
// stopping, so nothing would be sent.
func (n *Node) Close() error {
	mu.Lock()
	defer mu.Unlock()
	for event, call := range pending {
		if call.owner == n {
			if call.timer != nil {
				call.timer.Stop()
			}
			delete(pending, event)
		}
	}
	return nil
}

// SetConfig implements registry.Node.
func (n *Node) SetConfig(config map[string]interface{}) error {
	c := base.Config(config)
	n.Links = nil
	switch raw := config["links"].(type) {
	case string:
		if raw != "" {
			n.Links = []string{raw}
		}
	case []interface{}:
		// Node-RED's shape: a list with one entry.
		for _, v := range raw {
			if s, ok := v.(string); ok && s != "" {
				n.Links = append(n.Links, s)
			}
		}
	}
	n.LinkType = c.String("linkType", LinkStatic)
	seconds := c.Float("timeout", DefaultTimeout.Seconds())
	if seconds < 0 {
		return errors.New("link call: timeout cannot be negative")
	}
	n.Timeout = time.Duration(seconds * float64(time.Second))
	switch n.LinkType {
	case LinkStatic:
		if len(n.Links) > 1 {
			return errors.New("link call: select one link in node")
		}
	case LinkDynamic:
	default:
		return fmt.Errorf("link call: unknown link type %q", n.LinkType)
	}
	return nil
}

func init() {
	reg := registry.GetGlobalRegistry()
	err := reg.RegisterFactory("link call", func() registry.Node {
		return &Node{LinkType: LinkStatic, Timeout: DefaultTimeout}
	}, registry.NodeMetadata{
		ID:          "link call",
		Type:        "link call",
		Name:        "Link Call",
		Description: "Calls a Link In node, also in another flow, and outputs the message a return Link Out sends back",
		Category:    "flow-control",
		Inputs: []registry.Port{
			{ID: "input", Name: "Input", Description: "Message to hand to the called path", Required: true},
		},
		Outputs: []registry.Port{
			{ID: "output", Name: "Output", Description: "The message returned by the called path", Required: true},
		},
		ConfigSchema: registry.Schema{
			Properties: map[string]registry.Property{
				"linkType": {
					Type:        "string",
					Description: "static calls the selected node, dynamic the node named in msg.target",
					Default:     LinkStatic,
					Enum:        []string{LinkStatic, LinkDynamic},
					Options:     []registry.Option{{Value: LinkStatic, Label: "fixed target"}, {Value: LinkDynamic, Label: "msg.target (ID or name)"}},
					Label:       "Link type",
					Order:       1,
					Widget:      registry.WidgetSelect,
				},
				"links": {
					Type:        "string",
					Description: "The Link In node to call, in this or another flow (\"flowID:nodeID\")",
					Default:     "",
					Label:       "Link in node",
					Order:       2,
					Widget:      registry.WidgetNodeSelect,
					NodeTypes:   []string{"link in"},
					CrossFlow:   true,
					VisibleWhen: &registry.Condition{Property: "linkType", Values: []string{LinkStatic}},
				},
				"timeout": {
					Type:        "number",
					Description: "Seconds to wait for the return (0 = no limit)",
					Default:     DefaultTimeout.Seconds(),
					Min:         base.FloatPtr(0),
					Label:       "Timeout (s)",
					Order:       3,
					Widget:      registry.WidgetNumber,
				},
			},
		},
		Help: "**Calls a path of nodes like a function.** The message goes to the selected `link in` node (in this or another flow); a `link out` node in *return* mode at the end of that path sends it back, and it leaves this node. Without a return within the timeout the call fails with an error that a `catch` node can handle.",
		Icon: "corner-down-right",
		Tags: []string{"flow-control", "link", "call"},
	})
	if err != nil {
		panic(err)
	}
}
