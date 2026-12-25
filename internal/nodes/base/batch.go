package base

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

// batchStopWait is how long a stopping flow waits for the last batch.
const batchStopWait = 2 * time.Second

var errBatchStopped = errors.New("the flow stopped before the message was stored")

// Batch collects what messages have to store until there is enough of it or
// the time is up. A message is completed when its part is stored. The node
// calls Add in Receive, Run in Start and Close in Close.
type Batch[T any] struct {
	// Size is how much is stored together, Wait how long the first message
	// waits for others.
	Size int
	Wait time.Duration
	// Store stores the items of several messages, all or not at all, or so
	// that storing them again does no harm.
	Store func(ctx context.Context, items []T) error
	// Refused reports whether an error of Store is about the items and not
	// about the connection. The messages are parted then, so that a bad one
	// does not take the others with it.
	Refused func(error) bool
	// Stored is called for each message that is stored, in the order they came.
	Stored func(T)
	// Failed makes the error of a message from one of Store.
	Failed func(error) error

	ready  chan struct{} // there is enough, or a first message
	once   sync.Once
	mu     sync.Mutex
	held   []batched[T]
	weight int
	since  time.Time // when the first of held came
	closed bool
}

type batched[T any] struct {
	item   T
	weight int
	done   func(error)
}

func (b *Batch[T]) init() { b.once.Do(func() { b.ready = make(chan struct{}, 1) }) }

// Add keeps item, which counts weight of Size, and defers the completion of
// the message whose Receive call has the context ctx.
func (b *Batch[T]) Add(ctx context.Context, item T, weight int) error {
	b.init()
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		return b.Failed(errBatchStopped)
	}
	if len(b.held) == 0 {
		b.since = time.Now()
	}
	b.held = append(b.held, batched[T]{item, weight, registry.Defer(ctx)})
	b.weight += weight
	if b.weight >= b.Size || len(b.held) == 1 {
		select {
		case b.ready <- struct{}{}:
		default:
		}
	}
	return nil
}

// take returns the messages to store now, or how long to wait for more.
func (b *Batch[T]) take(all bool) ([]batched[T], time.Duration) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if len(b.held) == 0 {
		return nil, time.Hour
	}
	if left := b.Wait - time.Since(b.since); left > 0 && b.weight < b.Size && !all {
		return nil, left
	}
	count, weight := 0, 0
	for count < len(b.held) && (count == 0 || weight+b.held[count].weight <= b.Size) {
		weight += b.held[count].weight
		count++
	}
	batch := b.held[:count:count]
	b.held = b.held[count:]
	b.weight -= weight
	return batch, 0
}

// Run stores what comes until ctx ends, and then what is left.
func (b *Batch[T]) Run(ctx context.Context) {
	b.init()
	late, cancel := context.WithCancel(context.WithoutCancel(ctx))
	defer cancel()
	defer context.AfterFunc(ctx, func() { time.AfterFunc(batchStopWait, cancel) })()
	timer := time.NewTimer(time.Hour)
	defer timer.Stop()
	for late.Err() == nil {
		stopping := ctx.Err() != nil
		batch, wait := b.take(stopping)
		if len(batch) > 0 {
			_ = b.store(late, batch)
			continue
		}
		if stopping {
			return
		}
		timer.Reset(wait)
		select {
		case <-ctx.Done():
		case <-b.ready:
		case <-timer.C:
		}
	}
}

// store returns the error that ended it: what is behind a message that
// failed for another reason than its content is not stored, because it would
// overtake that message if it comes again.
func (b *Batch[T]) store(ctx context.Context, batch []batched[T]) error {
	items := make([]T, len(batch))
	for i, m := range batch {
		items[i] = m.item
	}
	err := b.Store(ctx, items)
	refused := err != nil && b.Refused(err)
	if refused && len(batch) > 1 {
		half := len(batch) / 2
		if err := b.store(ctx, batch[:half]); err != nil {
			b.fail(batch[half:], err)
			return err
		}
		return b.store(ctx, batch[half:])
	}
	if err != nil {
		b.fail(batch, err)
		if refused {
			return nil
		}
		return err
	}
	for _, m := range batch {
		b.Stored(m.item)
		m.done(nil)
	}
	return nil
}

func (b *Batch[T]) fail(batch []batched[T], err error) {
	for _, m := range batch {
		m.done(b.Failed(err))
	}
}

// Close fails what is left.
func (b *Batch[T]) Close() {
	b.mu.Lock()
	held := b.held
	b.held, b.weight, b.closed = nil, 0, true
	b.mu.Unlock()
	b.fail(held, errBatchStopped)
}
