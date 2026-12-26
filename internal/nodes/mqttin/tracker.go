package mqttin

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
	keyToken = "_mqtt" // "<node>/<message>"
	// stopWait is how long a stop waits for the messages under way.
	stopWait = 2 * time.Second
)

// tracker follows messages through the flow and acknowledges them when they
// are handled. One that failed is handled, too: the broker would send it
// again and again. Only what a stop interrupts goes back to the broker.
type tracker struct {
	source *Source
	rt     *registry.NodeRuntime

	mu       sync.Mutex
	last     int64
	open     map[int64]*tracked
	none     chan struct{} // closed when open is empty; set by end
	stopping bool
}

type tracked struct {
	receipt base.Receipt
	timer   *time.Timer
}

func newTracker(n *Source, rt *registry.NodeRuntime) *tracker {
	// Not the numbers of the time before a deploy: a late confirmation must
	// not find another message.
	t := &tracker{source: n, rt: rt, last: time.Now().UnixNano(), open: map[int64]*tracked{}}
	if n.Confirm == ConfirmNodes {
		rt.OnComplete(func(evt registry.NodeCompleteEvent) {
			if id, ok := t.token(evt.Msg); ok && slices.Contains(n.Nodes, evt.NodeID) {
				t.done(id, true)
			}
		})
		rt.OnFailure(func(evt registry.NodeErrorEvent) {
			if id, ok := t.token(evt.Msg); ok {
				t.interrupted(id)
			}
		})
	}
	return t
}

func (t *tracker) token(msg registry.Msg) (id int64, ours bool) {
	s, _ := msg[keyToken].(string)
	node, number, ok := strings.Cut(s, "/")
	if !ok || node != t.rt.NodeID {
		return 0, false
	}
	id, err := strconv.ParseInt(number, 36, 64)
	return id, err == nil
}

// send passes a message on; it waits while the flow is full.
func (t *tracker) send(ctx context.Context, inbox *base.Inbox, msg registry.Msg, r base.Receipt) {
	t.mu.Lock()
	t.last++
	id := t.last
	m := &tracked{receipt: r}
	t.open[id] = m
	if t.source.Confirm == ConfirmNodes {
		msg[keyToken] = t.rt.NodeID + "/" + strconv.FormatInt(id, 36)
		m.timer = time.AfterFunc(t.source.Timeout, func() {
			if t.interrupted(id) && !t.ending() {
				t.rt.Error(fmt.Errorf("%s: no chosen node has finished a message on %v within %s", t.source.Name, msg["topic"], t.source.Timeout), nil)
			}
		})
	}
	t.mu.Unlock()
	err := t.rt.SendTracked(ctx, 0, msg, registry.Tracking{Done: func(err error) {
		if err != nil {
			t.interrupted(id)
		} else if t.source.Confirm == ConfirmNext {
			t.done(id, true)
		}
	}})
	if err == nil {
		return
	}
	if m := t.take(id); m != nil {
		switch {
		case ctx.Err() != nil:
			inbox.Return(m.receipt)
			return
		case !errors.Is(err, registry.ErrNotWired):
			t.rt.Lost(1) // the flow is set to lose messages
		}
		m.receipt.Ack()
	}
}

func (t *tracker) take(id int64) *tracked {
	t.mu.Lock()
	defer t.mu.Unlock()
	m := t.open[id]
	if m == nil {
		return nil
	}
	if m.timer != nil {
		m.timer.Stop()
	}
	delete(t.open, id)
	if t.none != nil && len(t.open) == 0 {
		close(t.none)
		t.none = nil
	}
	return m
}

// done ends a message and reports whether it was still open.
func (t *tracker) done(id int64, handled bool) bool {
	m := t.take(id)
	if m == nil {
		return false
	}
	if handled {
		m.receipt.Ack()
	} else {
		m.receipt.Return()
	}
	return true
}

// interrupted ends a message that a node failed on or that took too long,
// and reports whether it was still open. While the flow stops, that is
// because of the stop.
func (t *tracker) interrupted(id int64) bool { return t.done(id, !t.ending()) }

func (t *tracker) ending() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.stopping
}

// end waits a moment for the messages under way and gives back the others.
func (t *tracker) end() {
	t.mu.Lock()
	t.stopping = true
	if len(t.open) == 0 {
		t.mu.Unlock()
		return
	}
	none := make(chan struct{})
	t.none = none
	t.mu.Unlock()
	select {
	case <-none:
	case <-time.After(stopWait):
	}
	t.mu.Lock()
	var left []int64
	for id := range t.open {
		left = append(left, id)
	}
	t.mu.Unlock()
	slices.Sort(left)
	for _, id := range left {
		t.done(id, false)
	}
}
