package engine

import (
	"context"
	"testing"
	"time"

	_ "github.com/GrimbiXcode/Go-RED/internal/nodes/catch"
	_ "github.com/GrimbiXcode/Go-RED/internal/nodes/linkcall"
	_ "github.com/GrimbiXcode/Go-RED/internal/nodes/linkin"
	_ "github.com/GrimbiXcode/Go-RED/internal/nodes/linkout"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Links across flows (links.go) and the link call node.

func linkTestEngine(t *testing.T) (*FlowEngine, *captureSinkNode, *captureSinkNode) {
	t.Helper()
	reg := registry.NewNodeRegistry()
	for _, typ := range []string{"link in", "link out", "link call", "catch"} {
		registerReal(t, reg, typ)
	}
	register(t, reg, "tag", oneInOneOut, tagNode)
	register(t, reg, "double", oneInOneOut, func() registry.Node {
		return funcNode{receive: func(_ context.Context, msg registry.Msg, out registry.Output) error {
			n, _ := msg["payload"].(int)
			msg["payload"] = n * 2
			out.Send(0, msg)
			return nil
		}}
	})
	sink := &captureSinkNode{}
	errs := &captureSinkNode{}
	registerSink(t, reg, "sink", sink)
	registerSink(t, reg, "errsink", errs)
	e := newTestEngine(reg)
	t.Cleanup(func() { e.Stop() })
	return e, sink, errs
}

func withConfig(flow *Flow, nodeID string, cfg map[string]any) {
	flow.Nodes[nodeID].Config = cfg
}

func TestLinks_OutDeliversToLinkInOfAnotherFlow(t *testing.T) {
	e, sink, _ := linkTestEngine(t)
	b := newFlow("b", map[string]string{"in": "link in", "end": "sink"}, wire("in", "output", "end"))
	require.NoError(t, e.Deploy(b))
	a := newFlow("a", map[string]string{"start": "tag", "out": "link out"}, wire("start", "output", "out"))
	withConfig(a, "out", map[string]any{"links": []any{"b:in"}})
	require.NoError(t, e.Deploy(a))

	require.NoError(t, e.InjectMessage("a", "start", registry.Msg{}))
	assert.Equal(t, "/start", sink.waitFor(t, 1)[0]["path"])
}

func TestLinks_CrossFlowTargetsOnlyTopLevelLinkIn(t *testing.T) {
	e, sink, _ := linkTestEngine(t)
	b := newFlow("b", map[string]string{"in": "link in", "plain": "tag", "end": "sink"},
		wire("in", "output", "end"), wire("plain", "output", "end"))
	require.NoError(t, e.Deploy(b))
	a := newFlow("a", map[string]string{"x": "tag"})
	require.NoError(t, e.Deploy(a))
	fr := runtimeOf(e, "a")

	assert.True(t, e.deliverLink(fr, fr.root, "b:in", registry.Msg{}))
	assert.False(t, e.deliverLink(fr, fr.root, "b:plain", registry.Msg{}), "only link in nodes are targets")
	assert.False(t, e.deliverLink(fr, fr.root, "missing:in", registry.Msg{}), "flow not running")
	sink.waitFor(t, 1)

	require.NoError(t, e.Undeploy("b"))
	assert.False(t, e.deliverLink(fr, fr.root, "b:in", registry.Msg{}), "undeployed flows are gone from the routes")
}

func TestLinks_FindLinkByNameAndID(t *testing.T) {
	e, _, _ := linkTestEngine(t)
	b := newFlow("b", map[string]string{"in": "link in", "dup1": "link in"})
	b.Nodes["in"].Name = "remote"
	b.Nodes["dup1"].Name = "dup"
	require.NoError(t, e.Deploy(b))
	a := newFlow("a", map[string]string{"local": "link in", "dup2": "link in"})
	a.Nodes["local"].Name = "here"
	a.Nodes["dup2"].Name = "dup"
	require.NoError(t, e.Deploy(a))
	fr := runtimeOf(e, "a")

	got, err := e.findLink(fr, fr.root, "here")
	require.NoError(t, err)
	assert.Equal(t, "local", got)
	got, err = e.findLink(fr, fr.root, "remote")
	require.NoError(t, err)
	assert.Equal(t, "b:in", got)
	got, err = e.findLink(fr, fr.root, "in")
	require.NoError(t, err)
	assert.Equal(t, "b:in", got, "IDs of other flows resolve too")
	got, err = e.findLink(fr, fr.root, "dup")
	require.NoError(t, err)
	assert.Equal(t, "dup2", got, "the own flow wins")
	_, err = e.findLink(fr, fr.root, "nope")
	assert.Error(t, err)
}

func TestLinks_CallReturnsAcrossFlows(t *testing.T) {
	e, sink, _ := linkTestEngine(t)
	lib := newFlow("lib", map[string]string{"in": "link in", "dbl": "double", "ret": "link out"},
		wire("in", "output", "dbl"), wire("dbl", "output", "ret"))
	withConfig(lib, "ret", map[string]any{"mode": "return"})
	require.NoError(t, e.Deploy(lib))

	a := newFlow("a", map[string]string{"start": "tag", "call": "link call", "end": "sink"},
		wire("start", "output", "call"), wire("call", "output", "end"))
	withConfig(a, "call", map[string]any{"links": []any{"lib:in"}, "timeout": 2.0})
	require.NoError(t, e.Deploy(a))

	require.NoError(t, e.InjectMessage("a", "start", registry.Msg{"payload": 21}))
	got := sink.waitFor(t, 1)[0]
	assert.Equal(t, 42, got["payload"])
	assert.NotContains(t, got, "_linkSource", "the call entry is popped on return")
}

func TestLinks_DynamicCallByName(t *testing.T) {
	e, sink, _ := linkTestEngine(t)
	lib := newFlow("lib", map[string]string{"in": "link in", "ret": "link out"}, wire("in", "output", "ret"))
	lib.Nodes["in"].Name = "echo"
	withConfig(lib, "ret", map[string]any{"mode": "return"})
	require.NoError(t, e.Deploy(lib))
	a := newFlow("a", map[string]string{"start": "tag", "call": "link call", "end": "sink"},
		wire("start", "output", "call"), wire("call", "output", "end"))
	withConfig(a, "call", map[string]any{"linkType": "dynamic"})
	require.NoError(t, e.Deploy(a))

	require.NoError(t, e.InjectMessage("a", "start", registry.Msg{"target": "echo"}))
	assert.Equal(t, "/start", sink.waitFor(t, 1)[0]["path"])
}

func TestLinks_CallTimeoutIsCatchable(t *testing.T) {
	e, sink, errs := linkTestEngine(t)
	lib := newFlow("lib", map[string]string{"in": "link in"}) // never returns
	require.NoError(t, e.Deploy(lib))
	a := newFlow("a", map[string]string{"start": "tag", "call": "link call", "end": "sink", "c": "catch", "errs": "errsink"},
		wire("start", "output", "call"), wire("call", "output", "end"), wire("c", "output", "errs"))
	withConfig(a, "call", map[string]any{"links": []any{"lib:in"}, "timeout": 0.05})
	require.NoError(t, e.Deploy(a))

	require.NoError(t, e.InjectMessage("a", "start", registry.Msg{"payload": "x"}))
	got := errs.waitFor(t, 1)[0]
	assert.Equal(t, "x", got["payload"])
	assert.NotContains(t, got, "_linkSource")
	errInfo, _ := got["error"].(map[string]any)
	assert.Contains(t, errInfo["message"], "timeout")
	time.Sleep(20 * time.Millisecond)
	assert.Zero(t, sink.receivedCount())
}
