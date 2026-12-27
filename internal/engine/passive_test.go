package engine

import (
	"context"
	"testing"
	"time"

	"github.com/GrimbiXcode/Go-RED/internal/registry"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// tickNode sends all the time.
type tickNode struct{}

func (tickNode) SetConfig(map[string]any) error { return nil }
func (tickNode) Start(ctx context.Context, out registry.Output) error {
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(time.Millisecond):
			out.Send(0, registry.Msg{"tick": true})
		}
	}
}

func tickFlow(id string) *Flow {
	return newFlow(id, map[string]string{"t": "tick", "end": "sink"}, wire("t", "output", "end"))
}

func passiveEngine(t *testing.T) (*FlowEngine, *captureSinkNode) {
	e, sink, reg := sharedEngine(t)
	register(t, reg, "tick", registry.NodeMetadata{Outputs: []registry.Port{{ID: "output"}}}, func() registry.Node { return tickNode{} })
	return e, sink
}

func silent(t *testing.T, sink *captureSinkNode) {
	t.Helper()
	n := sink.receivedCount()
	time.Sleep(30 * time.Millisecond)
	assert.Equal(t, n, sink.receivedCount(), "nothing runs")
}

func TestPassive_StopsAndStartsEverything(t *testing.T) {
	e, sink := passiveEngine(t)
	setShared(t, e, conn("c", "one"))
	require.NoError(t, e.Deploy(userFlow("f", "c")))
	require.NoError(t, e.Deploy(tickFlow("t")))
	require.NoError(t, e.AddFlow(tickFlow("draft")))
	sink.waitFor(t, 3)

	e.SetPassive(true, nil)
	assert.True(t, e.Passive())
	silent(t, sink)
	assert.ErrorIs(t, e.InjectMessage("f", "u", nil), ErrPassive)
	assert.True(t, e.IsDeployed("f"), "it would run")

	e.SetPassive(false, nil)
	assert.False(t, e.Passive())
	sink.waitFor(t, sink.receivedCount()+3)
	require.NoError(t, e.Undeploy("t"))
	assert.Equal(t, "one", ask(t, e, sink, "f")["conn"])
	assert.False(t, e.IsDeployed("draft"))
}

func TestPassive_DeploysWithoutStarting(t *testing.T) {
	e, sink := passiveEngine(t)
	e.SetPassive(true, nil)
	setShared(t, e, conn("c", "one"))
	require.NoError(t, e.Deploy(userFlow("f", "c")))
	require.NoError(t, e.Deploy(tickFlow("t")))
	_, err := e.UpdateFlow("t", func(f *Flow) error { f.Nodes["t"].Name = "clock"; return nil })
	require.NoError(t, err)
	require.NoError(t, e.DeployFlowMode("t", DeployNodes), "a deploy of changed nodes")
	setShared(t, e, conn("c", "two"))
	require.NoError(t, e.DeployFlowMode(SharedFlowID, DeployNodes))
	setShared(t, e, conn("bad", "fail"))
	assert.ErrorIs(t, e.DeployFlowMode(SharedFlowID, DeployNodes), ErrNodeInit, "settings are checked")
	silent(t, sink)
	flow, err := e.GetFlow("t")
	require.NoError(t, err)
	assert.Equal(t, FlowStatusActive, flow.Status)

	e.SetPassive(false, nil)
	sink.waitFor(t, 3)
	require.NoError(t, e.Undeploy("t"))
	assert.Equal(t, "two", ask(t, e, sink, "f")["conn"])
}

func TestPassive_FenceEndsNodesDuringADeploy(t *testing.T) {
	e, sink := passiveEngine(t)
	require.NoError(t, e.Deploy(tickFlow("t")))
	sink.waitFor(t, 1)
	e.mu.Lock() // as a deploy that takes long
	e.Fence()
	time.Sleep(20 * time.Millisecond)
	silent(t, sink)
	e.mu.Unlock()
	e.SetPassive(true, nil)
	silent(t, sink)
	e.SetPassive(false, nil)
	sink.waitFor(t, sink.receivedCount()+3)

	e.SetPassive(true, nil)
	e.Fence() // also when nothing runs
	e.SetPassive(false, nil)
	sink.waitFor(t, sink.receivedCount()+3)
}

func TestPassive_AStartCanBeBrokenOff(t *testing.T) {
	e, sink := passiveEngine(t)
	require.NoError(t, e.Deploy(tickFlow("t")))
	e.SetPassive(true, nil)
	e.SetPassive(false, func() bool { return false })
	silent(t, sink)
	e.SetPassive(true, nil)
	e.SetPassive(false, func() bool { return true })
	sink.waitFor(t, sink.receivedCount()+3)
}

func TestPassive_LoadedFlowsWait(t *testing.T) {
	e, _ := passiveEngine(t)
	store := newMemoryFlowStore()
	e.SetFlowStore(store)
	require.NoError(t, e.Deploy(tickFlow("t")))
	require.NoError(t, e.Stop())

	next, sink := passiveEngine(t)
	next.SetFlowStore(store)
	next.SetPassive(true, nil)
	require.NoError(t, next.LoadAllFlows())
	silent(t, sink)
	next.SetPassive(false, nil)
	sink.waitFor(t, 3)
}

func TestFingerprints(t *testing.T) {
	a, _ := passiveEngine(t)
	b, _ := passiveEngine(t)
	for i, e := range []*FlowEngine{a, b} {
		c := conn("c", "one")
		c.Config["password"] = []string{"x", "y"}[i]
		setShared(t, e, c, conn("other", []string{"x", "y"}[i]))
		require.NoError(t, e.Deploy(userFlow("f", "c")))
	}
	b.SetPassive(true, nil)
	assert.Len(t, a.Fingerprints(), 1)
	assert.Equal(t, a.Fingerprints(), b.Fingerprints(), "secrets and what is not used do not matter")

	before := b.Fingerprints()["f"]
	setShared(t, b, conn("c", "two"))
	assert.Equal(t, before, b.Fingerprints()["f"], "a draft does not count")
	require.NoError(t, b.DeployFlow("f"))
	changed := b.Fingerprints()["f"]
	assert.NotEqual(t, before, changed)
	_, err := b.UpdateFlow("f", func(f *Flow) error { f.Nodes["u"].Name = "x"; return nil })
	require.NoError(t, err)
	require.NoError(t, b.DeployFlow("f"))
	assert.NotEqual(t, changed, b.Fingerprints()["f"])
}
