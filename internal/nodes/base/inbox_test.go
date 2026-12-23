package base_test

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/GrimbiXcode/Go-RED/internal/nodes/base"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/nodetest"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestInbox(t *testing.T) {
	var lost, done atomic.Int64
	rt := registry.NewNodeRuntime(registry.RuntimeOptions{Lost: func(n int) { lost.Add(int64(n)) }})
	in, out := base.NewInbox(rt), nodetest.NewFullFlow()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go in.Run(ctx, out)

	put := func(n int) { in.Put(registry.Msg{"n": n}, func() { done.Add(1) }) }
	for i := range 500 {
		put(i)
	}
	time.Sleep(20 * time.Millisecond)
	assert.Zero(t, done.Load(), "nothing is acknowledged before the flow took it")

	out.Open()
	for i, s := range out.WaitFor(t, 500, 2*time.Second) {
		require.Equal(t, i, s.Msg["n"])
	}
	require.Eventually(t, func() bool { return done.Load() == 500 }, time.Second, time.Millisecond)
	assert.Zero(t, lost.Load())
}

func TestInbox_FullAndStopped(t *testing.T) {
	var lost, done atomic.Int64
	rt := registry.NewNodeRuntime(registry.RuntimeOptions{Lost: func(n int) { lost.Add(int64(n)) }})
	in := base.NewInbox(rt)
	for range 1003 {
		in.Put(registry.Msg{}, func() { done.Add(1) })
	}
	assert.EqualValues(t, 3, lost.Load(), "Put does not wait")
	assert.EqualValues(t, 3, done.Load())

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	in.Run(ctx, nodetest.NewFullFlow())
	assert.EqualValues(t, 1003, lost.Load())
	assert.EqualValues(t, 1003, done.Load(), "the sender does not keep them as open")
}
