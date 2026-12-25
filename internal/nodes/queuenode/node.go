// Package queuenode provides the queue node: it stores messages on disk and
// hands them on one after another, each until the flow has handled it.
//
// A message leaves the disk only when the node that has to do the work has
// completed it: the next one, or one the user chooses. If that fails or takes
// too long the message is sent again, with growing pauses, so that an outage
// of a network or a server delays messages instead of losing them. After a
// crash the last messages can come twice (internal/queue).
package queuenode

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/GrimbiXcode/Go-RED/internal/msgcodec"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

const (
	// keyToken marks a message on its way, so that the completion of a later
	// node can be assigned to it. keyInfo tells the flow about the entry.
	keyToken = "_queue"
	keyInfo  = "queue"

	maxPause = time.Minute
	page     = 64
	// maxGivenUp is how many messages wait in memory for the second output.
	maxGivenUp = 1000
	// tick is how often the status is refreshed and limits are checked.
	tick = time.Second
	// stopWait is how long a node that is replaced waits for messages under
	// way, which its successor would otherwise send again.
	stopWait = time.Second
)

// Why a message leaves by the second output (msg.queue.reason).
const (
	reasonAttempts = "attempts"
	reasonAge      = "age"
	reasonFull     = "full"
	reasonDamaged  = "damaged"
	reasonFault    = "message" // only of a buffer
)

var (
	errTimeout  = errors.New("no confirmation in time")
	errFull     = errors.New("full, the message was not taken")
	errNotReady = errors.New("queue: the node is not running")
)

// entry is a stored message.
type entry struct {
	registry.QueueEntry
	size     int64
	deadline time.Time // while under way
}

// Node is the queue node; the exported fields are its configuration.
type Node struct {
	Confirm     string // ConfirmNext or ConfirmNodes
	Nodes       []string
	Parallel    int
	Timeout     time.Duration
	Retry       time.Duration
	Attempts    int // 0: until it works
	MaxMessages int
	MaxBytes    int64
	MaxAge      time.Duration // 0: any
	Full        string        // FullReject or FullOldest

	// buffer says that this is the buffer of an output node (base.Buffer),
	// which the engine puts in front of it. It waits for that node however long
	// it takes, gives up what is the message's fault, and has no second output:
	// what it gives up has failed.
	buffer bool
	name   string // for errors

	rt      *registry.NodeRuntime
	queue   registry.Queue
	openErr error
	wake    chan struct{}

	// mu guards the rest. It is never held while something is given to the
	// queue, which may wait for the disk and then calls back.
	mu sync.Mutex
	// entries and bytes are what is on disk, coming what is on its way there.
	entries, coming         int
	entryBytes, comingBytes int64
	underWay                map[int64]*entry
	waiting                 []*entry // failed ones, by ID; all older than page
	page                    []*entry // read, not sent yet
	cursor                  int64    // last ID that was read
	givenUp                 []refused
	pauseUntil              time.Time
	pause                   time.Duration // the current one, 0 after a success
	lastErr                 error
	round                   int // counts the failures of a buffer
	ending                  bool
	told                    registry.Status
	toldAt                  time.Time
	leftOut                 map[string]bool
	readErr                 error
}

// refused is a message for the second output.
type refused struct {
	*entry
	reason string
	err    error
}

// Open implements registry.Opener.
func (n *Node) Open(rt *registry.NodeRuntime) error {
	n.rt, n.wake = rt, make(chan struct{}, 1)
	n.underWay, n.leftOut = map[int64]*entry{}, map[string]bool{}
	queue, err := rt.OpenQueue()
	if err == nil {
		n.entries, n.entryBytes, err = queue.Size()
	}
	if err != nil {
		n.openErr = fmt.Errorf("%s: %w", n.name, err)
		return n.openErr
	}
	n.queue = queue
	if n.Confirm == ConfirmNodes {
		rt.OnComplete(func(evt registry.NodeCompleteEvent) {
			if id, _, ok := n.token(evt.Msg); ok && slices.Contains(n.Nodes, evt.NodeID) {
				n.succeeded(id)
			}
		})
		rt.OnFailure(func(evt registry.NodeErrorEvent) {
			if id, attempt, ok := n.token(evt.Msg); ok {
				if n.keeps(attempt) {
					evt.Handle(registry.Kept)
				}
				n.failed(id, attempt, evt.Err, true)
			}
		})
	}
	register(n)
	return nil
}

// Close implements registry.Closeable.
func (n *Node) Close() error {
	unregister(n)
	return nil
}

// token reads which entry msg is and how often it had failed before.
func (n *Node) token(msg registry.Msg) (id int64, attempt int, ours bool) {
	s, _ := msg[keyToken].(string)
	parts := strings.Split(s, "/")
	if len(parts) != 3 || parts[0] != n.rt.NodeID {
		return 0, 0, false
	}
	id, err := strconv.ParseInt(parts[1], 10, 64)
	attempt, err2 := strconv.Atoi(parts[2])
	return id, attempt, err == nil && err2 == nil
}

func (n *Node) poke() {
	select {
	case n.wake <- struct{}{}:
	default:
	}
}

// Receive implements registry.InputNode: it is through when the disk has the
// message.
func (n *Node) Receive(ctx context.Context, msg registry.Msg, out registry.Output) error {
	if n.queue == nil {
		if n.openErr != nil {
			return n.openErr
		}
		return errNotReady
	}
	if reset, _ := msg["reset"].(bool); reset {
		done := registry.Defer(ctx)
		return n.queue.Clear(ctx, func(err error) {
			if err == nil {
				n.cleared()
			}
			done(err)
		})
	}
	skip := []string{keyToken}
	if n.buffer {
		skip = registry.TrackingKeys // whoever waits for the message is told that it is stored
	}
	data, left, err := msgcodec.Encode(msg, skip...)
	if err != nil {
		return fmt.Errorf("%s: %w", n.name, err)
	}
	n.warnLeftOut(left)
	size := int64(len(data))
	if size > n.MaxBytes {
		return fmt.Errorf("%s: the message is larger (%d bytes) than the %[1]s may get", n.name, size)
	}
	if err := n.makeRoom(size); err != nil {
		return fmt.Errorf("%s: %w", n.name, err)
	}
	done := registry.Defer(ctx)
	err = n.queue.Put(ctx, data, func(err error) {
		n.arrived(size, err)
		if err != nil {
			err = fmt.Errorf("%s: the message could not be stored: %w", n.name, err)
		}
		done(err)
	})
	if err != nil {
		n.arrived(size, err)
		return fmt.Errorf("%s: %w", n.name, err)
	}
	registry.AllowNext(ctx) // its place in the order is fixed
	return nil
}

// makeRoom counts a message that is about to be stored, after dropping older
// ones if that is needed and wanted.
func (n *Node) makeRoom(size int64) error {
	n.mu.Lock()
	defer n.mu.Unlock()
	for len(n.givenUp) < maxGivenUp && (n.entries+n.coming >= n.MaxMessages || n.entryBytes+n.comingBytes+size > n.MaxBytes) {
		if n.Full != FullOldest {
			return errFull
		}
		oldest := n.takeLocked()
		if oldest == nil {
			return errFull // all of them are under way
		}
		n.giveUpLocked(oldest, reasonFull, fmt.Errorf("the %s was full", n.name))
	}
	if len(n.givenUp) >= maxGivenUp { // the flow does not take them that fast
		return errFull
	}
	n.coming++
	n.comingBytes += size
	return nil
}

func (n *Node) arrived(size int64, err error) {
	n.mu.Lock()
	n.coming--
	n.comingBytes -= size
	if err == nil {
		n.entries++
		n.entryBytes += size
	}
	n.mu.Unlock()
	n.poke()
}

// cleared runs in the order in which messages are stored, so what is on its
// way comes after it. Reading starts over.
func (n *Node) cleared() {
	n.mu.Lock()
	n.entries, n.entryBytes, n.cursor = 0, 0, 0
	n.underWay, n.waiting, n.page, n.givenUp = map[int64]*entry{}, nil, nil, nil
	n.pauseUntil, n.pause, n.lastErr = time.Time{}, 0, nil
	n.mu.Unlock()
	n.poke()
}

func (n *Node) warnLeftOut(names []string) {
	for _, name := range names {
		n.mu.Lock()
		known := n.leftOut[name]
		n.leftOut[name] = true
		n.mu.Unlock()
		if !known {
			n.rt.Warn(fmt.Sprintf("%s: msg.%s cannot be stored and is left out", n.name, name))
		}
	}
}

// takeLocked removes the oldest message that is not under way from the lists
// and returns it, nil if there is none.
func (n *Node) takeLocked() *entry {
	if len(n.waiting) > 0 {
		e := n.waiting[0]
		n.waiting = n.waiting[1:]
		return e
	}
	if len(n.page) == 0 && n.entries > len(n.underWay) {
		read, err := n.queue.Next(n.cursor, page)
		if err != nil && n.readErr == nil {
			slog.Error("queued messages could not be read", "flow", n.rt.FlowID, "node", n.rt.NodeID, "err", err)
		}
		n.readErr = err
		for _, q := range read {
			n.page = append(n.page, &entry{QueueEntry: q, size: int64(len(q.Data))})
			n.cursor = q.ID
		}
	}
	if len(n.page) == 0 {
		return nil
	}
	e := n.page[0]
	n.page[0] = nil
	n.page = n.page[1:]
	return e
}

// putBackLocked returns a message that was taken.
func (n *Node) putBackLocked(e *entry) {
	i, _ := slices.BinarySearchFunc(n.waiting, e.ID, func(w *entry, id int64) int { return int(w.ID - id) })
	n.waiting = slices.Insert(n.waiting, i, e)
}

// giveUpLocked hands a message that was taken to the pump, which sends it to
// the second output.
func (n *Node) giveUpLocked(e *entry, reason string, err error) {
	n.entries--
	n.entryBytes -= e.size
	n.givenUp = append(n.givenUp, refused{e, reason, err})
	n.poke()
}

// succeeded ends a message, also one whose time was up already.
func (n *Node) succeeded(id int64) {
	n.mu.Lock()
	e := n.underWay[id]
	delete(n.underWay, id)
	if e == nil {
		if i := slices.IndexFunc(n.waiting, func(w *entry) bool { return w.ID == id }); i >= 0 {
			e = n.waiting[i]
			n.waiting = slices.Delete(n.waiting, i, i+1)
		}
	}
	if e != nil {
		n.entries--
		n.entryBytes -= e.size
		n.pauseUntil, n.pause, n.lastErr = time.Time{}, 0, nil
	}
	n.mu.Unlock()
	if e != nil {
		n.queue.Remove(id)
		n.poke()
	}
}

// keeps reports whether a message whose attempt fails is sent again or goes
// to the second output, rather than being lost.
func (n *Node) keeps(attempt int) bool {
	return n.Attempts == 0 || attempt+1 < n.Attempts || n.rt.Wired(1)
}

// failed puts a message back that did not get through. counts is false when
// it was not even sent.
func (n *Node) failed(id int64, attempt int, err error, counts bool) {
	n.mu.Lock()
	e := n.underWay[id]
	if e == nil || e.Attempts != attempt { // an earlier attempt, given up already
		n.mu.Unlock()
		return
	}
	delete(n.underWay, id)
	if n.ending { // it is still on disk
		n.mu.Unlock()
		return
	}
	fault := n.buffer && registry.IsPermanent(err)
	if fault { // the way is open, the next one can go
		n.pauseUntil, n.pause, n.lastErr = time.Time{}, 0, nil
		n.giveUpLocked(e, reasonFault, err)
		n.mu.Unlock()
		return
	}
	if counts || n.lastErr == nil {
		n.lastErr = err
	}
	if n.buffer && counts {
		n.round++
	}
	if now := time.Now(); now.After(n.pauseUntil) { // else it failed with another one
		if counts || n.pause == 0 {
			n.pause = max(min(2*n.pause, maxPause), n.Retry)
		}
		n.pauseUntil = now.Add(n.pause)
		if !counts { // the way is not closed for long
			n.pauseUntil = now.Add(n.Retry)
		}
	}
	attempts := attempt
	if counts {
		attempts++
		e.Attempts = attempts
	}
	if counts && n.Attempts > 0 && attempts >= n.Attempts {
		n.giveUpLocked(e, reasonAttempts, err)
	} else {
		n.putBackLocked(e)
	}
	n.mu.Unlock()
	if counts {
		n.queue.Failed(id, attempts)
	}
	n.poke()
}

// Start implements registry.Starter: it sends the messages.
func (n *Node) Start(ctx context.Context, out registry.Output) error {
	if n.queue == nil {
		return n.openErr
	}
	timer := time.NewTimer(0)
	defer timer.Stop()
	for {
		n.sendGivenUp(ctx, out)
		n.expire()
		for n.sendNext(ctx) {
		}
		n.showStatus()
		timer.Reset(n.nextLook())
		select {
		case <-ctx.Done():
			n.end()
			return nil
		case <-n.wake:
		case <-timer.C:
		}
	}
}

// end waits a moment for the messages under way. Those that are not
// confirmed stay on disk.
func (n *Node) end() {
	n.mu.Lock()
	n.ending = true
	n.mu.Unlock()
	deadline := time.After(stopWait)
	for {
		n.mu.Lock()
		left := len(n.underWay)
		n.mu.Unlock()
		if left == 0 {
			return
		}
		select {
		case <-n.wake:
		case <-time.After(10 * time.Millisecond):
		case <-deadline:
			return
		}
	}
}

func (n *Node) nextLook() time.Duration {
	n.mu.Lock()
	defer n.mu.Unlock()
	d := tick
	if left := time.Until(n.pauseUntil); left > 0 {
		d = min(d, left)
	}
	return d
}

// expire ends attempts that take too long and messages that are too old.
func (n *Node) expire() {
	now := time.Now()
	var late []*entry
	n.mu.Lock()
	for _, e := range n.underWay {
		if !e.deadline.IsZero() && now.After(e.deadline) {
			late = append(late, &entry{QueueEntry: registry.QueueEntry{ID: e.ID, Attempts: e.Attempts}})
		}
	}
	for n.MaxAge > 0 && len(n.givenUp) < page { // the rest in the next round
		e := n.takeLocked()
		if e == nil {
			break
		}
		if now.Sub(e.At) <= n.MaxAge {
			n.putBackLocked(e)
			break
		}
		n.giveUpLocked(e, reasonAge, fmt.Errorf("older than %s", n.MaxAge))
	}
	n.mu.Unlock()
	for _, e := range late {
		n.failed(e.ID, e.Attempts, errTimeout, true)
	}
}

// sendGivenUp sends messages to the second output. One that nobody takes
// there is lost.
func (n *Node) sendGivenUp(ctx context.Context, out registry.Output) {
	for {
		n.mu.Lock()
		if len(n.givenUp) == 0 || ctx.Err() != nil {
			n.mu.Unlock()
			return
		}
		r := n.givenUp[0]
		n.givenUp = n.givenUp[1:]
		n.mu.Unlock()

		if n.buffer {
			// The node has reported those it failed on.
			if r.reason != reasonAttempts && r.reason != reasonFault {
				n.rt.Error(fmt.Errorf("the message was given up: %w", r.err), decode(r.Data))
			}
		} else if n.rt.Wired(1) {
			msg := decode(r.Data)
			msg[keyInfo] = map[string]any{"at": float64(r.At.UnixMilli()), "attempts": float64(r.Attempts), "reason": r.reason, "error": r.err.Error()}
			if err := registry.SendWait(ctx, out, 1, msg); err != nil && ctx.Err() != nil {
				return // the flow stops; the message is still on disk
			}
		} else {
			n.rt.Lost(1)
		}
		n.queue.Remove(r.ID)
	}
}

// decode reads a message; one that is damaged is its data.
func decode(data []byte) registry.Msg {
	msg, err := msgcodec.Decode(data)
	if err != nil {
		return registry.Msg{"payload": data}
	}
	return msg
}

// sendNext sends the oldest message if its time has come, and reports
// whether to go on.
func (n *Node) sendNext(ctx context.Context) bool {
	n.mu.Lock()
	limit := n.Parallel
	if n.pause > 0 {
		limit = 1 // see whether it works again with one
	}
	if ctx.Err() != nil || len(n.underWay) >= limit || time.Now().Before(n.pauseUntil) {
		n.mu.Unlock()
		return false
	}
	e := n.takeLocked()
	if e == nil {
		n.mu.Unlock()
		return false
	}
	msg, err := msgcodec.Decode(e.Data)
	if err != nil {
		n.giveUpLocked(e, reasonDamaged, err)
		n.mu.Unlock()
		return true
	}
	if n.MaxAge > 0 && time.Since(e.At) > n.MaxAge {
		n.giveUpLocked(e, reasonAge, fmt.Errorf("older than %s", n.MaxAge))
		n.mu.Unlock()
		return true
	}
	n.underWay[e.ID] = e
	round := n.round
	e.deadline = time.Time{} // while there is no room for it in the flow
	n.mu.Unlock()

	id, attempt := e.ID, e.Attempts
	if !n.buffer {
		msg[keyToken] = n.rt.NodeID + "/" + strconv.FormatInt(id, 10) + "/" + strconv.Itoa(attempt)
	}
	// The time of a queue before the buffer says more.
	if _, known := msg[keyInfo].(map[string]any); !known || !n.buffer {
		msg[keyInfo] = map[string]any{"at": float64(e.At.UnixMilli()), "attempts": float64(attempt)}
	}
	onFailure := func(err error) registry.Handling {
		if n.Confirm == ConfirmNodes || !n.keeps(attempt) || n.buffer && registry.IsPermanent(err) {
			return registry.Unhandled
		}
		return registry.Kept
	}
	var void func() bool
	if n.buffer {
		// When one message has failed, those behind it must not overtake it.
		void = func() bool {
			n.mu.Lock()
			defer n.mu.Unlock()
			return n.round != round
		}
	}
	err = n.rt.SendTracked(ctx, 0, msg, registry.Tracking{Entry: &registry.Entry{ID: id, At: e.At}, OnFailure: onFailure, Void: void, Done: func(err error) {
		switch {
		case err != nil:
			n.failed(id, attempt, err, !errors.Is(err, registry.ErrVoid))
		case n.Confirm != ConfirmNodes:
			n.succeeded(id)
		}
	}})
	if err != nil {
		n.failed(id, attempt, err, false)
		return false
	}
	n.mu.Lock()
	if n.underWay[id] == e && n.Timeout > 0 {
		e.deadline = time.Now().Add(n.Timeout)
	}
	n.mu.Unlock()
	return true
}

// showStatus tells the editor how many messages wait, once a tick at most.
func (n *Node) showStatus() {
	n.mu.Lock()
	if time.Since(n.toldAt) < tick {
		n.mu.Unlock()
		return
	}
	total, err := n.entries+n.coming, n.lastErr
	full := total >= n.MaxMessages || n.entryBytes+n.comingBytes >= n.MaxBytes
	if n.readErr != nil {
		err = n.readErr
	}
	s := registry.Status{Fill: "green", Shape: "dot", Text: "empty"}
	if total > 0 {
		s = registry.Status{Fill: "blue", Shape: "dot", Text: fmt.Sprintf("%d waiting", total)}
	}
	if n.buffer && err == nil && total <= n.Parallel {
		s = registry.Status{} // nothing to say: the node's own status shows
	}
	if err != nil {
		text := []rune(err.Error())
		if len(text) > 80 {
			text = append(text[:79], '…')
		}
		s.Fill, s.Shape, s.Text = "yellow", "ring", s.Text+": "+string(text)
	}
	if full {
		s.Fill, s.Text = "red", "full, "+s.Text
	}
	changed := s != n.told
	n.told, n.toldAt = s, time.Now()
	n.mu.Unlock()
	if changed {
		n.rt.Status(s)
	}
}
