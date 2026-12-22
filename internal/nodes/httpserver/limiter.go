package httpserver

import (
	"math"
	"net/netip"
	"sync"
	"time"
)

// maxBuckets bounds the memory of a Limiter.
const maxBuckets = 10000

// Limiter is a token bucket per key: rate requests per second, and as many
// at once.
type Limiter struct {
	rate, burst float64
	now         func() time.Time

	mu      sync.Mutex
	buckets map[string]*bucket
}

type bucket struct {
	tokens float64
	last   time.Time
}

// NewLimiter returns a limiter for perSecond requests; burst is how many may
// come at once (at least one).
func NewLimiter(perSecond, burst float64) *Limiter {
	return &Limiter{rate: perSecond, burst: math.Max(1, burst), now: time.Now, buckets: map[string]*bucket{}}
}

// Allow takes a token of key and reports whether there was one. A nil
// Limiter allows everything.
func (l *Limiter) Allow(key string) bool { return l.take(key, 1) }

// Has reports whether key has a token left, without taking it.
func (l *Limiter) Has(key string) bool { return l.take(key, 0) }

func (l *Limiter) take(key string, n float64) bool {
	if l == nil {
		return true
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	b := l.buckets[key]
	if b == nil {
		if n == 0 {
			return true
		}
		if len(l.buckets) >= maxBuckets {
			l.pruneLocked(now)
		}
		b = &bucket{tokens: l.burst, last: now}
		l.buckets[key] = b
	}
	b.tokens = math.Min(l.burst, b.tokens+now.Sub(b.last).Seconds()*l.rate)
	b.last = now
	if b.tokens < 1 {
		return false
	}
	b.tokens -= n
	return true
}

// pruneLocked forgets the keys whose bucket is full again: they lose
// nothing. If everyone is busy, some lose their count.
func (l *Limiter) pruneLocked(now time.Time) {
	for key, b := range l.buckets {
		if b.tokens+now.Sub(b.last).Seconds()*l.rate >= l.burst {
			delete(l.buckets, key)
		}
	}
	for key := range l.buckets {
		if len(l.buckets) < maxBuckets*9/10 {
			return
		}
		delete(l.buckets, key)
	}
}

// ClientKey is the key of an address: IPv6 clients own a whole /64.
func ClientKey(addr netip.Addr) string {
	if addr.Is6() {
		if p, err := addr.Prefix(64); err == nil {
			return p.String()
		}
	}
	return addr.String()
}
