// Package circuitbreaker provides the node that keeps messages away from
// nodes that fail again and again.
//
// It hands messages on and learns whether the nodes behind managed them. After
// some failures in a row it is open: messages do not go there any more. After
// a pause one is let through as a trial, and if that works all are again.
package circuitbreaker

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/GrimbiXcode/Go-RED/internal/nodes/base"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

const (
	portThrough = iota
	portRefused
	portState
)

// Values of Node.Confirm.
const (
	ConfirmNext  = "next"
	ConfirmNodes = "nodes"
)

const (
	keyToken = "_breaker" // "<node>/<message>"
	keyInfo  = "breaker"
	maxHeld  = 10000
	stopWait = 2 * time.Second
	tick     = 500 * time.Millisecond
)

var (
	errTimeout = errors.New("no result in time")
	errStopped = errors.New("the flow was stopped before the result")
	errFull    = fmt.Errorf("circuit breaker: more than %d messages wait for their result", maxHeld)
)

// held is a message that was let through, until its result.
type held struct {
	msg   registry.Msg // a copy, for the second output; nil if nothing is there
	done  func(error)
	timer *time.Timer
	epoch int
}

// Node is a circuit breaker; the exported fields are its configuration.
type Node struct {
	Failures int
	Pause    time.Duration
	Confirm  string
	Nodes    []string
	Timeout  time.Duration

	rt  *registry.NodeRuntime
	now func() time.Time

	mu   sync.Mutex
	last int64
	held map[int64]*held
	// epoch counts the changes between open and closed: results of messages
	// from before do not count.
	epoch  int
	failed int // in a row
	open   bool
	until  time.Time // the end of the pause
	trial  bool      // one is under way
	reason error
	told   registry.Status
}

// Open implements registry.Opener.
func (n *Node) Open(rt *registry.NodeRuntime) error {
	n.rt, n.held, n.last = rt, map[int64]*held{}, time.Now().UnixNano()
	if n.Confirm == ConfirmNodes {
		rt.OnComplete(func(evt registry.NodeCompleteEvent) {
			if id, ok := n.token(evt.Msg); ok && slices.Contains(n.Nodes, evt.NodeID) {
				n.result(id, nil)
			}
		})
		rt.OnFailure(func(evt registry.NodeErrorEvent) {
			if id, ok := n.token(evt.Msg); ok && n.result(id, evt.Err) {
				evt.Handle(registry.Quiet)
			}
		})
	}
	return nil
}

func (n *Node) token(msg registry.Msg) (int64, bool) {
	s, _ := msg[keyToken].(string)
	node, text, _ := strings.Cut(s, "/")
	id, err := strconv.ParseInt(text, 36, 64)
	return id, err == nil && node == n.rt.NodeID
}

// Receive implements registry.InputNode.
func (n *Node) Receive(ctx context.Context, msg registry.Msg, _ registry.Output) error {
	if reset, _ := msg["reset"].(bool); reset {
		n.mu.Lock()
		tell := n.closeLocked()
		n.mu.Unlock()
		n.tell(tell)
		return nil
	}
	if !n.rt.Wired(portThrough) {
		return nil
	}
	n.mu.Lock()
	if n.open && (n.trial || n.now().Before(n.until)) {
		reason := n.reason
		n.mu.Unlock()
		return n.refuse(msg, fmt.Errorf("the target is spared after failures, the last: %w", reason))
	}
	if len(n.held) >= maxHeld {
		n.mu.Unlock()
		return errFull
	}
	n.trial = n.open
	n.last++
	id := n.last
	h := &held{done: registry.Defer(ctx), epoch: n.epoch}
	if n.rt.Wired(portRefused) {
		h.msg = registry.CloneMsg(msg)
	}
	h.timer = time.AfterFunc(n.Timeout, func() { n.result(id, errTimeout) })
	n.held[id] = h
	n.mu.Unlock()

	if n.Confirm == ConfirmNodes {
		msg[keyToken] = n.rt.NodeID + "/" + strconv.FormatInt(id, 36)
	}
	// This node reports the failure, so nobody else has to.
	err := n.rt.ForwardTracked(portThrough, msg, registry.Tracking{OnFailure: registry.Quiet.Always(), Done: func(err error) {
		if err != nil || n.Confirm != ConfirmNodes {
			n.result(id, err)
		}
	}})
	if err != nil {
		n.result(id, err)
	}
	return nil
}

// refuse sends a message to the second output, or returns why it did not get
// through.
func (n *Node) refuse(msg registry.Msg, err error) error {
	if !n.rt.Wired(portRefused) {
		return fmt.Errorf("circuit breaker: %w", err)
	}
	msg[keyInfo] = map[string]any{"error": err.Error()}
	n.rt.Send(portRefused, msg)
	return nil
}

// result takes what became of a message. It is false if that was known.
func (n *Node) result(id int64, err error) bool {
	n.mu.Lock()
	h := n.held[id]
	if h == nil {
		n.mu.Unlock()
		return false
	}
	h.timer.Stop()
	delete(n.held, id)
	var tell registry.Msg
	switch {
	case h.epoch != n.epoch || errors.Is(err, errStopped):
	case err == nil:
		n.failed = 0
		tell = n.closeLocked()
	default:
		n.failed++
		n.reason = err
		if n.open || n.failed >= n.Failures {
			tell = n.openLocked()
		}
	}
	n.mu.Unlock()
	n.tell(tell)
	if err != nil && h.msg != nil && !errors.Is(err, errStopped) {
		err = n.refuse(h.msg, err)
	} else if err != nil {
		err = fmt.Errorf("circuit breaker: %w", err)
	}
	h.done(err)
	return true
}

// openLocked starts a pause, and closeLocked ends the state. Both return the
// message for the third output, if something changed.
func (n *Node) openLocked() registry.Msg {
	was := n.open
	n.open, n.trial, n.until = true, false, n.now().Add(n.Pause)
	if was {
		return nil
	}
	n.epoch++
	return n.stateLocked("open", n.reason.Error())
}

func (n *Node) closeLocked() registry.Msg {
	n.failed = 0
	if !n.open {
		return nil
	}
	n.open, n.trial, n.reason = false, false, nil
	n.epoch++
	return n.stateLocked("closed", "")
}

func (n *Node) stateLocked(state, reason string) registry.Msg {
	info := map[string]any{"state": state}
	if reason != "" {
		info["error"] = reason
	}
	return registry.Msg{"topic": n.rt.NodeName, "payload": state, keyInfo: info}
}

func (n *Node) tell(msg registry.Msg) {
	if msg != nil {
		n.rt.Send(portState, msg)
		n.showStatus()
	}
}

// Start implements registry.Starter: it shows the status and ends the
// messages under way when the flow stops.
func (n *Node) Start(ctx context.Context, _ registry.Output) error {
	ticker := time.NewTicker(tick)
	defer ticker.Stop()
	for {
		n.showStatus()
		select {
		case <-ticker.C:
		case <-ctx.Done():
			n.end()
			return nil
		}
	}
}

func (n *Node) end() {
	deadline := time.Now().Add(stopWait)
	for {
		n.mu.Lock()
		var left []int64
		for id := range n.held {
			left = append(left, id)
		}
		n.mu.Unlock()
		if len(left) == 0 {
			return
		}
		if !time.Now().Before(deadline) {
			for _, id := range left {
				n.result(id, errStopped)
			}
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func (n *Node) showStatus() {
	n.mu.Lock()
	status := registry.Status{Fill: "green", Shape: "dot", Text: "closed"}
	switch left := n.until.Sub(n.now()); {
	case !n.open && n.failed > 0:
		status = registry.Status{Fill: "yellow", Shape: "dot", Text: fmt.Sprintf("closed, %d of %d failures", n.failed, n.Failures)}
	case n.trial:
		status = registry.Status{Fill: "yellow", Shape: "ring", Text: "open, trying"}
	case n.open && left > 0:
		status = registry.Status{Fill: "red", Shape: "ring", Text: "open for " + (left + time.Second - 1).Truncate(time.Second).String()}
	case n.open:
		status = registry.Status{Fill: "yellow", Shape: "ring", Text: "open, the next message is a trial"}
	}
	same := status == n.told
	n.told = status
	n.mu.Unlock()
	if !same {
		n.rt.Status(status)
	}
}

// SetConfig implements registry.Node.
func (n *Node) SetConfig(config map[string]any) error {
	c := base.Config(config)
	n.Failures = c.Int("failures", 5)
	n.Pause = time.Duration(c.Int64("pauseMs", 30000)) * time.Millisecond
	n.Confirm = c.String("confirm", ConfirmNext)
	n.Nodes = c.StringSlice("nodes")
	n.Timeout = time.Duration(c.Int64("timeoutMs", 60000)) * time.Millisecond
	switch {
	case n.Failures < 1:
		return fmt.Errorf("circuit breaker: at least one failure is needed")
	case n.Pause < 100*time.Millisecond:
		return fmt.Errorf("circuit breaker: the pause must be 100 ms at least")
	case n.Confirm != ConfirmNext && n.Confirm != ConfirmNodes:
		return fmt.Errorf("circuit breaker: unknown value %q for confirm", n.Confirm)
	case n.Confirm == ConfirmNodes && len(n.Nodes) == 0:
		return fmt.Errorf("circuit breaker: choose the node that does the work")
	case n.Timeout < time.Second:
		return fmt.Errorf("circuit breaker: the wait for the result must be a second at least")
	}
	return nil
}

func init() {
	err := registry.GetGlobalRegistry().RegisterFactory("circuit breaker", func() registry.Node { return &Node{now: time.Now} }, registry.NodeMetadata{
		ID:          "circuit breaker",
		Type:        "circuit breaker",
		Name:        "Circuit breaker",
		Description: "Spares a target that fails again and again",
		Category:    "flow-control",
		Icon:        "toggle-right",
		Tags:        []string{"flow", "error", "protect", "fallback"},
		Inputs:      []registry.Port{{ID: "input", Name: "Input", Description: "Any message; msg.reset = true closes it", Required: true}},
		Outputs: []registry.Port{
			{ID: "output", Name: "Through", Description: "To the nodes that do the work", Required: true},
			{ID: "refused", Name: "Not done", Description: "What failed or was held back; msg.breaker.error says why"},
			{ID: "state", Name: "State", Description: "\"open\" or \"closed\" when that changes"},
		},
		ConfigSchema: registry.Schema{Properties: map[string]registry.Property{
			"failures": {Type: "number", Default: 5.0, Min: base.FloatPtr(1), Label: "Open after failures", Order: 1, Widget: registry.WidgetNumber, Description: "In a row"},
			"pauseMs":  {Type: "number", Default: 30000.0, Min: base.FloatPtr(100), Label: "Pause", Order: 2, Widget: registry.WidgetDuration, Unit: "ms", Description: "Then one message is a trial"},
			"confirm": {Type: "string", Default: ConfirmNext, Label: "It worked when", Order: 3, Widget: registry.WidgetSelect, Options: []registry.Option{
				{Value: ConfirmNext, Label: "The next node has finished"},
				{Value: ConfirmNodes, Label: "A chosen node has finished"},
			}},
			"nodes": {Type: "array", Default: []any{}, Label: "Nodes that confirm", Order: 4, Widget: registry.WidgetNodeSelect, Multiple: true,
				VisibleWhen: &registry.Condition{Property: "confirm", Values: []string{ConfirmNodes}}, Description: "One of them is enough"},
			"timeoutMs": {Type: "number", Default: 60000.0, Min: base.FloatPtr(1000), Label: "Wait for the result", Order: 5, Widget: registry.WidgetDuration, Unit: "ms",
				Description: "Longer than the work can take. Then it has failed"},
		}},
		Help: "**Keeps messages away from something that does not work**, such as a server that is down. It does not get even more requests then, and the flow does not wait for each one.\n\n" +
			"- *Closed*: everything passes.\n- *Open*: after some failures in a row nothing passes. Messages go to the second output at once.\n- After the pause one message is a trial. If it works, the breaker closes; otherwise the pause starts again.\n\n" +
			"**What failed** goes to the second output as well, with `msg.breaker.error`. Use it for a replacement, such as another server or the last known value. If nothing is connected there, this node reports the error: a `catch` node gets it, or the flow keeps the message. A `queue` before it keeps the message and tries again.\n\n" +
			"**When has it worked?** When the next node has finished without an error. `http request` only fails on an answer such as 500 if *An answer other than 2xx is an error* is on. If there are other nodes in between, choose the node that does the work; the message must reach it with `msg._breaker`.\n\n" +
			"The third output tells of a change, for example for an alarm. `msg.reset = true` closes the breaker. After a deploy it is closed.\n\n" +
			"For `http request` nodes alone, the config node `http-client` has the same, for all of them together.",
	})
	if err != nil {
		panic(err)
	}
}
