package engine

import (
	"sync/atomic"
	"time"
)

// RuntimeBounds are the upper bounds of the classes of Runtimes, which has one
// more for everything above.
var RuntimeBounds = [...]time.Duration{
	100 * time.Microsecond, time.Millisecond, 10 * time.Millisecond, 50 * time.Millisecond,
	250 * time.Millisecond, time.Second, 5 * time.Second, 30 * time.Second,
}

// Runtimes says how long a node took for its messages: from when it got one
// until it was done with it, waiting included.
type Runtimes struct {
	Counts [len(RuntimeBounds) + 1]uint64
	Sum    time.Duration
}

// histogram counts runtimes. The zero value is ready for use.
type histogram struct {
	counts [len(RuntimeBounds) + 1]atomic.Uint64
	sum    atomic.Int64
}

func (h *histogram) add(d time.Duration) {
	i := 0
	for i < len(RuntimeBounds) && d > RuntimeBounds[i] {
		i++
	}
	h.counts[i].Add(1)
	h.sum.Add(int64(d))
}

func (h *histogram) read() Runtimes {
	r := Runtimes{Sum: time.Duration(h.sum.Load())}
	for i := range h.counts {
		r.Counts[i] = h.counts[i].Load()
	}
	return r
}
