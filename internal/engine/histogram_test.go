package engine

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

func TestHistogram(t *testing.T) {
	var h histogram
	for _, d := range []time.Duration{0, 100 * time.Microsecond, 100*time.Microsecond + 1, 30 * time.Second, time.Minute} {
		h.add(d)
	}
	r := h.read()
	assert.Equal(t, [9]uint64{2, 1, 0, 0, 0, 0, 0, 1, 1}, r.Counts)
	assert.Equal(t, 90*time.Second+200*time.Microsecond+1, r.Sum)
}

// laterNode answers after Receive returned, or fails at once.
type laterNode struct{ registry.Node }

func (laterNode) SetConfig(map[string]any) error { return nil }
func (laterNode) Receive(ctx context.Context, msg registry.Msg, _ registry.Output) error {
	if msg["fail"] == true {
		return errors.New("failed")
	}
	done := registry.Defer(ctx)
	time.AfterFunc(60*time.Millisecond, func() { done(nil) })
	return nil
}

// The time counts until the node is done, not until Receive returns.
func TestRuntimeOfNodes(t *testing.T) {
	reg := registry.NewNodeRegistry()
	register(t, reg, "slow", registry.NodeMetadata{Inputs: []registry.Port{{ID: "input"}}}, func() registry.Node { return laterNode{} })
	e := newTestEngine(reg)
	t.Cleanup(func() { e.Stop() })
	require.NoError(t, e.AddFlow(newFlow("f", map[string]string{"n": "slow"})))
	require.NoError(t, e.DeployFlow("f"))
	require.NoError(t, e.InjectMessage("f", "n", map[string]any{}))
	require.NoError(t, e.InjectMessage("f", "n", map[string]any{"fail": true}))
	var r Runtimes
	require.Eventually(t, func() bool {
		r = e.NodeStats()[0].Runtime
		var n uint64
		for _, c := range r.Counts {
			n += c
		}
		return n == 2
	}, 2*time.Second, 5*time.Millisecond)
	assert.GreaterOrEqual(t, r.Sum, 60*time.Millisecond)
	assert.Zero(t, r.Counts[3], "60 ms are more than 50 ms")
}
