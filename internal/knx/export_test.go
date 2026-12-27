package knx

import (
	"testing"
	"time"
)

// Hurry shortens the times of the standard.
func Hurry(t testing.TB) {
	set := func(v *time.Duration, d time.Duration) {
		old := *v
		*v = d
		t.Cleanup(func() { *v = old })
	}
	set(&connectTimeout, 100*time.Millisecond)
	set(&ackTimeout, 50*time.Millisecond)
	set(&confirmTimeout, 200*time.Millisecond)
	set(&stateTimeout, 30*time.Millisecond)
	set(&firstRetry, 10*time.Millisecond)
	set(&lastRetry, 20*time.Millisecond)
	set(&maxWait, 150*time.Millisecond)
	set(&leaveTimeout, 50*time.Millisecond)
}

// Heartbeat sets how often the gateway is asked if it is still there.
func Heartbeat(t testing.TB, d time.Duration) {
	old := heartbeat
	heartbeat = d
	t.Cleanup(func() { heartbeat = old })
}
