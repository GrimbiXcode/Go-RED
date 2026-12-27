package bacnet

import (
	"context"
	"errors"
	"fmt"
	"time"

	lib "github.com/otfabric/go-bacnet"
	"github.com/otfabric/go-bacnet/client"
)

// maxCancel is how long to wait for a device to confirm the end of a
// subscription. Without that, it ends with its lifetime.
const maxCancel = 500 * time.Millisecond

// Change is a notification of a device about an object.
type Change struct {
	Tag   Tag
	Value any
	Flags map[string]any // status flags, nil if the device sent none
	Lost  bool           // notifications before this one did not get through
}

// Subscription says how to watch values.
type Subscription struct {
	Lifetime  time.Duration // renewed at half of it
	Confirmed bool          // the device repeats what is not confirmed
	Retry     time.Duration // after a failure
}

// Subscribe watches the present value of the object of tag until ctx ends.
// state gets nil when the device has accepted, and an error when it did not
// or no longer answers. It is tried again then.
func (d *Device) Subscribe(ctx context.Context, tag Tag, s Subscription, change func(Change), state func(error)) {
	for ctx.Err() == nil {
		sub, err := d.subscribe(ctx, tag, s)
		if err == nil {
			state(nil)
			err = watch(ctx, sub, tag, change, state)
			if errors.Is(err, ErrNoAnswer) {
				d.forget()
			}
			cancelled := make(chan struct{})
			go func() { _ = sub.Close(); close(cancelled) }()
			select {
			case <-cancelled:
			case <-time.After(maxCancel): // a device that is off must not hold up a flow that stops
			}
		}
		if ctx.Err() != nil {
			return
		}
		state(fmt.Errorf("%s: %w", tag.Name, err))
		select {
		case <-time.After(s.Retry):
		case <-ctx.Done():
		}
	}
}

func (d *Device) subscribe(ctx context.Context, tag Tag, s Subscription) (_ client.Subscription, err error) {
	open, to, end, err := d.begin(ctx)
	if err != nil {
		return nil, err
	}
	defer end(&err)
	sub, err := open.SubscribeCOV(ctx, to, tag.Object, client.COVOptions{Lifetime: uint32(s.Lifetime / time.Second), IssueConfirmed: s.Confirmed, BufferSize: 256})
	if err != nil {
		return nil, plain(err)
	}
	return sub, nil
}

// watch passes on what comes until the subscription ends or its renewal
// fails.
func watch(ctx context.Context, sub client.Subscription, tag Tag, change func(Change), state func(error)) error {
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case e, ok := <-sub.Events():
			switch {
			case !ok || e.State == client.SubscriptionClosed:
				if e.Err != nil {
					return plain(e.Err)
				}
				return errors.New("the subscription has ended")
			case e.State == client.SubscriptionDegraded && e.Err != nil:
				// The time for a renewal is over by a context of the library.
				if errors.Is(e.Err, context.Canceled) || errors.Is(e.Err, context.DeadlineExceeded) {
					return ErrNoAnswer
				}
				return plain(e.Err)
			case e.Notification == nil:
				continue
			}
			c := Change{Tag: tag, Lost: e.Gap}
			has := false
			for _, v := range e.Notification.Values {
				switch v.Property.Identifier {
				case lib.PropertyPresentValue:
					value, err := decode(tag.Object.Type, v.Property.Identifier, v.Value)
					if err != nil {
						state(fmt.Errorf("%s: %w", tag.Name, err))
						continue
					}
					c.Value, has = value, true
				case lib.PropertyStatusFlags:
					c.Flags = Flags(v.Value.BitString)
				}
			}
			if has {
				change(c)
			}
		}
	}
}
