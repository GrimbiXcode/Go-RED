package engine

import (
	"testing"

	"github.com/GrimbiXcode/Go-RED/internal/registry"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func hotFlow(id, ref string) *Flow {
	f := userFlow(id, ref)
	f.Config.RunOnReserve = true
	return f
}

func TestReserve_HotFlowsRunOnWithTheirSharedNodes(t *testing.T) {
	e, sink := passiveEngine(t)
	via := conn("a", "outer")
	via.Config["via"] = "b"
	setShared(t, e, via, conn("b", "inner"), conn("c", "cold"))
	require.NoError(t, e.Deploy(userFlow("cold", "c")))
	require.NoError(t, e.Deploy(userFlow("both", "a")))
	require.NoError(t, e.Deploy(hotFlow("hot", "a")))
	before, cold := ask(t, e, sink, "hot"), ask(t, e, sink, "cold")

	for range 2 {
		e.Fence()
		assert.Equal(t, before["n"], ask(t, e, sink, "hot")["n"], "a fence does not reach it")
		e.SetPassive(true, nil)
		assert.Equal(t, before["n"], ask(t, e, sink, "hot")["n"], "the same connection")
		assert.ErrorIs(t, e.InjectMessage("cold", "u", nil), ErrPassive)
		assert.ErrorIs(t, e.InjectMessage("both", "u", nil), ErrPassive)
		shared := e.active[SharedFlowID].nodes()
		assert.True(t, shared["a"].hot && shared["b"].hot && !shared["c"].hot)

		e.SetPassive(false, nil)
		assert.Equal(t, before["n"], ask(t, e, sink, "hot")["n"])
		assert.Equal(t, before["n"], ask(t, e, sink, "both")["n"])
		assert.NotEqual(t, cold["n"], ask(t, e, sink, "cold")["n"], "that one was closed")
	}
}

func TestReserve_DeployOnTheReserve(t *testing.T) {
	e, sink := passiveEngine(t)
	e.SetPassive(true, nil)
	setShared(t, e, conn("c", "one"), conn("d", "two"))
	require.NoError(t, e.Deploy(userFlow("cold", "c")))
	require.NoError(t, e.Deploy(hotFlow("hot", "c")))
	assert.Equal(t, "one", ask(t, e, sink, "hot")["conn"], "the node it needs was prepared only")

	_, err := e.UpdateFlow("hot", func(f *Flow) error { f.Nodes["u"].Config = map[string]any{"conn": "d"}; return nil })
	require.NoError(t, err)
	require.NoError(t, e.DeployFlowMode("hot", DeployNodes))
	assert.Equal(t, "two", ask(t, e, sink, "hot")["conn"])

	_, err = e.UpdateFlow("hot", func(f *Flow) error { f.Config.RunOnReserve = false; return nil })
	require.NoError(t, err)
	require.NoError(t, e.DeployFlowMode("hot", DeployNodes))
	assert.ErrorIs(t, e.InjectMessage("hot", "u", nil), ErrPassive, "it is not to run here any more")
	e.SetPassive(false, nil)
	assert.Equal(t, "two", ask(t, e, sink, "hot")["conn"])
	assert.Equal(t, "one", ask(t, e, sink, "cold")["conn"])
}

func TestReserve_StartsHotFlows(t *testing.T) {
	store := newMemoryFlowStore()
	e, sink := passiveEngine(t)
	e.SetFlowStore(store)
	setShared(t, e, conn("c", "one"))
	require.NoError(t, e.Deploy(hotFlow("hot", "c")))
	require.NoError(t, e.Deploy(userFlow("cold", "c")))
	ask(t, e, sink, "hot")
	require.NoError(t, e.Stop())

	next, sink := passiveEngine(t)
	next.SetFlowStore(store)
	next.SetPassive(true, nil)
	require.NoError(t, next.LoadAllFlows())
	first := ask(t, next, sink, "hot")
	assert.Equal(t, "one", first["conn"])
	assert.EqualValues(t, 1, first["n"], "the shared node starts once")
	assert.ErrorIs(t, next.InjectMessage("cold", "u", nil), ErrPassive)
}

func TestReserve_LinksDoNotReachWaitingFlows(t *testing.T) {
	e, sink := passiveEngine(t)
	register(t, e.registry, LinkInType, oneInOneOut, passthrough)
	target := newFlow("target", map[string]string{"in": LinkInType, "end": "sink"}, wire("in", "output", "end"))
	require.NoError(t, e.Deploy(target))
	require.NoError(t, e.Deploy(hotFlow("hot", "")))
	hot := e.active["hot"]
	assert.True(t, e.deliverLink(hot, hot.root, "target:in", registry.Msg{}))
	sink.waitFor(t, 1)
	e.SetPassive(true, nil)
	assert.False(t, e.deliverLink(hot, hot.root, "target:in", registry.Msg{}))
	_, err := e.findLink(hot, hot.root, "target:in")
	assert.Error(t, err)
	silent(t, sink)
	e.SetPassive(false, nil)
	assert.True(t, e.deliverLink(hot, hot.root, "target:in", registry.Msg{}))
}

func TestReserve_Leads(t *testing.T) {
	e, _ := passiveEngine(t)
	assert.True(t, e.leads())
	lease := true
	e.config.Leads = func() bool { return lease }
	assert.True(t, e.leads())
	lease = false
	assert.False(t, e.leads(), "the lease ran out")
	lease = true
	e.Fence()
	assert.False(t, e.leads())
	e.SetPassive(true, nil)
	assert.False(t, e.leads())
	e.SetPassive(false, nil)
	assert.True(t, e.leads())
}
