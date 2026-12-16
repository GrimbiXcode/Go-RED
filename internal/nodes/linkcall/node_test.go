package linkcall

import (
	"testing"
	"time"

	"github.com/GrimbiXcode/Go-RED/internal/nodes/nodetest"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestNode_SetConfig(t *testing.T) {
	n := &Node{}
	require.NoError(t, n.SetConfig(map[string]any{"links": []any{"f:in"}, "timeout": 1.5}))
	assert.Equal(t, []string{"f:in"}, n.Links)
	assert.Equal(t, LinkStatic, n.LinkType)
	assert.Equal(t, 1500*time.Millisecond, n.Timeout)

	require.NoError(t, n.SetConfig(map[string]any{"links": "in"}))
	assert.Equal(t, []string{"in"}, n.Links, "a plain string is accepted")
	assert.Equal(t, DefaultTimeout, n.Timeout)

	assert.Error(t, n.SetConfig(map[string]any{"links": []any{"a", "b"}}))
	assert.Error(t, n.SetConfig(map[string]any{"linkType": "bogus"}))
	assert.Error(t, n.SetConfig(map[string]any{"timeout": -1.0}))
}

// call runs n with a runtime whose deliveries are recorded.
func call(t *testing.T, n *Node, msg registry.Msg, opts registry.RuntimeOptions) (*nodetest.Recorder, map[string]registry.Msg, error) {
	t.Helper()
	rec := &nodetest.Recorder{}
	delivered := map[string]registry.Msg{}
	if opts.Deliver == nil {
		opts.Deliver = func(id string, m registry.Msg) bool {
			delivered[id] = m
			return true
		}
	}
	opts.NodeID, opts.FlowID = "caller", "flow"
	rt := nodetest.Runtime(rec, opts)
	err := n.Receive(nodetest.Context(rt), msg, rec)
	return rec, delivered, err
}

func TestNode_CallAndReturn(t *testing.T) {
	n := &Node{Links: []string{"lib:in"}, Timeout: time.Second}
	rec, delivered, err := call(t, n, registry.Msg{"payload": 1}, registry.RuntimeOptions{})
	require.NoError(t, err)
	got := delivered["lib:in"]
	require.NotNil(t, got)
	stack := got[SourceKey].([]any)
	require.Len(t, stack, 1)
	assert.Equal(t, "caller", stack[0].(map[string]any)["id"])

	assert.Zero(t, rec.Len(), "nothing leaves before the return")
	assert.True(t, Return(got))
	assert.Equal(t, 1, rec.Len())
	assert.NotContains(t, rec.Last(), SourceKey)
	assert.False(t, Return(registry.Msg{}), "no call to return to")
}

func TestNode_NestedCallsReturnInOrder(t *testing.T) {
	outer := &Node{Links: []string{"a"}, Timeout: time.Second}
	inner := &Node{Links: []string{"b"}, Timeout: time.Second}
	recOuter, d1, err := call(t, outer, registry.Msg{}, registry.RuntimeOptions{})
	require.NoError(t, err)
	recInner, d2, err := call(t, inner, d1["a"], registry.RuntimeOptions{})
	require.NoError(t, err)
	msg := d2["b"]
	require.Len(t, msg[SourceKey], 2)

	require.True(t, Return(msg))
	assert.Equal(t, 1, recInner.Len())
	assert.Zero(t, recOuter.Len())
	require.True(t, Return(recInner.Last()))
	assert.Equal(t, 1, recOuter.Len())
}

func TestNode_TimeoutReportsError(t *testing.T) {
	errs := make(chan registry.Msg, 1)
	n := &Node{Links: []string{"in"}, Timeout: 20 * time.Millisecond}
	_, delivered, err := call(t, n, registry.Msg{"payload": "p"}, registry.RuntimeOptions{
		Error: func(err error, msg registry.Msg) {
			assert.ErrorIs(t, err, ErrTimeout)
			errs <- msg
		},
	})
	require.NoError(t, err)
	select {
	case msg := <-errs:
		assert.Equal(t, "p", msg["payload"])
		assert.NotContains(t, msg, SourceKey)
	case <-time.After(2 * time.Second):
		t.Fatal("no timeout error")
	}
	assert.False(t, Return(delivered["in"]), "a timed-out call cannot return any more")
}

func TestNode_UndeliverableTargetFails(t *testing.T) {
	n := &Node{Links: []string{"gone"}, Timeout: time.Second}
	_, _, err := call(t, n, registry.Msg{}, registry.RuntimeOptions{Deliver: func(string, registry.Msg) bool { return false }})
	assert.Error(t, err)
	mu.Lock()
	defer mu.Unlock()
	assert.Empty(t, pending, "the failed call is not left pending")
}

func TestNode_DynamicTarget(t *testing.T) {
	n := &Node{LinkType: LinkDynamic}
	opts := registry.RuntimeOptions{FindLink: func(name string) (string, error) { return "f:" + name, nil }}
	_, delivered, err := call(t, n, registry.Msg{"target": "x"}, opts)
	require.NoError(t, err)
	assert.Contains(t, delivered, "f:x")
	require.NoError(t, n.Close())

	_, _, err = call(t, n, registry.Msg{}, opts)
	assert.Error(t, err, "msg.target is required")
}

func TestNode_CloseDropsPendingCalls(t *testing.T) {
	n := &Node{Links: []string{"in"}, Timeout: 0}
	_, delivered, err := call(t, n, registry.Msg{}, registry.RuntimeOptions{})
	require.NoError(t, err)
	require.NoError(t, n.Close())
	assert.False(t, Return(delivered["in"]))
}
