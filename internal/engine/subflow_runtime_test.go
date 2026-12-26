package engine

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/GrimbiXcode/Go-RED/internal/registry"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Subflow expansion (scope.go) and the subflow registry (subflows.go).

// tagNode appends "<local node ID>" to msg.path and copies the
// environment variables named in msg.env into msg.seen.
func tagNode() registry.Node {
	return funcNode{receive: func(_ context.Context, msg registry.Msg, out registry.Output) error {
		rt := out.(*registry.NodeRuntime)
		path, _ := msg["path"].(string)
		msg["path"] = path + "/" + rt.NodeID
		if names, ok := msg["env"].([]string); ok {
			seen := map[string]string{}
			for _, name := range names {
				if v, ok := rt.Env(name); ok {
					seen[name] = v
				}
			}
			msg["seen"] = seen
		}
		out.Send(0, msg)
		return nil
	}}
}

// counterNode counts messages in its flow context and puts the count on
// the message.
func counterNode() registry.Node {
	return funcNode{receive: func(_ context.Context, msg registry.Msg, out registry.Output) error {
		rt := out.(*registry.NodeRuntime)
		n, _ := rt.FlowContext.Get("n")
		count, _ := n.(int)
		count++
		rt.FlowContext.Set("n", count)
		msg["count"] = count
		out.Send(0, msg)
		return nil
	}}
}

// failNode fails every message.
func failNode() registry.Node {
	return funcNode{receive: func(context.Context, registry.Msg, registry.Output) error {
		return errors.New("boom")
	}}
}

// catcher records the errors of its scope.
type catcher struct {
	only   string // the node to take errors of, "" for all
	mu     sync.Mutex
	events []registry.NodeErrorEvent
}

func (c *catcher) SetConfig(map[string]any) error { return nil }

// EagerlyReady makes Deploy wait for the subscription, as for a real
// Catch node; otherwise a message sent right after Deploy may fail before
// anyone listens.
func (c *catcher) EagerlyReady() {}
func (c *catcher) Start(ctx context.Context, out registry.Output) error {
	out.(*registry.NodeRuntime).OnError(func(evt registry.NodeErrorEvent) {
		if c.only != "" && c.only != evt.NodeID {
			return
		}
		evt.Handle(registry.Caught)
		c.mu.Lock()
		c.events = append(c.events, evt)
		c.mu.Unlock()
	})
	registry.SignalReady(ctx)
	return nil
}

func (c *catcher) got() []registry.NodeErrorEvent {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]registry.NodeErrorEvent(nil), c.events...)
}

func subflowTestEngine(t *testing.T) (*FlowEngine, *captureSinkNode) {
	t.Helper()
	reg := registry.NewNodeRegistry()
	sink := &captureSinkNode{}
	register(t, reg, "tag", oneInOneOut, tagNode)
	register(t, reg, "counter", oneInOneOut, counterNode)
	register(t, reg, "fail", sinkMeta, failNode)
	registerSink(t, reg, "sink", sink)
	e := newTestEngine(reg)
	t.Cleanup(func() { e.Stop() })
	return e, sink
}

// newTestSubflow builds a subflow from node id -> type and connections.
func newTestSubflow(id string, outputs int, nodes map[string]string, conns ...NodeConnection) *Subflow {
	sf := NewSubflow(id, id)
	sf.Outputs = make([]SubflowPort, outputs)
	for nodeID, typ := range nodes {
		sf.Nodes[nodeID] = &Node{ID: nodeID, Type: typ}
	}
	sf.Connections = append(sf.Connections, conns...)
	return sf
}

func TestSubflow_RoutesThroughInstance(t *testing.T) {
	e, sink := subflowTestEngine(t)
	_, err := e.CreateSubflow(newTestSubflow("sf", 1, map[string]string{"a": "tag", "b": "tag"},
		wire(SubflowInputNode, "", "a"), wire("a", "output", "b"),
		NodeConnection{SourceNode: "b", SourcePort: "output", TargetNode: SubflowOutputNode, TargetPort: "0"}))
	require.NoError(t, err)

	flow := newFlow("f", map[string]string{"start": "tag", "inst": "subflow:sf", "end": "sink"},
		wire("start", "output", "inst"), wire("inst", "0", "end"))
	require.NoError(t, e.Deploy(flow))

	fr := runtimeOf(e, "f")
	assert.Contains(t, fr.nodes(), "inst/a")
	assert.Contains(t, fr.nodes(), "inst/b")
	assert.NotContains(t, fr.nodes(), "inst", "instances are virtual")

	require.NoError(t, e.InjectMessage("f", "start", registry.Msg{}))
	assert.Equal(t, "/start/a/b", sink.waitFor(t, 1)[0]["path"], "inner nodes see their local IDs")
}

func TestSubflow_InputStraightToOutputAndVirtualLoops(t *testing.T) {
	e, sink := subflowTestEngine(t)
	_, err := e.CreateSubflow(newTestSubflow("pass", 1, nil,
		NodeConnection{SourceNode: SubflowInputNode, TargetNode: SubflowOutputNode, TargetPort: "0"}))
	require.NoError(t, err)

	// i1 -> i2 -> i1 is a loop of virtual nodes only; it must not hang
	// the planner, and the sink still gets the message once.
	flow := newFlow("f", map[string]string{"start": "tag", "i1": "subflow:pass", "i2": "subflow:pass", "end": "sink"},
		wire("start", "output", "i1"), wire("i1", "0", "i2"), wire("i2", "0", "i1"), wire("i2", "0", "end"))
	require.NoError(t, e.Deploy(flow))
	require.NoError(t, e.InjectMessage("f", "start", registry.Msg{}))
	sink.waitFor(t, 1)
	time.Sleep(20 * time.Millisecond)
	assert.Equal(t, 1, sink.receivedCount())
}

func TestSubflow_NestedInstancesHaveOwnFlowContext(t *testing.T) {
	e, sink := subflowTestEngine(t)
	_, err := e.CreateSubflow(newTestSubflow("inner", 1, map[string]string{"c": "counter"},
		wire(SubflowInputNode, "", "c"),
		NodeConnection{SourceNode: "c", SourcePort: "output", TargetNode: SubflowOutputNode, TargetPort: "0"}))
	require.NoError(t, err)
	_, err = e.CreateSubflow(newTestSubflow("outer", 1, map[string]string{"x": "subflow:inner"},
		wire(SubflowInputNode, "", "x"),
		NodeConnection{SourceNode: "x", SourcePort: "0", TargetNode: SubflowOutputNode, TargetPort: "0"}))
	require.NoError(t, err)

	flow := newFlow("f", map[string]string{"o1": "subflow:outer", "o2": "subflow:outer", "end": "sink"},
		wire("o1", "0", "end"), wire("o2", "0", "end"))
	require.NoError(t, e.Deploy(flow))
	assert.Contains(t, runtimeOf(e, "f").nodes(), "o1/x/c")

	require.Error(t, e.InjectMessage("f", "o1/x/c", registry.Msg{}), "inner nodes are not injectable from the editor")
	require.NoError(t, runtimeOfDeliver(e, "f", "o1/x/c"))
	require.NoError(t, runtimeOfDeliver(e, "f", "o1/x/c"))
	require.NoError(t, runtimeOfDeliver(e, "f", "o2/x/c"))
	counts := map[int]int{}
	for _, m := range sink.waitFor(t, 3) {
		counts[m["count"].(int)]++
	}
	assert.Equal(t, map[int]int{1: 2, 2: 1}, counts, "each instance counts on its own")
}

// runtimeOfDeliver hands a message to a node by full ID.
func runtimeOfDeliver(e *FlowEngine, flowID, fullID string) error {
	if !runtimeOf(e, flowID).deliver(fullID, registry.Msg{}, false) {
		return fmt.Errorf("deliver to %s failed", fullID)
	}
	return nil
}

func TestSubflow_EnvChain(t *testing.T) {
	e, sink := subflowTestEngine(t)
	t.Setenv("SUBFLOW_TEST_PROC", "process")
	sf := newTestSubflow("sf", 1, map[string]string{"n": "tag"},
		wire(SubflowInputNode, "", "n"),
		NodeConnection{SourceNode: "n", SourcePort: "output", TargetNode: SubflowOutputNode, TargetPort: "0"})
	sf.Env = []EnvVar{
		{Name: "COLOR", Value: "blue"},
		{Name: "SIZE", Value: "small"},
		{Name: "FROM_PARENT", Type: "env", Value: "OUTER"},
	}
	sf.Groups = map[string]*Group{"g": {ID: "g", Name: "inner group", Nodes: []string{"n"}, Env: []EnvVar{{Name: "SHAPE", Value: "round"}}}}
	_, err := e.CreateSubflow(sf)
	require.NoError(t, err)

	flow := newFlow("f", map[string]string{"inst": "subflow:sf", "end": "sink"}, wire("inst", "0", "end"))
	flow.Name = "Main"
	flow.Config.Environment = map[string]string{"OUTER": "flow", "COLOR": "flow-color"}
	flow.Nodes["inst"].Name = "my instance"
	flow.Nodes["inst"].Config = map[string]any{"env": []any{map[string]any{"name": "COLOR", "value": "green"}}}
	flow.Groups = map[string]*Group{"pg": {ID: "pg", Nodes: []string{"inst"}, Env: []EnvVar{{Name: "OUTER", Value: "group"}}}}
	require.NoError(t, e.Deploy(flow))

	names := []string{"COLOR", "SIZE", "FROM_PARENT", "SHAPE", "SUBFLOW_TEST_PROC",
		"NR_NODE_ID", "NR_NODE_PATH", "NR_GROUP_ID", "NR_GROUP_NAME", "NR_FLOW_ID", "NR_FLOW_NAME",
		"NR_SUBFLOW_ID", "NR_SUBFLOW_NAME", "NR_SUBFLOW_PATH"}
	require.True(t, runtimeOf(e, "f").deliver("inst/n", registry.Msg{"env": names}, false))
	seen := sink.waitFor(t, 1)[0]["seen"].(map[string]string)
	assert.Equal(t, map[string]string{
		"COLOR":             "green", // instance override over the subflow default
		"SIZE":              "small", // subflow default
		"FROM_PARENT":       "group", // "env" type resolved where the instance sits
		"SHAPE":             "round", // group inside the subflow
		"SUBFLOW_TEST_PROC": "process",
		"NR_NODE_ID":        "n",
		"NR_NODE_PATH":      "f/inst/n",
		"NR_GROUP_ID":       "g",
		"NR_GROUP_NAME":     "inner group",
		"NR_FLOW_ID":        "f",
		"NR_FLOW_NAME":      "Main",
		"NR_SUBFLOW_ID":     "inst",
		"NR_SUBFLOW_NAME":   "my instance",
		"NR_SUBFLOW_PATH":   "f/inst",
	}, seen)
}

func TestSubflow_ErrorsStayInScopeOrEscalate(t *testing.T) {
	reg := registry.NewNodeRegistry()
	rootCatch, innerCatch := &catcher{}, &catcher{}
	register(t, reg, "fail", sinkMeta, failNode)
	register(t, reg, "root-catch", registry.NodeMetadata{}, func() registry.Node { return rootCatch })
	register(t, reg, "inner-catch", registry.NodeMetadata{}, func() registry.Node { return innerCatch })
	e := newTestEngine(reg)
	defer e.Stop()

	_, err := e.CreateSubflow(newTestSubflow("bare", 0, map[string]string{"x": "fail"}, wire(SubflowInputNode, "", "x")))
	require.NoError(t, err)
	_, err = e.CreateSubflow(newTestSubflow("caught", 0, map[string]string{"x": "fail", "c": "inner-catch"}, wire(SubflowInputNode, "", "x")))
	require.NoError(t, err)

	flow := newFlow("f", map[string]string{"b": "subflow:bare", "k": "subflow:caught", "c": "root-catch"})
	require.NoError(t, e.Deploy(flow))
	fr := runtimeOf(e, "f")

	require.True(t, fr.deliver("b/x", registry.Msg{"n": 1}, false))
	require.Eventually(t, func() bool { return len(rootCatch.got()) == 1 }, 10*time.Second, time.Millisecond)
	evt := rootCatch.got()[0]
	assert.Equal(t, "b", evt.NodeID, "an uncaught error reaches the parent as the instance's error")
	assert.Equal(t, "subflow:bare", evt.NodeType)
	assert.Equal(t, 1, evt.Msg["n"])

	require.True(t, fr.deliver("k/x", registry.Msg{}, false))
	require.Eventually(t, func() bool { return len(innerCatch.got()) == 1 }, 10*time.Second, time.Millisecond)
	assert.Equal(t, "x", innerCatch.got()[0].NodeID)
	time.Sleep(20 * time.Millisecond)
	assert.Len(t, rootCatch.got(), 1, "a caught error does not escalate")
}

func TestSubflow_ErrorNobodyInItTakesEscalates(t *testing.T) {
	reg := registry.NewNodeRegistry()
	rootCatch, innerCatch := &catcher{}, &catcher{only: "y"}
	register(t, reg, "fail", sinkMeta, failNode)
	register(t, reg, "root-catch", registry.NodeMetadata{}, func() registry.Node { return rootCatch })
	register(t, reg, "inner-catch", registry.NodeMetadata{}, func() registry.Node { return innerCatch })
	e := newTestEngine(reg)
	defer e.Stop()
	_, err := e.CreateSubflow(newTestSubflow("sf", 0, map[string]string{"x": "fail", "y": "fail", "c": "inner-catch"}))
	require.NoError(t, err)
	require.NoError(t, e.Deploy(newFlow("f", map[string]string{"i": "subflow:sf", "c": "root-catch"})))
	fr := runtimeOf(e, "f")

	require.True(t, fr.deliver("i/x", registry.Msg{}, false))
	require.Eventually(t, func() bool { return len(rootCatch.got()) == 1 }, 10*time.Second, time.Millisecond)
	assert.Equal(t, "i", rootCatch.got()[0].NodeID)
	assert.Empty(t, innerCatch.got())
	require.True(t, fr.deliver("i/y", registry.Msg{}, false))
	require.Eventually(t, func() bool { return len(innerCatch.got()) == 1 }, 10*time.Second, time.Millisecond)
	assert.Len(t, rootCatch.got(), 1)
}

func TestSubflow_DisabledInstanceAndMissingSubflow(t *testing.T) {
	e, _ := subflowTestEngine(t)

	flow := newFlow("f", map[string]string{"inst": "subflow:nope", "end": "sink"}, wire("inst", "0", "end"))
	flow.Nodes["inst"].Disabled = true
	require.NoError(t, e.Deploy(flow), "a disabled instance is not expanded")

	flow = newFlow("g", map[string]string{"inst": "subflow:nope"})
	err := e.Deploy(flow)
	require.ErrorIs(t, err, ErrNodeInit)
	assert.Contains(t, err.Error(), "inst")
	assert.Contains(t, err.Error(), "subflow not found")
}

func TestSubflowRegistry_CRUDAndCycles(t *testing.T) {
	e, _ := subflowTestEngine(t)

	a, err := e.CreateSubflow(newTestSubflow("a", 1, nil))
	require.NoError(t, err)
	_, err = e.CreateSubflow(newTestSubflow("a", 1, nil))
	require.ErrorIs(t, err, ErrSubflowExists)
	_, err = e.CreateSubflow(newTestSubflow("bad/id", 1, nil))
	require.ErrorIs(t, err, ErrInvalidFlowID)
	_, err = e.CreateSubflow(&Subflow{})
	require.ErrorIs(t, err, ErrInvalidSubflow, "a name is required")

	_, err = e.CreateSubflow(newTestSubflow("b", 1, map[string]string{"x": "subflow:a"}))
	require.NoError(t, err)

	// a placing b would make a contain itself through b.
	_, err = e.UpdateSubflow("a", func(sf *Subflow) error {
		sf.Nodes["y"] = &Node{ID: "y", Type: "subflow:b"}
		return nil
	})
	require.ErrorIs(t, err, ErrInvalidSubflow)
	got, err := e.GetSubflow("a")
	require.NoError(t, err)
	assert.Empty(t, got.Nodes, "a failed update changes nothing")

	_, err = e.UpdateSubflow("a", func(sf *Subflow) error {
		sf.Nodes["self"] = &Node{ID: "self", Type: "subflow:a"}
		return nil
	})
	require.ErrorIs(t, err, ErrInvalidSubflow)

	require.ErrorIs(t, e.DeleteSubflow("a"), ErrSubflowInUse, "b places a")
	require.NoError(t, e.DeleteSubflow("b"))
	require.NoError(t, e.DeleteSubflow("a"))
	require.ErrorIs(t, e.DeleteSubflow("a"), ErrSubflowNotFound)
	assert.Empty(t, e.GetAllSubflows())
	assert.Equal(t, a.ID, "a")
}

func TestSubflowRegistry_UpdateMarksFlowsAndKeepsRunningSnapshot(t *testing.T) {
	e, sink := subflowTestEngine(t)
	_, err := e.CreateSubflow(newTestSubflow("sf", 1, map[string]string{"a": "tag"},
		wire(SubflowInputNode, "", "a"),
		NodeConnection{SourceNode: "a", SourcePort: "output", TargetNode: SubflowOutputNode, TargetPort: "0"}))
	require.NoError(t, err)
	flow := newFlow("f", map[string]string{"inst": "subflow:sf", "end": "sink"}, wire("inst", "0", "end"))
	require.NoError(t, e.Deploy(flow))
	before, _ := e.GetFlow("f")

	time.Sleep(2 * time.Millisecond)
	_, err = e.UpdateSubflow("sf", func(sf *Subflow) error {
		sf.Nodes["a2"] = &Node{ID: "a2", Type: "tag"}
		sf.Connections = []NodeConnection{
			wire(SubflowInputNode, "", "a"), wire("a", "output", "a2"),
			{SourceNode: "a2", SourcePort: "output", TargetNode: SubflowOutputNode, TargetPort: "0"},
		}
		return nil
	})
	require.NoError(t, err)
	after, _ := e.GetFlow("f")
	assert.True(t, after.UpdatedAt.After(before.UpdatedAt), "the flow has undeployed changes")
	assert.True(t, after.UpdatedAt.After(after.DeployedAt))

	require.True(t, runtimeOf(e, "f").deliver("inst/a", registry.Msg{}, false))
	assert.Equal(t, "/a", sink.waitFor(t, 1)[0]["path"], "the running flow keeps its snapshot")

	require.NoError(t, e.DeployFlow("f"))
	require.True(t, runtimeOf(e, "f").deliver("inst/a", registry.Msg{}, false))
	assert.True(t, strings.HasSuffix(sink.waitFor(t, 2)[1]["path"].(string), "/a/a2"))
}

func TestSubflow_ContextSurvivesRedeployAndGoesWithTheInstance(t *testing.T) {
	e, sink := subflowTestEngine(t)
	_, err := e.CreateSubflow(newTestSubflow("sf", 1, map[string]string{"c": "counter"},
		wire(SubflowInputNode, "", "c"),
		NodeConnection{SourceNode: "c", SourcePort: "output", TargetNode: SubflowOutputNode, TargetPort: "0"}))
	require.NoError(t, err)

	flow := newFlow("f", map[string]string{"i1": "subflow:sf", "i2": "subflow:sf", "end": "sink"},
		wire("i1", "0", "end"), wire("i2", "0", "end"))
	require.NoError(t, e.Deploy(flow))
	require.NoError(t, runtimeOfDeliver(e, "f", "i1/c"))
	sink.waitFor(t, 1)
	storage := e.contextStorage("")
	storage.Open(ContextScopeNode, nodeContextID("f", "i2/c")).Set("k", 1)

	// A redeploy keeps both instances' contexts: the counter goes on.
	require.NoError(t, e.Deploy(flow))
	require.NoError(t, runtimeOfDeliver(e, "f", "i1/c"))
	assert.Equal(t, 2, sink.waitFor(t, 2)[1]["count"], "the instance flow context survives a redeploy")

	// Removing i2 removes its node and flow contexts, i1 keeps its own.
	storage.Open(ContextScopeFlow, "f/i2").Set("n", 5)
	smaller := newFlow("f", map[string]string{"i1": "subflow:sf", "end": "sink"}, wire("i1", "0", "end"))
	require.NoError(t, e.Deploy(smaller))
	assert.Empty(t, storage.Open(ContextScopeNode, nodeContextID("f", "i2/c")).Keys())
	assert.Empty(t, storage.Open(ContextScopeFlow, "f/i2").Keys())
	n, _ := storage.Open(ContextScopeFlow, "f/i1").Get("n")
	assert.Equal(t, 2, n)

	require.NoError(t, e.DeleteFlow("f"))
	assert.Empty(t, storage.Open(ContextScopeFlow, "f/i1").Keys(), "deleting the flow removes instance contexts")
}
