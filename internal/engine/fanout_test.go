package engine

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

// The first of several targets gets the message itself and may change it at
// once; the others must not see that.
func TestRoute_TargetsDoNotSeeEachOthersChanges(t *testing.T) {
	const messages = 3000
	var changed, others atomic.Int64
	change := func(_ context.Context, msg registry.Msg, _ registry.Output) error {
		msg["payload"] = "changed"
		for _, k := range []string{"a", "b", "c", "d"} {
			msg[k] = true
		}
		return nil
	}
	look := func(_ context.Context, msg registry.Msg, _ registry.Output) error {
		if msg["payload"] != "original" {
			changed.Add(1)
		}
		others.Add(1)
		return nil
	}
	schedEngine(t, 100, func(f *Flow) {
		// n0 -> n1 is there; n0 -> n2 instead of n1 -> n2.
		for i := range f.Connections {
			if f.Connections[i].TargetNode == "n2" {
				f.Connections[i].SourceNode = f.Connections[0].SourceNode
			}
		}
	}, func(ctx context.Context, out registry.Output) {
		for range messages {
			if registry.SendWait(ctx, out, 0, registry.Msg{"payload": "original"}) != nil {
				return
			}
		}
	}, change, look)
	require.Eventually(t, func() bool { return others.Load() == messages }, 10*time.Second, time.Millisecond)
	assert.Zero(t, changed.Load())
}
