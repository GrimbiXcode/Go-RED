package engine

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/GrimbiXcode/Go-RED/internal/msgcodec"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

// Failed messages.
//
// A flow with FlowConfig.KeepFailed stores the messages its nodes failed on,
// as they arrived there, until somebody sends them again or deletes them.
// They are in the server's queue file (internal/queue), one queue per flow,
// and stay when the flow is changed, stopped or no longer keeps new ones.
//
// Failures come from everywhere, also from the goroutine that writes the
// queue file, so they are only noted (failedStore.pending); the engine's
// failedLoop does the rest.

var (
	// ErrNoFailedMessage means that the flow has no failed message with that
	// ID (any more).
	ErrNoFailedMessage = errors.New("there is no such failed message")
	// ErrFailedUnderWay means that the message is being sent again.
	ErrFailedUnderWay = errors.New("the message is being sent again already")
)

// Limits of the failed messages of one flow. Beyond them the oldest go.
// Variables for tests.
var (
	maxFailed            = 1000
	maxFailedBytes int64 = 32 << 20
	maxFailedSize        = 8 << 20 // of one message
)

const (
	// maxFailedPending bounds the messages in memory on their way to the disk.
	maxFailedPending = 1000
	// failedInterval is how often a changed number of messages is published.
	failedInterval = 500 * time.Millisecond
	// failedPreview is how much of msg.payload a list shows, in characters.
	failedPreview = 200
	failedPage    = 100
)

// FailedMessage is a stored message. Msg is only set by
// FlowEngine.FailedMessage.
type FailedMessage struct {
	ID   int64
	At   time.Time
	Node string // full ID
	Type string
	Name string
	// Error is what the node said.
	Error   string
	Topic   string
	Preview string // of msg.payload
	// Resent is how often it was sent again, and failed again.
	Resent int
	// LeftOut names the properties that could not be stored.
	LeftOut []string
	// UnderWay is set while it is being sent again.
	UnderWay bool
	Msg      registry.Msg
}

// FailedEvent tells how many failed messages a flow has now.
type FailedEvent struct {
	FlowID string
	Total  int
}

// EventFlowID implements Event.
func (e FailedEvent) EventFlowID() string { return e.FlowID }

// failedRecord is a failed message on disk.
type failedRecord struct {
	Node    string          `json:"node"`
	Type    string          `json:"type,omitempty"`
	Name    string          `json:"name,omitempty"`
	Error   string          `json:"error"`
	Topic   string          `json:"topic,omitempty"`
	Preview string          `json:"preview,omitempty"`
	Resent  int             `json:"resent,omitempty"`
	LeftOut []string        `json:"leftOut,omitempty"`
	Msg     json.RawMessage `json:"msg"`
}

// failedOp is something the loop has to do for a flow: store a record,
// remove an entry that was sent again, or both.
type failedOp struct {
	flow   string
	record *failedRecord
	msg    registry.Msg // still to be encoded into record
	remove int64
	seq    int64 // the place in the order of failedStore.add
}

// failedStore is the engine's side of the failed messages.
type failedStore struct {
	wake chan struct{}
	stop chan struct{} // closed when the flows have stopped

	mu      sync.Mutex
	seq     int64
	pending []failedOp
	waiting int // records in pending
	missed  int // records there was no room for, since the last log line
	flows   map[string]*failedFlow
}

// failedFlow is what is known of the messages of one flow.
type failedFlow struct {
	queue registry.Queue
	// mu is held while messages are stored or deleted, so that none comes
	// back that was deleted.
	mu sync.Mutex
	// clearedAt is the place in the order at which all were deleted.
	clearedAt int64
	// entries and bytes grow with every message and are only corrected when
	// they reach the limit.
	entries int
	bytes   int64
	// settled are the messages that got through since the last look at the
	// disk; the loop alone uses it.
	settled []int64
	// underWay holds the messages that are being sent again, and those that
	// got through until the disk knows. failedStore.mu guards it.
	underWay map[int64]resendState
}

type resendState int

const (
	resending resendState = iota
	// resendDeleted: deleted meanwhile, so it does not matter how it ends.
	resendDeleted
	// resendFailed: it failed again and is being stored as a new entry.
	resendFailed
)

func newFailedStore() *failedStore {
	return &failedStore{wake: make(chan struct{}, 1), stop: make(chan struct{}), flows: map[string]*failedFlow{}}
}

// failedQueueID is the name of a flow's queue. No node has it: the ID of a
// node is not empty and has no slash at the start.
func failedQueueID(flowID string) string { return nodeContextID(flowID, "/failed") }

// keepFailed stores a failed message if the flow says so and nobody takes
// care of it. msg must not be changed any more.
func (fr *flowRuntime) keepFailed(inst *nodeInstance, msg registry.Msg, err error, handling registry.Handling) {
	if fr.keep == KeepFailedOff || msg == nil || handling >= registry.Kept || handling == registry.Caught && fr.keep != KeepFailedAll {
		return
	}
	fr.engine.failed.add(failedOp{
		flow:   fr.id,
		record: &failedRecord{Node: inst.shown, Type: inst.typ, Name: inst.name, Error: err.Error()},
		msg:    msg,
	})
}

func (s *failedStore) add(op failedOp) {
	s.mu.Lock()
	// What was sent again is still on disk, its result must not get lost.
	if op.record != nil && op.remove == 0 {
		if s.waiting >= maxFailedPending {
			s.missed++
			s.mu.Unlock()
			return
		}
		s.waiting++
	}
	s.seq++
	op.seq = s.seq
	s.pending = append(s.pending, op)
	s.mu.Unlock()
	s.poke()
}

func (s *failedStore) poke() {
	select {
	case s.wake <- struct{}{}:
	default:
	}
}

func (s *failedStore) take() []failedOp {
	s.mu.Lock()
	defer s.mu.Unlock()
	ops := s.pending
	s.pending, s.waiting = nil, 0
	if s.missed > 0 {
		slog.Warn("failed messages were not kept: too many at a time", "messages", s.missed)
		s.missed = 0
	}
	return ops
}

// failedLoop stores what failed, until the engine has stopped the flows.
func (e *FlowEngine) failedLoop() {
	defer e.wg.Done()
	s := e.failed
	changed := map[string]bool{}
	var tell <-chan time.Time
	for stopped := false; !stopped; {
		select {
		case <-s.wake:
		case <-tell:
			for flowID := range changed {
				e.publishFailed(flowID)
			}
			clear(changed)
			tell = nil
		case <-s.stop:
			stopped = true
		}
		for _, op := range s.take() {
			e.doFailed(op)
			changed[op.flow] = true
		}
		if tell == nil && len(changed) > 0 {
			tell = time.After(failedInterval)
		}
	}
	// What is stored now may want an older entry removed.
	for flowID := range changed {
		if f, err := e.failedOf(flowID); err == nil {
			_ = f.queue.Sync()
		}
	}
	for _, op := range s.take() {
		e.doFailed(op)
	}
}

func (e *FlowEngine) doFailed(op failedOp) {
	f, err := e.failedOf(op.flow)
	if err != nil {
		if op.record != nil && !errors.Is(err, ErrFlowNotFound) {
			slog.Error("a failed message could not be kept", "flow", op.flow, "node", op.record.Node, "err", err)
		}
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if op.record == nil {
		if op.remove != 0 {
			f.queue.Remove(op.remove)
			f.settled = append(f.settled, op.remove)
		}
		return
	}
	if op.seq <= f.clearedAt || !e.failed.wanted(f, op.remove) {
		e.failed.settle(f, op.remove)
		return
	}
	stored := func(err error) {
		if err != nil {
			slog.Error("a failed message could not be kept", "flow", op.flow, "node", op.record.Node, "err", err)
			e.failed.settle(f, op.remove) // the old one stays
		} else if op.remove != 0 {
			e.failed.add(failedOp{flow: op.flow, remove: op.remove})
		}
	}
	if err := f.store(op, stored); err != nil {
		stored(err)
	}
}

// store writes a record, after making room for it. stored is called unless it
// returns an error.
func (f *failedFlow) store(op failedOp, stored func(error)) error {
	r := op.record
	if op.msg != nil {
		data, left, err := msgcodec.Encode(op.msg)
		if err != nil {
			return err
		}
		r.Msg, r.LeftOut = data, left
		r.Topic, _ = op.msg["topic"].(string)
		r.Topic, r.Preview = shorten(r.Topic), preview(op.msg["payload"])
	}
	data, err := json.Marshal(r)
	if err != nil {
		return err
	}
	if len(data) > maxFailedSize {
		return fmt.Errorf("it is too large (%d bytes)", len(data))
	}
	f.entries++
	f.bytes += int64(len(data))
	if f.entries > maxFailed || f.bytes > maxFailedBytes {
		if err := f.makeRoom(int64(len(data))); err != nil {
			return err
		}
	}
	return f.queue.Put(context.Background(), data, stored)
}

// makeRoom counts what is there and removes the oldest messages if that is
// too much, a few more than needed so that not every message has to do it.
func (f *failedFlow) makeRoom(size int64) error {
	err := f.queue.Sync()
	if err != nil {
		return err
	}
	if f.entries, f.bytes, err = f.queue.Size(); err != nil {
		return err
	}
	f.entries++
	f.bytes += size
	if f.entries <= maxFailed && f.bytes <= maxFailedBytes {
		return nil
	}
	after, removed := int64(0), 0
	for f.entries > maxFailed-maxFailed/20 || f.bytes > maxFailedBytes-maxFailedBytes/20 {
		oldest, err := f.queue.Next(after, failedPage)
		if err != nil {
			return err
		}
		if len(oldest) == 0 {
			break
		}
		for _, e := range oldest {
			if f.entries <= maxFailed-maxFailed/20 && f.bytes <= maxFailedBytes-maxFailedBytes/20 {
				break
			}
			f.queue.Remove(e.ID)
			after = e.ID
			removed++
			f.entries--
			f.bytes -= int64(len(e.Data))
		}
	}
	slog.Warn("a flow has too many failed messages, the oldest were deleted", "messages", removed)
	return nil
}

func shorten(s string) string {
	if r := []rune(s); len(r) > failedPreview {
		return string(r[:failedPreview]) + "…"
	}
	return s
}

func preview(v any) string {
	switch v := v.(type) {
	case nil:
		return ""
	case string:
		return shorten(v[:min(len(v), 4*failedPreview+4)])
	case []byte:
		return fmt.Sprintf("%d bytes", len(v))
	}
	data, err := json.Marshal(v)
	if err != nil {
		return fmt.Sprintf("%T", v)
	}
	return shorten(string(data[:min(len(data), 4*failedPreview+4)]))
}

// settle ends the resending of messages: they stay, or the disk knows that
// they are gone.
func (s *failedStore) settle(f *failedFlow, ids ...int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, id := range ids {
		delete(f.underWay, id)
	}
}

// wanted reports whether the message with the given ID, which failed again,
// is still to be kept, and notes that it gets a new entry. 0 is a message that
// failed for the first time.
func (s *failedStore) wanted(f *failedFlow, id int64) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if id == 0 {
		return true
	}
	if f.underWay[id] == resendDeleted {
		return false
	}
	f.underWay[id] = resendFailed
	return true
}

// failedOf opens the failed messages of a flow.
func (e *FlowEngine) failedOf(flowID string) (*failedFlow, error) {
	if e.config.Queues == nil {
		return nil, registry.ErrNoQueues
	}
	e.mu.RLock() // so that the flow is not deleted meanwhile
	defer e.mu.RUnlock()
	if _, ok := e.flows[flowID]; !ok || flowID == SharedFlowID {
		return nil, fmt.Errorf("%w: %s", ErrFlowNotFound, flowID)
	}
	e.failed.mu.Lock()
	f := e.failed.flows[flowID]
	e.failed.mu.Unlock()
	if f != nil {
		return f, nil
	}
	queue, err := e.config.Queues.OpenQueue(failedQueueID(flowID))
	if err != nil {
		return nil, err
	}
	f = &failedFlow{queue: queue, underWay: map[int64]resendState{}}
	if f.entries, f.bytes, err = queue.Size(); err != nil {
		return nil, err
	}
	e.failed.mu.Lock()
	defer e.failed.mu.Unlock()
	if known := e.failed.flows[flowID]; known != nil { // somebody was faster
		return known, nil
	}
	e.failed.flows[flowID] = f
	return f, nil
}

// forgetFailed lets go of the messages of a deleted flow. Called with e.mu
// held.
func (e *FlowEngine) forgetFailed(flowID string) {
	e.failed.mu.Lock()
	defer e.failed.mu.Unlock()
	delete(e.failed.flows, flowID)
}

// publishFailed runs on the loop.
func (e *FlowEngine) publishFailed(flowID string) {
	total, err := e.countFailed(flowID)
	if err != nil {
		return
	}
	if f, err := e.failedOf(flowID); err == nil {
		e.failed.settle(f, f.settled...)
		f.settled = nil
	}
	e.events.publish(FailedEvent{FlowID: flowID, Total: total})
}

func (e *FlowEngine) countFailed(flowID string) (int, error) {
	f, err := e.failedOf(flowID)
	if err != nil {
		return 0, err
	}
	if err := f.queue.Sync(); err != nil {
		return 0, err
	}
	n, _, err := f.queue.Size()
	return n, err
}

// CountFailed returns how many failed messages a flow has.
func (e *FlowEngine) CountFailed(flowID string) int {
	n, err := e.countFailed(flowID)
	if err != nil && !errors.Is(err, registry.ErrNoQueues) && !errors.Is(err, ErrFlowNotFound) {
		slog.Error("failed messages could not be counted", "flow", flowID, "err", err)
	}
	return n
}

// FailedCounts returns the number of failed messages of the flows that keep
// them or have some.
func (e *FlowEngine) FailedCounts() map[string]int {
	if e.config.Queues == nil {
		return nil
	}
	var ids []string
	e.mu.RLock()
	for id, def := range e.flows {
		if def.Config.KeepFailed != KeepFailedOff {
			ids = append(ids, id)
		}
	}
	e.mu.RUnlock()
	counts := make(map[string]int, len(ids))
	for _, id := range ids {
		if f, err := e.failedOf(id); err == nil {
			if n, _, err := f.queue.Size(); err == nil {
				counts[id] = n
			}
		}
	}
	return counts
}

func (e *FlowEngine) readFailed(f *failedFlow, entry registry.QueueEntry) (FailedMessage, failedRecord, error) {
	var r failedRecord
	if err := json.Unmarshal(entry.Data, &r); err != nil {
		return FailedMessage{}, r, err
	}
	e.failed.mu.Lock()
	_, underWay := f.underWay[entry.ID]
	e.failed.mu.Unlock()
	return FailedMessage{
		ID: entry.ID, At: entry.At, Node: r.Node, Type: r.Type, Name: r.Name, Error: r.Error,
		Topic: r.Topic, Preview: r.Preview, Resent: r.Resent, LeftOut: r.LeftOut, UnderWay: underWay,
	}, r, nil
}

// FailedMessages returns up to limit failed messages of a flow, newest
// first, older than the one with the ID before (0: from the newest), and how
// many there are in all.
func (e *FlowEngine) FailedMessages(flowID string, before int64, limit int) ([]FailedMessage, int, error) {
	f, err := e.failedOf(flowID)
	if err != nil {
		return nil, 0, err
	}
	if err := f.queue.Sync(); err != nil {
		return nil, 0, err
	}
	total, _, err := f.queue.Size()
	if err != nil {
		return nil, 0, err
	}
	entries, err := f.queue.Last(before, limit)
	if err != nil {
		return nil, 0, err
	}
	out := make([]FailedMessage, 0, len(entries))
	for _, entry := range entries {
		m, _, err := e.readFailed(f, entry)
		if err != nil {
			m = FailedMessage{ID: entry.ID, At: entry.At, Error: "the message is damaged"}
		}
		out = append(out, m)
	}
	return out, total, nil
}

func (e *FlowEngine) findFailed(flowID string, id int64) (*failedFlow, registry.QueueEntry, error) {
	f, err := e.failedOf(flowID)
	if err != nil {
		return nil, registry.QueueEntry{}, err
	}
	if err := f.queue.Sync(); err != nil {
		return nil, registry.QueueEntry{}, err
	}
	entries, err := f.queue.Next(id-1, 1)
	if err != nil {
		return nil, registry.QueueEntry{}, err
	}
	if len(entries) == 0 || entries[0].ID != id {
		return nil, registry.QueueEntry{}, ErrNoFailedMessage
	}
	return f, entries[0], nil
}

// FailedMessage returns one failed message with its content.
func (e *FlowEngine) FailedMessage(flowID string, id int64) (FailedMessage, error) {
	f, entry, err := e.findFailed(flowID, id)
	if err != nil {
		return FailedMessage{}, err
	}
	m, r, err := e.readFailed(f, entry)
	if err != nil {
		return FailedMessage{}, err
	}
	m.Msg, err = msgcodec.Decode(r.Msg)
	return m, err
}

// ResendFailed hands a failed message to its node once more. It is deleted
// when the node is through with it. If the node fails again, the message
// stays, with the new error.
func (e *FlowEngine) ResendFailed(flowID string, id int64) error {
	f, entry, err := e.findFailed(flowID, id)
	if err != nil {
		return err
	}
	return e.resend(flowID, f, entry)
}

func (e *FlowEngine) resend(flowID string, f *failedFlow, entry registry.QueueEntry) error {
	_, r, err := e.readFailed(f, entry)
	if err != nil {
		return err
	}
	msg, err := msgcodec.Decode(r.Msg)
	if err != nil {
		return err
	}
	e.mu.RLock()
	fr := e.active[flowID]
	started := fr != nil && fr.started
	e.mu.RUnlock()
	if fr == nil {
		return fmt.Errorf("%w: %s", ErrFlowNotDeployed, flowID)
	}
	if !started {
		return ErrPassive
	}
	target := fr.nodes()[r.Node]
	if target == nil || target.input == nil {
		return fmt.Errorf("%w: %s", ErrNodeNotFound, cmp.Or(r.Name, r.Node))
	}
	s := e.failed
	s.mu.Lock()
	if _, ok := f.underWay[entry.ID]; ok {
		s.mu.Unlock()
		return ErrFailedUnderWay
	}
	f.underWay[entry.ID] = resending
	s.mu.Unlock()
	done := func(err error) {
		switch {
		case err == nil:
			s.add(failedOp{flow: flowID, remove: entry.ID})
		case errors.Is(err, errLost):
			s.settle(f, entry.ID)
		default:
			again := r
			again.Error = err.Error()
			again.Resent++
			s.add(failedOp{flow: flowID, record: &again, remove: entry.ID})
		}
	}
	ok, full := fr.sched.pushWithin(delivery{target: target, msg: msg, receipt: &receipt{OnFailure: registry.Kept.Always(), Done: done}})
	if ok {
		return nil
	}
	s.settle(f, entry.ID)
	if full {
		return registry.ErrFlowFull
	}
	return fmt.Errorf("%w: %s", ErrFlowNotDeployed, flowID)
}

// ResendAllFailed sends the failed messages of a flow again, oldest first,
// until the flow is full. It returns how many it sent, and how many are left
// because of that or because their node is gone.
func (e *FlowEngine) ResendAllFailed(flowID string) (sent, left int, err error) {
	f, err := e.failedOf(flowID)
	if err != nil {
		return 0, 0, err
	}
	if !e.IsDeployed(flowID) {
		return 0, 0, fmt.Errorf("%w: %s", ErrFlowNotDeployed, flowID)
	}
	if e.Passive() {
		return 0, 0, ErrPassive
	}
	if err := f.queue.Sync(); err != nil {
		return 0, 0, err
	}
	newest, err := f.queue.Last(0, 1) // those that fail again come after it
	if err != nil || len(newest) == 0 {
		return 0, 0, err
	}
	full := false
	for after := int64(0); after < newest[0].ID; {
		entries, err := f.queue.Next(after, failedPage)
		if err != nil {
			return sent, left, err
		}
		if len(entries) == 0 {
			break
		}
		for _, entry := range entries {
			if after = entry.ID; after > newest[0].ID {
				break
			}
			if full {
				left++
				continue
			}
			switch err := e.resend(flowID, f, entry); {
			case err == nil:
				sent++
			case errors.Is(err, ErrFailedUnderWay):
			default:
				left++
				full = errors.Is(err, registry.ErrFlowFull) || errors.Is(err, ErrFlowNotDeployed) || errors.Is(err, ErrPassive)
			}
		}
	}
	return sent, left, nil
}

// DeleteFailed deletes a failed message. One that is being sent again does
// not come back if it fails.
func (e *FlowEngine) DeleteFailed(flowID string, id int64) error {
	f, err := e.failedOf(flowID)
	if err != nil {
		return err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, _, err := e.findFailed(flowID, id); err != nil {
		return err
	}
	s := e.failed
	s.mu.Lock()
	state, underWay := f.underWay[id]
	if underWay && state != resendFailed {
		f.underWay[id] = resendDeleted
	}
	s.mu.Unlock()
	if underWay && state == resendFailed {
		return ErrNoFailedMessage // it is another one now
	}
	f.queue.Remove(id)
	return e.failedChanged(flowID, f)
}

// DeleteAllFailed deletes the failed messages of a flow, also those that are
// being sent again.
func (e *FlowEngine) DeleteAllFailed(flowID string) error {
	f, err := e.failedOf(flowID)
	if err != nil {
		return err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	s := e.failed
	s.mu.Lock()
	f.clearedAt = s.seq
	for id := range f.underWay {
		f.underWay[id] = resendDeleted
	}
	s.mu.Unlock()
	cleared := make(chan error, 1)
	if err := f.queue.Clear(context.Background(), func(err error) { cleared <- err }); err != nil {
		return err
	}
	if err := <-cleared; err != nil {
		return err
	}
	return e.failedChanged(flowID, f)
}

// failedChanged waits for the disk and has the new number published.
func (e *FlowEngine) failedChanged(flowID string, f *failedFlow) error {
	if err := f.queue.Sync(); err != nil {
		return err
	}
	e.failed.add(failedOp{flow: flowID})
	return nil
}
