package batch

import (
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/GrimbiXcode/Go-RED/internal/nodes/nodetest"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestNode_SetConfig(t *testing.T) {
	n := &Node{}
	require.NoError(t, n.SetConfig(map[string]interface{}{"mode": "interval", "count": float64(5), "intervalMs": float64(2000)}))
	assert.Equal(t, "interval", n.Mode)
	assert.Equal(t, 5, n.Count)
	assert.Equal(t, int64(2000), n.IntervalMs)
}

func TestNode_SetConfig_Defaults(t *testing.T) {
	n := &Node{}
	require.NoError(t, n.SetConfig(map[string]interface{}{}))
	assert.Equal(t, "count", n.Mode)
	assert.Equal(t, 10, n.Count)
}

func TestNode_SetConfig_RejectsInvalid(t *testing.T) {
	assert.Error(t, (&Node{}).SetConfig(map[string]interface{}{"mode": "bogus"}))
}

func TestNode_Validate(t *testing.T) {
	assert.Error(t, (&Node{Mode: "bogus"}).Validate())
	assert.Error(t, (&Node{Count: -1}).Validate())
	assert.Error(t, (&Node{IntervalMs: -1}).Validate())
	assert.NoError(t, (&Node{Mode: "count", Count: 1}).Validate())
}

func TestNode_Receive_CountMode(t *testing.T) {
	n := &Node{Mode: "count", Count: 3}

	out, err := nodetest.Single(t, nil, n, registry.Msg{"payload": "a"})
	require.NoError(t, err)
	assert.Nil(t, out)

	out, err = nodetest.Single(t, nil, n, registry.Msg{"payload": "b"})
	require.NoError(t, err)
	assert.Nil(t, out)

	out, err = nodetest.Single(t, nil, n, registry.Msg{"payload": "c"})
	require.NoError(t, err)
	require.NotNil(t, out)
	assert.Equal(t, []interface{}{"a", "b", "c"}, out["payload"])
}

func TestNode_Receive_CountMode_BufferResetsAfterFlush(t *testing.T) {
	n := &Node{Mode: "count", Count: 1}

	first, err := nodetest.Single(t, nil, n, registry.Msg{"payload": "a"})
	require.NoError(t, err)
	assert.Equal(t, []interface{}{"a"}, first["payload"])

	second, err := nodetest.Single(t, nil, n, registry.Msg{"payload": "b"})
	require.NoError(t, err)
	assert.Equal(t, []interface{}{"b"}, second["payload"], "the new batch should not include messages from the previous one")
}

func TestNode_Receive_IntervalMode_NeverSendsImmediately(t *testing.T) {
	n := &Node{Mode: "interval", IntervalMs: 1000}
	rec, err := nodetest.Run(nil, n, registry.Msg{"payload": "a"})
	require.NoError(t, err)
	assert.Zero(t, rec.Len())

	n.mu.Lock()
	assert.Len(t, n.buffer, 1)
	n.mu.Unlock()
}

func TestNode_Start_IntervalMode_FlushesOnSchedule(t *testing.T) {
	n := &Node{Mode: "interval", IntervalMs: 10}
	_, _ = nodetest.Run(nil, n, registry.Msg{"payload": "a"})
	_, _ = nodetest.Run(nil, n, registry.Msg{"payload": "b"})

	rec := &nodetest.Recorder{}
	stop := nodetest.Start(t, n, nil, rec)
	sent := rec.WaitFor(t, 1, time.Second)
	stop()

	assert.Equal(t, 0, sent[0].Port)
	assert.Equal(t, []interface{}{"a", "b"}, sent[0].Msg["payload"])
}

func TestNode_Start_IntervalMode_SkipsEmptyBuffer(t *testing.T) {
	n := &Node{Mode: "interval", IntervalMs: 10}
	rec := &nodetest.Recorder{}
	stop := nodetest.Start(t, n, nil, rec)

	time.Sleep(30 * time.Millisecond) // several ticks with nothing buffered
	stop()
	assert.Zero(t, rec.Len(), "an empty buffer should not produce a flush")
}

func TestNode_Start_CountMode_ReturnsOnCancelWithoutFlushing(t *testing.T) {
	n := &Node{Mode: "count", Count: 10}
	rec := &nodetest.Recorder{}
	stop := nodetest.Start(t, n, nil, rec)
	stop()
	assert.Zero(t, rec.Len())
}

func TestNode_Receive_ConcurrentAccessIsSafe(t *testing.T) {
	n := &Node{Mode: "count", Count: 1000000} // large enough to never flush during the test
	var wg sync.WaitGroup
	for i := 0; i < 50; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			_, _ = nodetest.Run(nil, n, registry.Msg{"payload": i})
		}(i)
	}
	wg.Wait()

	n.mu.Lock()
	assert.Len(t, n.buffer, 50)
	n.mu.Unlock()
}

func TestOverlap(t *testing.T) {
	n := &Node{}
	require.NoError(t, n.SetConfig(map[string]any{"count": 3.0, "overlap": 2.0}))
	var got []any
	for i := range 5 {
		out, err := nodetest.Single(t, nil, n, registry.Msg{"payload": map[string]any{"i": i}})
		require.NoError(t, err)
		if out == nil {
			continue
		}
		var batch []int
		for _, p := range out["payload"].([]any) {
			batch = append(batch, p.(map[string]any)["i"].(int))
			p.(map[string]any)["i"] = -1 // the flow changes what it got
		}
		got = append(got, batch)
	}
	assert.Equal(t, []any{[]int{0, 1, 2}, []int{1, 2, 3}, []int{2, 3, 4}}, got)
	assert.ErrorContains(t, n.SetConfig(map[string]any{"count": 3.0, "overlap": 3.0}), "cannot begin with 3")
	assert.Error(t, n.SetConfig(map[string]any{"mode": "interval", "windowMs": -1.0}))
	assert.NoError(t, n.SetConfig(map[string]any{"mode": "interval", "count": 1.0, "overlap": 5.0}))
}

func TestWindow(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		n := &Node{}
		require.NoError(t, n.SetConfig(map[string]any{"mode": "interval", "intervalMs": 1000.0, "windowMs": 3000.0}))
		rec := &nodetest.Recorder{}
		stop := nodetest.Start(t, n, nil, rec)
		time.Sleep(500 * time.Millisecond)
		for i := range 3 {
			require.NoError(t, n.Receive(t.Context(), registry.Msg{"payload": i}, rec))
			time.Sleep(time.Second)
		}
		time.Sleep(5 * time.Second)
		var got []any
		for _, m := range rec.All() {
			got = append(got, m.Msg["payload"])
		}
		assert.Equal(t, []any{[]any{0}, []any{0, 1}, []any{0, 1, 2}, []any{1, 2}, []any{2}}, got)
		stop()
	})
}
