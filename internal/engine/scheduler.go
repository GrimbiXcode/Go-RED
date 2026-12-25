package engine

import (
	"context"
	"fmt"
	"sync"
	"time"

	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

// The scheduler decides which message a deployed flow handles next. It
// promises two things:
//
//   - Order. The messages of a node wait in a lane, first in, first out, and
//     the next one starts when the current one is through, or earlier when
//     the node says that the rest needs no order (registry.AllowNext). So a
//     chain of nodes keeps the order of its source. Node.Processing changes
//     this per node.
//   - No silent loss. Messages from outside (registry.SendWait) wait at the
//     source while limit messages are queued. Messages sent inside the flow
//     never wait, because a node waiting for room it has to make itself
//     would wait forever; they may exceed the limit up to hardLimit, beyond
//     which they are lost and counted (flowRuntime.lose).
//
// One mutex per flow guards the queues. It is held for a few operations per
// message and never while node code runs.
type scheduler struct {
	limit, hardLimit, slots int
	// refuse makes messages from outside fail instead of wait
	// (OverflowDrop).
	refuse bool
	// turnTimeout is how long ProcessingOrdered waits for a message that
	// the node completes later (registry.Defer).
	turnTimeout time.Duration

	mu sync.Mutex
	// ready holds what can start now: one entry per lane with a message
	// whose turn it is, and the messages of nodes without lanes.
	ready fifo[task]
	// queued counts messages that did not start yet, reserved the room given
	// to sources that are about to send.
	queued, reserved int
	waiting          fifo[*waiter]
	// running counts the workers, slots at most.
	running int
	stopped bool

	// workers is done when no node code of the flow runs.
	workers sync.WaitGroup
	run     func(delivery, *turn) (held bool)
}

// hardLimitFactor is how far messages sent inside a flow may exceed the
// limit that makes sources wait: enough for a message that is split into
// many, but a bound for a loop that multiplies messages.
const hardLimitFactor = 100

// task is one entry of the ready queue: the next message of a lane, or a
// message without one.
type task struct {
	lane *lane
	delivery
}

// lane is a queue of messages that are handled one after another.
type lane struct {
	inst  *nodeInstance
	topic string // with ProcessingTopic
	queue fifo[letter]
	busy  bool // a message has its turn, or the lane is in the ready queue
}

// letter is a waiting message and whom to tell what became of it (nil:
// nobody).
type letter struct {
	msg     registry.Msg
	receipt *receipt
}

// turn is a message's right to be the only one of its lane.
type turn struct {
	lane  *lane
	over  bool
	timer *time.Timer
}

// waiter is a source waiting for room. granted is closed when it got some.
type waiter struct {
	granted chan struct{}
	gone    bool // gave up; skip it
	has     bool
}

func newScheduler(limit, slots int, refuse bool, turnTimeout time.Duration, run func(delivery, *turn) bool) *scheduler {
	limit = max(limit, 1)
	return &scheduler{limit: limit, hardLimit: limit * hardLimitFactor, slots: slots, refuse: refuse, turnTimeout: turnTimeout, run: run}
}

// reserve gets room for one message from outside, waiting for it if the flow
// is full. The caller pushes the message with reserved set.
func (s *scheduler) reserve(ctx, flowCtx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	s.mu.Lock()
	switch {
	case s.stopped:
		s.mu.Unlock()
		return context.Canceled
	case s.queued+s.reserved < s.limit && s.waiting.len() == 0:
		s.reserved++
		s.mu.Unlock()
		return nil
	case s.refuse:
		s.mu.Unlock()
		return registry.ErrFlowFull
	}
	w := &waiter{granted: make(chan struct{})}
	s.waiting.push(w)
	s.mu.Unlock()

	var err error
	select {
	case <-w.granted:
		return nil
	case <-ctx.Done():
		err = ctx.Err()
	case <-flowCtx.Done():
		err = flowCtx.Err()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	w.gone = true
	if w.has { // granted at the same moment: pass it on
		s.reserved--
		s.grantLocked()
	}
	return err
}

// grantLocked gives free room to the sources that wait longest.
func (s *scheduler) grantLocked() {
	for s.waiting.len() > 0 && s.queued+s.reserved < s.limit {
		w := s.waiting.pop()
		if w.gone {
			continue
		}
		w.has = true
		s.reserved++
		close(w.granted)
	}
}

// push queues a message. reserved is true for the first message pushed
// after reserve. It reports false when the flow stopped or, with full set,
// when the hard limit is reached.
func (s *scheduler) push(d delivery, reserved bool) (ok, full bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if reserved {
		s.reserved--
	}
	if s.stopped {
		return false, false
	}
	if s.queued >= s.hardLimit {
		return false, true
	}
	s.pushLocked(d)
	return true, false
}

// pushWithin is push for a message whose sender is told when there is no
// room: it respects the limit for messages from outside, without waiting.
func (s *scheduler) pushWithin(d delivery) (ok, full bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.stopped {
		return false, false
	}
	if s.queued+s.reserved >= s.limit {
		return false, true
	}
	s.pushLocked(d)
	return true, false
}

func (s *scheduler) pushLocked(d delivery) {
	for d.target.next != nil {
		d.target = d.target.next // replaced by a deploy of modified nodes
	}
	s.queued++
	d.target.queued++
	if d.target.held {
		d.target.backlog = append(d.target.backlog, letter{d.msg, d.receipt})
		return
	}
	l := d.target.laneFor(d.msg)
	if l == nil {
		s.readyLocked(task{delivery: d})
		return
	}
	l.queue.push(letter{d.msg, d.receipt})
	if !l.busy {
		l.busy = true
		s.readyLocked(task{lane: l})
	}
}

// readyLocked queues a task and starts a worker for it if a slot is free.
// Workers look for the next task before they end, so a task that finds no
// free slot is taken by one of them.
func (s *scheduler) readyLocked(t task) {
	s.ready.push(t)
	if s.running < s.slots {
		s.running++
		s.workers.Add(1)
		go s.work()
	}
}

// work runs tasks until none is ready.
func (s *scheduler) work() {
	defer s.workers.Done()
	var done *turn
	for {
		s.mu.Lock()
		if done != nil && !done.over {
			// Hand the lane on; this worker takes a task itself.
			if s.endTurnLocked(done) {
				s.ready.push(task{lane: done.lane})
			}
		}
		if s.stopped || s.ready.len() == 0 {
			s.running--
			s.mu.Unlock()
			return
		}
		t := s.ready.pop()
		d, current := t.delivery, (*turn)(nil)
		if t.lane != nil {
			next := t.lane.queue.pop()
			d = delivery{target: t.lane.inst, msg: next.msg, receipt: next.receipt}
			current = &turn{lane: t.lane}
		}
		s.queued--
		d.target.queued--
		d.entered = d.target.enter()
		s.grantLocked()
		s.mu.Unlock()

		done = current
		if s.run(d, current) {
			done = nil // ends with the message's completion
			s.limitTurn(current)
		}
	}
}

// endTurnLocked ends a turn and reports whether the lane has another
// message, which the caller makes ready.
func (s *scheduler) endTurnLocked(t *turn) bool {
	t.over = true
	if t.timer != nil {
		t.timer.Stop()
	}
	if s.stopped {
		return false
	}
	l := t.lane
	if l.queue.len() > 0 {
		return true
	}
	l.busy = false
	if l.inst.topics != nil {
		delete(l.inst.topics, l.topic) // topics come and go
	}
	return false
}

// endTurn lets the next message of the lane start. Calls after the first
// have no effect.
func (s *scheduler) endTurn(t *turn) {
	if t == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if !t.over && s.endTurnLocked(t) {
		s.readyLocked(task{lane: t.lane})
	}
}

// limitTurn ends a turn that waits for a deferred completion after
// turnTimeout: a node may never report one.
func (s *scheduler) limitTurn(t *turn) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !t.over && !s.stopped {
		t.timer = time.AfterFunc(s.turnTimeout, func() { s.endTurn(t) })
	}
}

// stop refuses further messages and discards the queued ones. Afterwards no
// new worker starts, so workers can be waited for.
func (s *scheduler) stop() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.stopped = true
	for s.ready.len() > 0 { // discard finds the rest in the lanes
		if t := s.ready.pop(); t.lane == nil {
			t.target.backlog = append(t.target.backlog, letter{t.msg, t.receipt})
		}
	}
	s.ready, s.waiting = fifo[task]{}, fifo[*waiter]{}
}

// full reports whether a message from outside has to wait.
func (s *scheduler) full() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.queued+s.reserved >= s.limit
}

// discard removes the messages waiting for inst and returns them. Later ones
// are refused by the instance itself (enter).
func (s *scheduler) discard(inst *nodeInstance) []letter {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := inst.queued
	if n == 0 {
		return nil
	}
	gone := append(inst.backlog, s.drainLocked(inst)...)
	inst.backlog = nil
	inst.queued = 0
	s.queued -= n
	s.grantLocked()
	return gone
}

// drainLocked takes the messages waiting for inst out of its lanes and the
// ready queue, in order. They still count as queued.
func (s *scheduler) drainLocked(inst *nodeInstance) []letter {
	var out []letter
	var keep fifo[task]
	for s.ready.len() > 0 {
		t := s.ready.pop()
		switch {
		case t.lane == nil && t.target == inst:
			out = append(out, letter{t.msg, t.receipt})
		case t.lane != nil && t.lane.inst == inst:
			t.lane.busy = false
		default:
			keep.push(t)
		}
	}
	s.ready = keep
	// Lanes whose message is running stay busy until it is through.
	for inst.lane.queue.len() > 0 {
		out = append(out, inst.lane.queue.pop())
	}
	for topic, l := range inst.topics {
		for l.queue.len() > 0 {
			out = append(out, l.queue.pop())
		}
		if !l.busy {
			delete(inst.topics, topic)
		}
	}
	return out
}

// hold keeps the messages for inst, those waiting and those still to come,
// until release or replace: a deploy is about to replace or start it.
func (s *scheduler) hold(inst *nodeInstance) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !inst.held {
		inst.held = true
		inst.backlog = s.drainLocked(inst)
	}
}

// replace hands what inst holds, and every later message for it, to next,
// which holds it until release.
func (s *scheduler) replace(inst, next *nodeInstance) {
	s.mu.Lock()
	defer s.mu.Unlock()
	next.held = true
	next.backlog = append(next.backlog, inst.backlog...)
	next.queued += len(inst.backlog)
	inst.queued -= len(inst.backlog)
	inst.backlog, inst.held, inst.next = nil, false, next
}

// release lets inst handle what it holds.
func (s *scheduler) release(inst *nodeInstance) {
	s.mu.Lock()
	defer s.mu.Unlock()
	backlog := inst.backlog
	inst.backlog, inst.held = nil, false
	inst.queued -= len(backlog)
	s.queued -= len(backlog)
	if s.stopped {
		return
	}
	for _, l := range backlog {
		s.pushLocked(delivery{target: inst, msg: l.msg, receipt: l.receipt})
	}
}

// giveBack returns a message that a worker had taken when its node was
// replaced. It reports false when nobody takes the node's place.
func (s *scheduler) giveBack(d delivery) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	inst := d.target
	for inst.next != nil {
		inst = inst.next
	}
	if s.stopped || inst == d.target && !inst.held {
		return false
	}
	if !inst.held {
		s.pushLocked(delivery{target: inst, msg: d.msg, receipt: d.receipt})
		return true
	}
	inst.backlog = append([]letter{{d.msg, d.receipt}}, inst.backlog...) // it was first
	inst.queued++
	s.queued++
	return true
}

// length is how many messages wait in the flow.
func (s *scheduler) length() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.queued
}

// laneFor returns the lane msg waits in, nil when it needs none. The
// scheduler's lock is held.
func (inst *nodeInstance) laneFor(msg registry.Msg) *lane {
	switch inst.processing {
	case ProcessingParallel:
		return nil
	case ProcessingTopic:
		topic := ""
		switch v := msg["topic"].(type) {
		case nil:
		case string:
			topic = v
		default:
			topic = fmt.Sprint(v)
		}
		l := inst.topics[topic]
		if l == nil {
			l = &lane{inst: inst, topic: topic}
			if inst.topics == nil {
				inst.topics = map[string]*lane{}
			}
			inst.topics[topic] = l
		}
		return l
	default:
		return &inst.lane
	}
}

// fifo is a queue that reuses its memory.
type fifo[T any] struct {
	items []T
	head  int
}

func (q *fifo[T]) len() int { return len(q.items) - q.head }

func (q *fifo[T]) push(v T) {
	if q.head > 0 && len(q.items) == cap(q.items) && q.head >= len(q.items)/2 {
		n := copy(q.items, q.items[q.head:])
		clear(q.items[n:])
		q.items, q.head = q.items[:n], 0
	}
	q.items = append(q.items, v)
}

func (q *fifo[T]) pop() T {
	var zero T
	v := q.items[q.head]
	q.items[q.head] = zero
	q.head++
	if q.head == len(q.items) {
		q.head = 0
		if cap(q.items) > 1024 {
			q.items = nil // give a burst's memory back
		} else {
			q.items = q.items[:0]
		}
	}
	return v
}
