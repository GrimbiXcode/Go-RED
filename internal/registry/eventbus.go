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
	errors   atomic.Pointer[[]func(NodeErrorEvent)]
	statuses atomic.Pointer[[]func(NodeStatusEvent)]
	complete atomic.Pointer[[]func(NodeCompleteEvent)]
}

// NewEventBus creates an empty EventBus.
func NewEventBus() *EventBus {
	return &EventBus{}
}

func subscribe[T any](mu *sync.Mutex, list *atomic.Pointer[[]func(T)], handler func(T)) {
	mu.Lock()
	defer mu.Unlock()
	var next []func(T)
	if cur := list.Load(); cur != nil {
		next = append(next, *cur...)
	}
	next = append(next, handler)
	list.Store(&next)
}

func publish[T any](list *atomic.Pointer[[]func(T)], evt T) {
	if handlers := list.Load(); handlers != nil {
		for _, h := range *handlers {
			h(evt)
		}
	}
}

func hasHandlers[T any](list *atomic.Pointer[[]func(T)]) bool {
	handlers := list.Load()
	return handlers != nil && len(*handlers) > 0
}

// OnError registers a handler invoked for every published NodeErrorEvent.
func (b *EventBus) OnError(handler func(NodeErrorEvent)) { subscribe(&b.mu, &b.errors, handler) }

// OnStatus registers a handler invoked for every published NodeStatusEvent.
func (b *EventBus) OnStatus(handler func(NodeStatusEvent)) { subscribe(&b.mu, &b.statuses, handler) }

// OnComplete registers a handler invoked for every published NodeCompleteEvent.
func (b *EventBus) OnComplete(handler func(NodeCompleteEvent)) {
	subscribe(&b.mu, &b.complete, handler)
}

// PublishError notifies all registered error handlers.
func (b *EventBus) PublishError(evt NodeErrorEvent) { publish(&b.errors, evt) }

// PublishStatus notifies all registered status handlers.
func (b *EventBus) PublishStatus(evt NodeStatusEvent) { publish(&b.statuses, evt) }

// PublishComplete notifies all registered complete handlers.
func (b *EventBus) PublishComplete(evt NodeCompleteEvent) { publish(&b.complete, evt) }

// HasErrorHandlers reports whether anyone listens for errors (the engine
// copies a message for Catch nodes only then).
func (b *EventBus) HasErrorHandlers() bool { return hasHandlers(&b.errors) }

// HasCompleteHandlers reports whether anyone listens for completions.
func (b *EventBus) HasCompleteHandlers() bool { return hasHandlers(&b.complete) }
