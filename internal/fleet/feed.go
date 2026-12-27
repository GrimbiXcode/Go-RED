package fleet

import (
	"encoding/json"
	"errors"
	"sync"
	"time"
)

// What a hub can look at, if the server allows it.
const (
	WatchLog   = "log"
	WatchDebug = "debug"
)

// Why a server ended a watch, or did not begin it.
const (
	EndDenied  = "denied"  // not allowed (any more)
	EndBusy    = "busy"    // too many look already
	EndGone    = "gone"    // there is no such flow
	EndOffline = "offline" // the connection of the server ended
)

// Errors of watching.
var (
	ErrOffline = errors.New("this server is not connected")
	ErrDenied  = errors.New("this server does not allow it")
)

// Access is what a hub may do beside seeing how a server is. An administrator
// of the server decides.
type Access struct {
	Log   bool `json:"log"`
	Debug bool `json:"debug"`
	// Rollout lets it change the flows and what runs (Offer).
	Rollout bool `json:"rollout"`
	// Standby lets it decide whether the flows run here or on another server
	// (duty.go).
	Standby bool `json:"standby"`
}

// Allows reports whether something can be watched.
func (a Access) Allows(what string) bool {
	return what == WatchLog && a.Log || what == WatchDebug && a.Debug
}

// Watch asks for the log, or for the debug output of a flow.
type Watch struct {
	What string `json:"what"`
	Flow string `json:"flow,omitempty"`
	// User is who looks, as the hub says.
	User string `json:"user,omitempty"`
}

// Source begins a watch on this server. It returns nil if there is no such
// thing.
type Source func(Watch) (feed *Feed, stop func())

const (
	// A feed holds what was not sent yet, up to these limits. What comes
	// on top is only counted, so a flood costs neither memory nor the line.
	feedEntries = 1000
	feedBytes   = 512 << 10
	// maxEntry is how long one entry can be.
	maxEntry = 64 << 10
	// partBytes is what goes out at once, every feedInterval.
	partBytes    = 128 << 10
	feedInterval = 500 * time.Millisecond
	// maxWatches is how many can look at one server at the same time.
	maxWatches = 8
	// maxUser is how much of a name goes to the server, in characters.
	maxUser = 64
)

// Feed carries entries (JSON) from what is watched to who watches. Nothing
// waits for a slow reader.
type Feed struct {
	c chan struct{}

	mu      sync.Mutex
	entries []json.RawMessage
	bytes   int
	missed  int
	ended   bool
	reason  string
}

// NewFeed returns an empty feed.
func NewFeed() *Feed { return &Feed{c: make(chan struct{}, 1)} }

func (f *Feed) tell() {
	select {
	case f.c <- struct{}{}:
	default:
	}
}

// C gets a value when there is something new.
func (f *Feed) C() <-chan struct{} { return f.c }

// Room reports whether an entry would fit. If not it counts as missed, so
// the caller need not make it.
func (f *Feed) Room() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.entries) < feedEntries && f.bytes < feedBytes {
		return true
	}
	f.missed++
	f.tell()
	return false
}

// Add appends an entry.
func (f *Feed) Add(entry json.RawMessage) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.ended {
		return
	}
	if len(entry) == 0 || len(entry) > maxEntry || len(f.entries) >= feedEntries || f.bytes >= feedBytes {
		f.missed++
	} else {
		f.entries = append(f.entries, entry)
		f.bytes += len(entry)
	}
	f.tell()
}

func (f *Feed) miss(n int) {
	if n <= 0 {
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.missed += n
	f.tell()
}

// Take returns the next entries, at most about limit bytes, and how many
// were lost since the last call.
func (f *Feed) Take(limit int) (entries []json.RawMessage, missed int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	n, size := 0, 0
	for n < len(f.entries) && size < limit {
		size += len(f.entries[n])
		n++
	}
	entries, missed = f.entries[:n:n], f.missed
	f.entries, f.missed = f.entries[n:], 0
	f.bytes -= size
	if len(f.entries) == 0 {
		f.entries = nil // frees the array
	} else {
		f.tell()
	}
	return entries, missed
}

func (f *Feed) end(reason string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if !f.ended {
		f.ended, f.reason = true, reason
	}
	f.tell()
}

// Ended says whether nothing more comes, and why.
func (f *Feed) Ended() (reason string, ended bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.reason, f.ended && len(f.entries) == 0
}
