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
	msg  registry.Msg
	done func()
}

// NewInbox returns an empty inbox. rt counts what is lost; it may be nil.
func NewInbox(rt *registry.NodeRuntime) *Inbox {
	return &Inbox{rt: rt, items: make(chan inboxItem, inboxSize)}
}

// Put stores msg without waiting. done, which may be nil, is called once
// the flow has taken the message or it is lost: this is when to acknowledge
// it to the sender.
func (b *Inbox) Put(msg registry.Msg, done func()) {
	select {
	case b.items <- inboxItem{msg: msg, done: done}:
	default:
		b.rt.Lost(1)
		if done != nil {
			done()
		}
	}
}

// Run sends the messages on out's first port, in order, until ctx ends.
// What is left then is lost. It is acknowledged all the same: a connection
// that outlives the node (a deploy of modified nodes) would otherwise carry
// it as unacknowledged, and a broker sends nothing more after a few of those.
func (b *Inbox) Run(ctx context.Context, out registry.Output) {
	for {
		select {
		case item := <-b.items:
			b.pass(ctx, out, item)
		case <-ctx.Done():
			for {
				select {
				case item := <-b.items:
					b.pass(ctx, out, item)
				default:
					return
				}
			}
		}
	}
}

func (b *Inbox) pass(ctx context.Context, out registry.Output, item inboxItem) {
	if ctx.Err() != nil {
		b.rt.Lost(1)
	} else if registry.SendWait(ctx, out, 0, item.msg) != nil && ctx.Err() != nil {
		b.rt.Lost(1) // other losses are counted already
	}
	if item.done != nil {
		item.done()
	}
}
