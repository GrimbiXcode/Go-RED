// Package retry provides the retry node: it hands a message on and, if the
// nodes behind it fail on it, sends it again after a growing pause.
//
// Every message is on its own: one that waits for its next attempt does not
// hold up the others. The node completes a message when it got through or was
// given up (registry.Defer), so a queue node before it, a strict order in its
// settings and the failed messages of the flow work as with any other node.
// The messages are in memory only; internal/nodes/queuenode is for those that
// must survive a restart.
package retry

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

const (
	keyToken = "_retry" // "<node>/<message>/<attempt>"
	keyInfo  = "retry"

	// maxHeld bounds the messages the node has in memory.
	maxHeld = 10000
	// stopWait is how long a stop waits for the messages under way.
	stopWait = 2 * time.Second
	tick     = 500 * time.Millisecond
)

var (
	errTimeout = errors.New("no confirmation in time")
	errStopped = errors.New("the flow was stopped before the next attempt")
	errFull    = fmt.Errorf("retry: more than %d messages wait for their next attempt", maxHeld)
	errEnding  = errors.New("retry: the flow is stopping")
)

// held is a message until it got through or was given up. Node.mu guards it.
type held struct {
	id      int64
	msg     registry.Msg // as it came
	done    func(error)
	attempt int // the current or last one, from 1
	// underWay is set from an attempt to its result; then timer ends the
	// wait for it, otherwise the pause.
	underWay bool
	timer    *time.Timer
	err      error
}

// Node is the retry node; the exported fields are its configuration.
type Node struct {
	Attempts int
	Pause    time.Duration
	MaxPause time.Duration
	Confirm  string // ConfirmNext or ConfirmNodes
	Nodes    []string
	Timeout  time.Duration

	rt *registry.NodeRuntime
	// jitter spreads a pause, so that messages that failed together do not
	// come back together. Replaced in tests.
	jitter func(time.Duration) time.Duration

	mu     sync.Mutex
	last   int64
	held   map[int64]*held
	ending bool
	told   registry.Status
}

// Open implements registry.Opener.
func (n *Node) Open(rt *registry.NodeRuntime) error {
	n.rt, n.held = rt, map[int64]*held{}
	if n.jitter == nil {
		n.jitter = func(d time.Duration) time.Duration { return time.Duration(float64(d) * (0.8 + 0.4*rand.Float64())) }
	}
	if n.Confirm == ConfirmNodes {
		rt.OnComplete(func(evt registry.NodeCompleteEvent) {
			if id, _, ok := n.token(evt.Msg); ok && slices.Contains(n.Nodes, evt.NodeID) {
				n.succeeded(id)
			}
		})
		rt.OnFailure(func(evt registry.NodeErrorEvent) {
			if id, attempt, ok := n.token(evt.Msg); ok && n.failed(id, attempt, evt.Err) {
				evt.Handle(registry.Quiet)
			}
		})
	}
	return nil
}

// token reads which message and attempt msg belongs to.
func (n *Node) token(msg registry.Msg) (id int64, attempt int, ours bool) {
	s, _ := msg[keyToken].(string)
	parts := strings.Split(s, "/")
	if len(parts) != 3 || parts[0] != n.rt.NodeID {
		return 0, 0, false
	}
	id, err := strconv.ParseInt(parts[1], 36, 64)
	attempt, err2 := strconv.Atoi(parts[2])
	return id, attempt, err == nil && err2 == nil
}

// Receive implements registry.InputNode.
func (n *Node) Receive(ctx context.Context, msg registry.Msg, _ registry.Output) error {
	if reset, _ := msg["reset"].(bool); reset {
		n.reset()
		return nil
	}
	if !n.rt.Wired(0) {
		return nil
	}
	n.mu.Lock()
	if n.ending || len(n.held) >= maxHeld {
		ending := n.ending
		n.mu.Unlock()
		if ending {
			return errEnding
		}
		return errFull
	}
	if n.last == 0 {
		// Not the numbers of the time before a deploy: a late confirmation
		// must not find another message.
		n.last = time.Now().UnixNano()
	}
	n.last++
	h := &held{id: n.last, msg: msg, done: registry.Defer(ctx)}
	n.held[h.id] = h
	out := n.nextLocked(h)
	n.mu.Unlock()
	n.send(h.id, 1, out)
	return nil
}

// nextLocked starts an attempt and returns the message to send.
func (n *Node) nextLocked(h *held) registry.Msg {
	h.attempt++
	h.underWay = true
	attempt := h.attempt
	h.timer = time.AfterFunc(n.Timeout, func() { n.failed(h.id, attempt, errTimeout) })
	out := registry.CloneMsg(h.msg)
	out[keyInfo] = map[string]any{"attempt": float64(attempt), "attempts": float64(n.Attempts)}
	if n.Confirm == ConfirmNodes {
		out[keyToken] = n.rt.NodeID + "/" + strconv.FormatInt(h.id, 36) + "/" + strconv.Itoa(attempt)
	}
	return out
}

// send hands an attempt on. The node reports a failure itself if it is the
// last, so nobody else has to (registry.Quiet).
func (n *Node) send(id int64, attempt int, msg registry.Msg) {
	err := n.rt.ForwardTracked(0, msg, registry.Tracking{OnFailure: registry.Quiet.Always(), Done: func(err error) {
		if err != nil {
			n.failed(id, attempt, err)
		} else if n.Confirm != ConfirmNodes {
			n.succeeded(id)
		}
	}})
	if err != nil {
		n.failed(id, attempt, err)
	}
}

// succeeded ends a message, also one whose time was up already.
func (n *Node) succeeded(id int64) {
	n.mu.Lock()
	h := n.held[id]
	if h != nil {
		n.dropLocked(h)
	}
	n.mu.Unlock()
	if h != nil {
		h.done(nil)
	}
}

func (n *Node) dropLocked(h *held) {
	h.timer.Stop()
	delete(n.held, h.id)
}

// failed ends an attempt and plans the next one or gives the message up. It
// reports whether the attempt was still open.
func (n *Node) failed(id int64, attempt int, err error) bool {
	n.mu.Lock()
	h := n.held[id]
	if h == nil || h.attempt != attempt || !h.underWay {
		n.mu.Unlock()
		return false
	}
	h.timer.Stop()
	h.underWay, h.err = false, err
	if n.ending || attempt >= n.Attempts {
		n.dropLocked(h)
		n.mu.Unlock()
		n.giveUp(h)
		return true
	}
	h.timer = time.AfterFunc(n.jitter(n.pause(attempt)), func() { n.again(id, attempt) })
	n.mu.Unlock()
	return true
}

// pause is how long to wait after a failed attempt.
func (n *Node) pause(attempt int) time.Duration {
	d := n.Pause
	for i := 1; i < attempt && d < n.MaxPause; i++ {
		d *= 2
	}
	return min(d, n.MaxPause)
}

func (n *Node) again(id int64, attempt int) {
	n.mu.Lock()
	h := n.held[id]
	if h == nil || h.underWay || h.attempt != attempt || n.ending {
		n.mu.Unlock()
		return
	}
	out := n.nextLocked(h)
	n.mu.Unlock()
	n.send(id, attempt+1, out)
}

// giveUp sends a message to the second output, or reports it as failed.
func (n *Node) giveUp(h *held) {
	n.mu.Lock()
	ending := n.ending
	n.mu.Unlock()
	if ending {
		if h.attempt < n.Attempts {
			h.done(fmt.Errorf("retry: %w; attempt %d of %d: %w", errStopped, h.attempt, n.Attempts, h.err))
			return
		}
	} else if n.rt.Wired(1) {
		h.msg[keyInfo] = map[string]any{"attempt": float64(h.attempt), "attempts": float64(n.Attempts), "error": h.err.Error()}
		n.rt.Send(1, h.msg)
		h.done(nil)
		return
	}
	h.done(fmt.Errorf("retry: gave up after %d attempts: %w", h.attempt, h.err))
}

// reset forgets every message.
func (n *Node) reset() {
	n.mu.Lock()
	var all []*held
	for _, h := range n.held {
		n.dropLocked(h)
		all = append(all, h)
	}
	n.mu.Unlock()
	for _, h := range all {
		h.done(nil)
	}
}

// Start implements registry.Starter: it shows the status, and ends the
// messages when the flow stops.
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

// end fails the messages that wait, so that the flow can keep them, and then
// those whose attempt has no result after a moment.
func (n *Node) end() {
	n.mu.Lock()
	n.ending = true
	n.mu.Unlock()
	deadline := time.Now().Add(stopWait)
	for {
		late := !time.Now().Before(deadline)
		var over []*held
		n.mu.Lock()
		for _, h := range n.held {
			if late && h.underWay {
				h.err = errTimeout
			}
			if late || !h.underWay {
				n.dropLocked(h)
				over = append(over, h)
			}
		}
		left := len(n.held)
		n.mu.Unlock()
		slices.SortFunc(over, func(a, b *held) int { return int(a.id - b.id) })
		for _, h := range over {
			n.giveUp(h)
		}
		if left == 0 {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func (n *Node) showStatus() {
	n.mu.Lock()
	waiting := 0
	var newest *held
	for _, h := range n.held {
		if h.err != nil {
			waiting++
			if newest == nil || h.id > newest.id {
				newest = h
			}
		}
	}
	status := registry.Status{}
	if waiting > 0 {
		reason := []rune(newest.err.Error())
		if len(reason) > 60 {
			reason = append(reason[:60], '…')
		}
		status = registry.Status{Fill: "yellow", Shape: "ring", Text: fmt.Sprintf("%d to repeat: %s", waiting, string(reason))}
	}
	same := status == n.told
	n.told = status
	n.mu.Unlock()
	if !same {
		n.rt.Status(status)
	}
}
