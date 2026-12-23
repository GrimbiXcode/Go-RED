package httpserver

import (
	"cmp"
	"crypto/sha256"
	"math"
	"net/netip"
	"slices"
	"sync"
	"time"
)

// maxBuckets and maxKeyLength bound the memory of a Limiter: clients choose
// parts of the keys. A longer key is kept as its hash.
const (
	maxBuckets   = 10000
	maxKeyLength = 64
)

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
	if len(key) > maxKeyLength {
		sum := sha256.Sum256([]byte(key))
		key = string(sum[:])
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
// nothing. If too many are busy, those with the most tokens left lose their
// count: nobody gets rid of an empty bucket by filling the table.
func (l *Limiter) pruneLocked(now time.Time) {
	for key, b := range l.buckets {
		if b.tokens+now.Sub(b.last).Seconds()*l.rate >= l.burst {
			delete(l.buckets, key)
		}
	}
	excess := len(l.buckets) - maxBuckets*9/10
	if excess <= 0 {
		return
	}
	type entry struct {
		key    string
		tokens float64
	}
	busy := make([]entry, 0, len(l.buckets))
	for key, b := range l.buckets {
		busy = append(busy, entry{key, b.tokens + now.Sub(b.last).Seconds()*l.rate})
	}
	slices.SortFunc(busy, func(a, b entry) int { return cmp.Compare(b.tokens, a.tokens) })
	for _, e := range busy[:excess] {
		delete(l.buckets, e.key)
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
