package registry

import (
	"context"
	"errors"
	"time"
)

// QueueStorage keeps the messages of queue nodes on disk, so that they
// outlive the server (internal/queue).
type QueueStorage interface {
	// OpenQueue returns the queue id, "<flowID>/<nodeID>", with what is left
	// in it.
	OpenQueue(id string) (Queue, error)
	// CleanQueues gives up the queues of a flow for which keep returns
	// false. Their messages stay for some days: a node that comes back,
	// after an undo for example, finds them.
	CleanQueues(flowID string, keep func(id string) bool)
}

// Queue is one list of stored messages, first in, first out. Its methods are
// safe for concurrent use.
type Queue interface {
	// Put appends an entry. It returns when the entry has its place in the
	// order and calls stored once the disk has it, or it failed. It waits
	// while too many entries are on their way to the disk.
	Put(ctx context.Context, data []byte, stored func(error)) error
	// Next returns up to n entries after the one with this ID, oldest first;
	// 0 starts at the beginning.
	Next(after int64, n int) ([]QueueEntry, error)
	// Last returns up to n entries before the one with this ID, newest first;
	// 0 starts at the end.
	Last(before int64, n int) ([]QueueEntry, error)
	// Sync waits until the disk has everything done so far, so that Next, Last
	// and Size show it.
	Sync() error
	// Failed notes how often an entry was tried.
	Failed(id int64, attempts int)
	// Remove deletes an entry, a moment later: after a crash it can be there
	// once more.
	Remove(id int64)
	// Clear deletes every entry put before the call. The functions given to
	// Put and Clear are called in the order of the calls.
	Clear(ctx context.Context, cleared func(error)) error
	// Size is the number of entries and their bytes.
	Size() (entries int, bytes int64, err error)
}

// QueueEntry is one stored message.
type QueueEntry struct {
	ID       int64
	At       time.Time
	Attempts int
	Data     []byte
}

// ErrNoQueues is returned by NodeRuntime.OpenQueue on a server that keeps no
// messages.
var ErrNoQueues = errors.New("this server cannot store messages")

// ErrNotWired is returned by NodeRuntime.SendTracked when no node is wired
// to the port.
var ErrNotWired = errors.New("nothing is connected to the output")

// OpenQueue returns the node's queue on disk.
func (r *NodeRuntime) OpenQueue() (Queue, error) {
	if r == nil || r.opts.Queue == nil {
		return nil, ErrNoQueues
	}
	return r.opts.Queue()
}

// ErrVoid is what Tracking.Done is told of a message that Tracking.Void
// called back.
var ErrVoid = errors.New("the message was called back")

// Tracking is what the sender of a message wants to know of it, see
// NodeRuntime.SendTracked. Its functions run on the goroutines of other nodes
// and must not block.
type Tracking struct {
	// Done is called once, when every node wired to the port has completed the
	// message: with nil, or with the first error, also if the message was lost
	// on the way. What these nodes send on in turn is not part of it.
	Done func(error)
	// OnFailure says what the sender does if the message fails with that
	// error, Kept if it sends it again for example; nil means nothing. It is
	// called before Done.
	OnFailure func(error) Handling
	// Void, if set, is asked before a node gets the message. If it reports
	// true the node does not get it any more.
	Void func() bool
	// Entry, if set, is what EntryOf tells the nodes wired to the port.
	Entry *Entry
}

// SendTracked is SendWait for a message that the node keeps until it is
// handled. If it returns nil, t.Done is told once what became of the message.
// An error means that the message was not sent; unlike with SendWait nothing
// is counted as lost.
func (r *NodeRuntime) SendTracked(ctx context.Context, port int, msg Msg, t Tracking) error {
	if r == nil || r.opts.SendTracked == nil {
		return ErrNotWired
	}
	return r.opts.SendTracked(ctx, port, msg, t)
}

// ForwardTracked is SendTracked for a message that came through Receive. Like
// Output.Send it never waits, so that it can be called from there; a message
// for which the flow has no room at all is lost, and t.Done is told so, maybe
// before ForwardTracked returns.
func (r *NodeRuntime) ForwardTracked(port int, msg Msg, t Tracking) error {
	if r == nil || r.opts.ForwardTracked == nil {
		return ErrNotWired
	}
	return r.opts.ForwardTracked(port, msg, t)
}

// Wired reports whether a node is connected to an output port.
func (r *NodeRuntime) Wired(port int) bool {
	return r != nil && r.opts.Wired != nil && r.opts.Wired(port)
}

// OnFailure registers a handler told of every message that failed in the
// node's scope. Unlike OnError it only watches: the error still counts as
// unhandled if no Catch node takes it.
func (r *NodeRuntime) OnFailure(handler func(NodeErrorEvent)) {
	if r == nil || r.opts.Events == nil {
		return
	}
	r.track(r.opts.Events.OnFailure(handler))
}
