// Package remotelinkcall provides the "remote link call" node: it sends a
// message over an MQTT broker to a "remote link in" node of another server
// and waits for the answer that a "remote link out" node in return mode sends
// back (internal/nodes/remotelink).
package remotelinkcall

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strings"
	"sync"
	"time"

	"github.com/GrimbiXcode/Go-RED/internal/nodes/base"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/mqttbroker"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/mqttin"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/remotelink"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
	"github.com/GrimbiXcode/Go-RED/internal/tracing"
	"github.com/GrimbiXcode/Go-RED/internal/typedvalue"
)

const (
	nodeType       = "remote link call"
	defaultTimeout = 30 * time.Second
	maxTimeout     = time.Hour
)

// ErrTimeout is what a call fails with that got no answer.
var ErrTimeout = errors.New("no answer")

// Node is a "remote link call" node.
type Node struct {
	remotelink.Settings
	Link    string
	Server  typedvalue.Value
	Timeout time.Duration

	left  remotelink.LeftOut
	ready chan struct{} // closed when the answers are subscribed

	mu      sync.Mutex
	waiting map[string]chan registry.Msg // by the ID of the call
	refused error                        // why no answer can come
}

// Open implements registry.Opener.
func (n *Node) Open(*registry.NodeRuntime) error {
	n.ready, n.waiting = make(chan struct{}), map[string]chan registry.Msg{}
	return nil
}

// ReceiveTimeout tells the engine how long a call may take.
func (n *Node) ReceiveTimeout() time.Duration { return n.Timeout + time.Second }

// Start implements registry.Starter: it receives the answers.
func (n *Node) Start(ctx context.Context, _ registry.Output) error {
	rt, ok := registry.RuntimeFromContext(ctx)
	if !ok {
		return errors.New("remote link call: not running in a flow")
	}
	broker, err := n.Find(rt)
	if err != nil {
		return fmt.Errorf("remote link call: %w", err)
	}
	end := broker.Subscribe(mqttbroker.Subscription{
		Filter: n.Answer(remotelink.Self().ID, rt.FlowID, rt.NodeID),
		QoS:    n.QoS,
		Message: func(m *mqttbroker.Message) {
			defer m.Ack()
			n.answered(rt, m)
		},
		Connected: func(connected bool) {
			n.refuse(nil)
			if ctx.Err() == nil {
				rt.Status(mqttin.ConnectedStatus(connected, n.Link))
			}
		},
		Failed: func(err error) {
			n.refuse(err)
			if ctx.Err() == nil {
				rt.Status(mqttin.FailedStatus(broker, err))
				rt.Error(fmt.Errorf("remote link call: cannot receive answers: %w", err), nil)
			}
		},
	})
	close(n.ready)
	<-ctx.Done()
	end()
	return nil
}

func (n *Node) refuse(err error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.refused = err
}

// answered hands an answer to the call that waits for it. One that comes too
// late, or twice, is nobody's.
func (n *Node) answered(rt *registry.NodeRuntime, m *mqttbroker.Message) {
	e, msg, err := remotelink.Open(m.Payload, n.Link)
	if err != nil {
		rt.Error(fmt.Errorf("remote link call: message on %q: %w", m.Topic, err), nil)
		return
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	if to := n.waiting[e.Answer]; to != nil {
		delete(n.waiting, e.Answer)
		to <- msg
	}
}

// Receive implements registry.InputNode: it ends with the answer.
func (n *Node) Receive(ctx context.Context, msg registry.Msg, out registry.Output) error {
	rt, ok := registry.RuntimeFromContext(ctx)
	if !ok {
		return errors.New("remote link call: not running in a flow")
	}
	broker, err := n.Find(rt)
	if err != nil {
		return fmt.Errorf("remote link call: %w", err)
	}
	values, _ := base.Resolvers(ctx, msg)
	v, err := n.Server.Resolve(values)
	if err != nil {
		return fmt.Errorf("remote link call: server: %w", err)
	}
	server, err := remotelink.ServerName(v)
	if err != nil {
		return registry.Permanent(fmt.Errorf("remote link call: %w", err))
	}

	ctx, cancel := context.WithTimeoutCause(ctx, n.Timeout, fmt.Errorf("%w from %q within %s: is this server running, and does it have a remote link in %q?", ErrTimeout, server, n.Timeout, n.Link))
	defer cancel()
	select {
	case <-n.ready:
	case <-ctx.Done():
		return fmt.Errorf("remote link call: %w", context.Cause(ctx))
	}

	e, left, err := remotelink.New(ctx, rt, msg)
	if err != nil {
		return registry.Permanent(fmt.Errorf("remote link call: %w", err))
	}
	n.left.Warn(rt, nodeType, left)
	e.Renew()
	e.Call = &remotelink.Call{Flow: rt.FlowID, Node: rt.NodeID, TimeoutMs: n.Timeout.Milliseconds()}
	payload, err := json.Marshal(e)
	if err != nil {
		return registry.Permanent(fmt.Errorf("remote link call: %w", err))
	}

	answer := make(chan registry.Msg, 1)
	n.mu.Lock()
	refused := n.refused
	n.waiting[e.ID] = answer
	n.mu.Unlock()
	defer func() {
		n.mu.Lock()
		delete(n.waiting, e.ID)
		n.mu.Unlock()
	}()
	if refused != nil {
		return fmt.Errorf("remote link call: cannot receive answers: %w", refused)
	}

	// With MQTT 5 the broker drops a call that nobody waits for any more.
	expiry := uint32(math.Ceil(n.Timeout.Seconds()))
	p := mqttbroker.Publication{Topic: n.To(server, n.Link), Payload: payload, QoS: n.QoS, Properties: &mqttbroker.Properties{Expiry: &expiry}}
	registry.SpanOf(ctx).SetKind(tracing.Client)
	if err := broker.Publish(ctx, p, func() { registry.AllowNext(ctx) }); err != nil {
		if errors.Is(err, context.DeadlineExceeded) {
			err = mqttbroker.ErrNotConnected
		}
		return fmt.Errorf("remote link call: %w", err)
	}
	select {
	case got := <-answer:
		remotelink.Restore(got, msg, left)
		out.Send(0, got)
		return nil
	case <-ctx.Done():
		return fmt.Errorf("remote link call: %w", context.Cause(ctx))
	}
}

// SetConfig implements registry.Node.
func (n *Node) SetConfig(config map[string]any) error {
	c := base.Config(config)
	var err error
	if n.Settings, err = remotelink.ReadSettings(c); err != nil {
		return fmt.Errorf("remote link call: %w", err)
	}
	n.Link = strings.TrimSpace(c.String("link", ""))
	if err := remotelink.CheckLink(n.Link); err != nil {
		return fmt.Errorf("remote link call: %w", err)
	}
	if n.Server, err = remotelink.ReadServer(config["server"]); err != nil {
		return fmt.Errorf("remote link call: %w", err)
	}
	seconds := c.Float("timeout", defaultTimeout.Seconds())
	if !(seconds >= 1 && seconds <= maxTimeout.Seconds()) {
		return errors.New("remote link call: the timeout must be between a second and an hour")
	}
	n.Timeout = time.Duration(seconds * float64(time.Second))
	return nil
}

func init() {
	err := registry.GetGlobalRegistry().RegisterFactory(nodeType, func() registry.Node { return &Node{} }, registry.NodeMetadata{
		ID:          nodeType,
		Type:        nodeType,
		Name:        "Remote Link Call",
		Description: "Calls a path of nodes on another server and outputs its answer",
		Category:    "flow-control",
		Inputs:      []registry.Port{{ID: "input", Name: "Input", Description: "Message to hand to the called path", Required: true}},
		Outputs:     []registry.Port{{ID: "output", Name: "Output", Description: "The message the called path returned", Required: true}},
		ConfigSchema: registry.Schema{
			Properties: remotelink.AddProperties(map[string]registry.Property{
				"server": remotelink.ServerProperty(2),
				"link":   remotelink.LinkProperty(3),
				"timeout": {Type: "number", Default: defaultTimeout.Seconds(), Min: base.FloatPtr(1), Max: base.FloatPtr(maxTimeout.Seconds()), Label: "Timeout", Order: 4,
					Widget: registry.WidgetDuration, Unit: "s"},
			}, 5),
			Required: []string{"broker", "link"},
		},
		Help: "**Calls a path of nodes on another server like a function.** The message leaves the `remote link in` node there that has the same *Link*; a `remote link out` node in *return* mode at the end of the path sends it back, and it leaves this node. Both servers use the same MQTT broker.\n\n" +
			"**The server** is the one with this name or ID (`instance.name` in its configuration; the `instance` node has both). If several have the name, all of them run the path and the first answer counts. `msg.remote` of the answer says who gave it.\n\n" +
			"**Without an answer** within the timeout the call fails with an error that a `catch` node can handle. The other server can have done the work all the same: only the answer may be missing. So repeat a call only if doing it twice does no harm. A server that gets the call after the timeout does not run it, provided that the clocks of both servers are right.\n\n" +
			"`msg.req`, `msg.res` and properties that begin with `_` are not sent; the answer has them again, so an `http response` can follow.\n\n" +
			remotelink.SecurityHelp,
		Icon: "corner-down-right",
		Tags: []string{"flow-control", "link", "call", "mqtt", "server", "instance"},
	})
	if err != nil {
		panic(err)
	}
}
