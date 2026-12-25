package base

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

var errBad, errDown = errors.New("bad"), errors.New("down")

// batchTest stores numbers; those in bad are refused, down fails at one.
type batchTest struct {
	Batch[int]
	mu     sync.Mutex
	calls  [][]int
	stored []int
	bad    map[int]bool
	down   int
	errs   map[int]error
}

func newBatchTest(size int, wait time.Duration) *batchTest {
	b := &batchTest{bad: map[int]bool{}, down: -1, errs: map[int]error{}}
	b.Size, b.Wait = size, wait
	b.Store = func(_ context.Context, items []int) error {
		b.mu.Lock()
		defer b.mu.Unlock()
		b.calls = append(b.calls, append([]int(nil), items...))
		var err error
		for _, i := range items {
			if i == b.down {
				return errDown
			}
			if b.bad[i] {
				err = errBad
			}
		}
		return err
	}
	b.Refused = func(err error) bool { return errors.Is(err, errBad) }
	b.Stored = func(i int) { b.stored = append(b.stored, i) }
	b.Failed = func(err error) error { return fmt.Errorf("test: %w", err) }
	return b
}

func (b *batchTest) add(t *testing.T, i, weight int) {
	ctx := registry.WithExecution(context.Background(), registry.Execution{Defer: func() func(error) {
		return func(err error) {
			b.mu.Lock()
			defer b.mu.Unlock()
			b.errs[i] = err
		}
	}})
	require.NoError(t, b.Add(ctx, i, weight))
}

func (b *batchTest) run() (stop func()) {
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { b.Run(ctx); close(done) }()
	return func() { cancel(); <-done }
}

func (b *batchTest) finished(t *testing.T, n int) {
	require.Eventually(t, func() bool { b.mu.Lock(); defer b.mu.Unlock(); return len(b.errs) == n }, 5*time.Second, time.Millisecond)
}

func TestBatch_FullOrTimeIsUp(t *testing.T) {
	b := newBatchTest(5, 20*time.Millisecond)
	for i := range 7 {
		b.add(t, i, 1)
	}
	b.add(t, 7, 9) // more than a batch on its own
	stop := b.run()
	b.finished(t, 8)
	stop()
	assert.Equal(t, [][]int{{0, 1, 2, 3, 4}, {5, 6}, {7}}, b.calls)
	assert.Equal(t, []int{0, 1, 2, 3, 4, 5, 6, 7}, b.stored)
}

func TestBatch_BadOnesAlone(t *testing.T) {
	b := newBatchTest(16, time.Hour)
	b.bad[3], b.bad[9] = true, true
	for i := range 16 {
		b.add(t, i, 1)
	}
	stop := b.run()
	b.finished(t, 16)
	stop()
	for i, err := range b.errs {
		assert.Equal(t, b.bad[i], errors.Is(err, errBad), "%d: %v", i, err)
	}
	assert.Equal(t, []int{0, 1, 2, 4, 5, 6, 7, 8, 10, 11, 12, 13, 14, 15}, b.stored, "in the order they came")
	assert.Less(t, len(b.calls), 16, "fewer requests than messages")
}

// What is behind a message that comes again must not overtake it.
func TestBatch_DownWhileParting(t *testing.T) {
	b := newBatchTest(8, time.Hour)
	b.bad[1] = true
	for i := range 8 {
		b.add(t, i, 1)
	}
	b.down = 5
	first := true
	store := b.Store
	b.Store = func(ctx context.Context, items []int) error {
		if first {
			first = false
			return errBad
		}
		return store(ctx, items)
	}
	stop := b.run()
	b.finished(t, 8)
	stop()
	assert.Equal(t, []int{0, 2, 3}, b.stored)
	assert.ErrorIs(t, b.errs[1], errBad)
	for i := 4; i < 8; i++ {
		assert.ErrorIs(t, b.errs[i], errDown, "%d", i)
	}
	assert.Equal(t, []int{4, 5, 6, 7}, b.calls[len(b.calls)-1], "nothing is tried after the outage")
}

func TestBatch_Stop(t *testing.T) {
	b := newBatchTest(10, time.Hour)
	b.add(t, 1, 1)
	stop := b.run()
	stop()
	assert.Equal(t, []int{1}, b.stored, "what waits is stored")
	b.add(t, 2, 1)
	b.Close()
	assert.ErrorContains(t, b.errs[2], "test: the flow stopped")
	assert.Error(t, b.Add(context.Background(), 3, 1))
}
