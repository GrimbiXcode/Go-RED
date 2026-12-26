package registry

import (
	"sync"
	"sync/atomic"
	"time"
)

// NodeErrorEvent is a failed message: Receive returned an error or the node
// reported one with NodeRuntime.Error. It is published on the flow's
// EventBus so Catch nodes can react without a wire. Msg is the message the
// node was handling (nil when the error is not tied to a message).
type NodeErrorEvent struct {
	FlowID    string
	NodeID    string
	NodeType  string
	Err       error
	Msg       Msg
	Timestamp time.Time

	handling *Handling
}

// Handling says what becomes of a failed message. The engine stores a message
// that nobody takes care of, if its flow says so (docs/PROTOCOL.md, "Failed
// messages").
type Handling int

const (
	// Unhandled messages are lost, apart from that.
	Unhandled Handling = iota
	// Caught means that a Catch node passed it on.
	Caught
	// Kept means that somebody has the message still, and sends it again or
	// passes it on.
	Kept
	// Quiet is Kept, by somebody who reports the failure if it is final:
	// Catch nodes are not told of this one.
	Quiet
)

// Always returns a function for Tracking.OnFailure that says h of every
// failure.
func (h Handling) Always() func(error) Handling { return func(error) Handling { return h } }

// Handle tells the engine that the handler takes care of the message. It must
// be called before the handler returns.
func (e NodeErrorEvent) Handle(h Handling) {
	if e.handling != nil {
		*e.handling = max(*e.handling, h)
	}
}

// NodeStatusEvent is a node's status change (NodeRuntime.Status), published
// on its flow's EventBus for Status nodes and for the editor's indicator.
type NodeStatusEvent struct {
	FlowID    string
	NodeID    string
	NodeType  string
	Status    Status
	Timestamp time.Time
}

// NodeCompleteEvent is a message a node finished handling without an error,
// published on the flow's EventBus for Complete nodes. Msg is the message
// as the node received it.
type NodeCompleteEvent struct {
	FlowID    string
	NodeID    string
	NodeType  string
	Msg       Msg
	Timestamp time.Time
	// Stored means that the node's buffer has the message now; the node is
	// through with it later, with another event.
	Stored bool
}

// EventBus is a thread-safe pub/sub for flow-wide error, status and
// completion events. Each deployed flow owns one. Handlers are called
// synchronously, in registration order, on the goroutine that published the
// event; they must not block or call back into the engine in a way that
// could deadlock (e.g. undeploying the same flow).
//
// The handler lists are copy-on-write: publishing (once per message for
// completions) reads an immutable slice without locking or allocating;
// subscribing, which happens once per subscriber and deploy, copies.
type EventBus struct {
	mu       sync.Mutex // serializes subscriptions
	nextID   uint64
	errors   atomic.Pointer[[]handler[NodeErrorEvent]]
	uncaught atomic.Pointer[[]handler[NodeErrorEvent]]
	statuses atomic.Pointer[[]handler[NodeStatusEvent]]
	complete atomic.Pointer[[]handler[NodeCompleteEvent]]
	failures atomic.Pointer[[]handler[NodeErrorEvent]]
}

// Subscription identifies a handler for Unsubscribe.
type Subscription uint64

type handler[T any] struct {
	id Subscription
	fn func(T)
}

// NewEventBus creates an empty EventBus.
func NewEventBus() *EventBus {
	return &EventBus{}
}

func subscribe[T any](b *EventBus, list *atomic.Pointer[[]handler[T]], fn func(T)) Subscription {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.nextID++
	id := Subscription(b.nextID)
	var next []handler[T]
	if cur := list.Load(); cur != nil {
		next = append(next, *cur...)
	}
	next = append(next, handler[T]{id: id, fn: fn})
	list.Store(&next)
	return id
}

func unsubscribe[T any](list *atomic.Pointer[[]handler[T]], drop map[Subscription]bool) {
	cur := list.Load()
	if cur == nil {
		return
	}
	next := make([]handler[T], 0, len(*cur))
	for _, h := range *cur {
		if !drop[h.id] {
			next = append(next, h)
		}
	}
	list.Store(&next)
}

func publish[T any](list *atomic.Pointer[[]handler[T]], evt T) {
	if handlers := list.Load(); handlers != nil {
		for _, h := range *handlers {
			h.fn(evt)
		}
	}
}

func hasHandlers[T any](list *atomic.Pointer[[]handler[T]]) bool {
	handlers := list.Load()
	return handlers != nil && len(*handlers) > 0
}

// OnError registers a handler invoked for every published NodeErrorEvent.
func (b *EventBus) OnError(fn func(NodeErrorEvent)) Subscription {
	return subscribe(b, &b.errors, fn)
}

// OnUncaught registers a handler invoked for the published NodeErrorEvents
// that no OnError handler took care of (NodeErrorEvent.Handle).
func (b *EventBus) OnUncaught(fn func(NodeErrorEvent)) Subscription {
	return subscribe(b, &b.uncaught, fn)
}

// OnStatus registers a handler invoked for every published NodeStatusEvent.
func (b *EventBus) OnStatus(fn func(NodeStatusEvent)) Subscription {
	return subscribe(b, &b.statuses, fn)
}

// OnComplete registers a handler invoked for every published NodeCompleteEvent.
func (b *EventBus) OnComplete(fn func(NodeCompleteEvent)) Subscription {
	return subscribe(b, &b.complete, fn)
}

// OnFailure registers a handler told of every failed message, like OnError,
// that only watches: unlike an OnError handler it does not count as handling
// the error, so a subflow still passes it on.
func (b *EventBus) OnFailure(fn func(NodeErrorEvent)) Subscription {
	return subscribe(b, &b.failures, fn)
}

// PublishFailure calls the OnFailure handlers and returns what they said
// with NodeErrorEvent.Handle.
func (b *EventBus) PublishFailure(evt NodeErrorEvent) Handling {
	return publishError(&b.failures, evt)
}

func publishError(list *atomic.Pointer[[]handler[NodeErrorEvent]], evt NodeErrorEvent) Handling {
	handling := Unhandled
	evt.handling = &handling
	publish(list, evt)
	return handling
}

// Unsubscribe removes the handlers with the given subscriptions (the
// engine does this for a node a deploy of modified nodes replaced).
func (b *EventBus) Unsubscribe(subs ...Subscription) {
	if len(subs) == 0 {
		return
	}
	drop := make(map[Subscription]bool, len(subs))
	for _, s := range subs {
		drop[s] = true
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	unsubscribe(&b.errors, drop)
	unsubscribe(&b.uncaught, drop)
	unsubscribe(&b.statuses, drop)
	unsubscribe(&b.complete, drop)
	unsubscribe(&b.failures, drop)
}

// PublishError notifies all registered error handlers, then those for uncaught
// errors if nobody took care of this one, and returns what they said with
// NodeErrorEvent.Handle.
func (b *EventBus) PublishError(evt NodeErrorEvent) Handling {
	if handling := publishError(&b.errors, evt); handling != Unhandled {
		return handling
	}
	return publishError(&b.uncaught, evt)
}

// PublishStatus notifies all registered status handlers.
func (b *EventBus) PublishStatus(evt NodeStatusEvent) { publish(&b.statuses, evt) }

// PublishComplete notifies all registered complete handlers.
func (b *EventBus) PublishComplete(evt NodeCompleteEvent) { publish(&b.complete, evt) }

// HasErrorHandlers reports whether anyone listens for errors (the engine
// copies a message for Catch nodes only then).
func (b *EventBus) HasErrorHandlers() bool {
	return hasHandlers(&b.errors) || hasHandlers(&b.uncaught)
}

// HasCompleteHandlers reports whether anyone listens for completions.
func (b *EventBus) HasCompleteHandlers() bool { return hasHandlers(&b.complete) }
