package base

import (
	"context"

	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

// inboxSize is how many messages an Inbox holds.
const inboxSize = 1000

// Inbox stands between a source that must not wait and a flow that may be
// full. Some callbacks also serve others: the one of a shared MQTT
// connection delivers the acknowledgements that an "mqtt out" of the same
// flow waits for, and the reader of a serial port the answers of a request.
// Blocking them could stop the flow for good. Such a source puts messages
// into the inbox, which has room for a burst, and Run passes them on as the
// flow takes them. A message that finds the inbox full is lost and counted.
type Inbox struct {
	rt    *registry.NodeRuntime
	items chan inboxItem
}

type inboxItem struct {
	msg     registry.Msg
	receipt Receipt
}

// Receipt is how the sender of a message learns what became of it. One of
// its methods is called, once.
type Receipt interface {
	// Ack: the flow has the message, or it is lost and counted. This is when
	// to acknowledge it.
	Ack()
	// Return: the flow stopped before it took the message. It reports whether
	// the sender keeps the message; otherwise it is lost.
	Return() (kept bool)
}

// NewInbox returns an empty inbox. rt counts what is lost; it may be nil.
func NewInbox(rt *registry.NodeRuntime) *Inbox {
	return &Inbox{rt: rt, items: make(chan inboxItem, inboxSize)}
}

// Put stores msg without waiting. The receipt may be nil.
func (b *Inbox) Put(msg registry.Msg, receipt Receipt) {
	select {
	case b.items <- inboxItem{msg, receipt}:
	default:
		b.rt.Lost(1)
		if receipt != nil {
			receipt.Ack()
		}
	}
}

// Run sends the messages on out's first port, in order, until ctx ends.
func (b *Inbox) Run(ctx context.Context, out registry.Output) {
	b.Each(ctx, func(msg registry.Msg, receipt Receipt) {
		if registry.SendWait(ctx, out, 0, msg) != nil && ctx.Err() != nil {
			b.Return(receipt)
		} else if receipt != nil {
			receipt.Ack() // other losses are counted already
		}
	})
}

// Each calls pass for one message after the other until ctx ends. What is
// left then goes back to its sender.
func (b *Inbox) Each(ctx context.Context, pass func(registry.Msg, Receipt)) {
	for {
		select {
		case item := <-b.items:
			if ctx.Err() != nil {
				b.Return(item.receipt)
			} else {
				pass(item.msg, item.receipt)
			}
		case <-ctx.Done():
			for {
				select {
				case item := <-b.items:
					b.Return(item.receipt)
				default:
					return
				}
			}
		}
	}
}

// Return gives a message back that the flow did not take, and counts it as
// lost if its sender does not keep it.
func (b *Inbox) Return(receipt Receipt) { giveBack(b.rt, receipt) }

func giveBack(rt *registry.NodeRuntime, receipt Receipt) {
	if receipt == nil || !receipt.Return() {
		rt.Lost(1)
	}
}
