package engine

import (
	"context"
	"errors"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/GrimbiXcode/Go-RED/internal/registry"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// connNode is a config node; secret is its password, via another config node
// it uses.
type connNode struct {
	n      int64
	tag    string
	via    string
	closed atomic.Bool
}

func (c *connNode) SetConfig(cfg map[string]any) error {
	c.tag, _ = cfg["tag"].(string)
	c.via, _ = cfg["via"].(string)
	if c.tag == "fail" {
		return errors.New("bad tag")
	}
	return nil
}

func (c *connNode) Open(rt *registry.NodeRuntime) error {
	if c.via != "" {
		if other, ok := rt.GetNode(c.via); ok {
			c.tag += "+" + other.(*connNode).tag
		}
	}
	return nil
}

func (c *connNode) Close() error { c.closed.Store(true); return nil }

// useNode looks its connection up when it starts and says which one it has.
type useNode struct {
	conn  string
	found atomic.Pointer[connNode]
	ready chan struct{}
}

func (u *useNode) SetConfig(cfg map[string]any) error {
	u.conn, _ = cfg["conn"].(string)
	u.ready = make(chan struct{})
	return nil
}

func (u *useNode) Start(ctx context.Context, _ registry.Output) error {
	rt, _ := registry.RuntimeFromContext(ctx)
	if n, ok := rt.GetNode(u.conn); ok {
		u.found.Store(n.(*connNode))
	}
	close(u.ready)
	<-ctx.Done()
	return nil
}

func (u *useNode) Receive(_ context.Context, msg registry.Msg, out registry.Output) error {
	<-u.ready
	msg["conn"], msg["closed"] = "none", false
	if c := u.found.Load(); c != nil {
		msg["conn"], msg["n"], msg["closed"] = c.tag, c.n, c.closed.Load()
	}
	out.Send(0, msg)
	return nil
}

func sharedEngine(t *testing.T) (*FlowEngine, *captureSinkNode, *registry.NodeRegistry) {
	t.Helper()
	reg := registry.NewNodeRegistry()
	var conns atomic.Int64
	require.NoError(t, reg.RegisterFactory("conn", func() registry.Node { return &connNode{n: conns.Add(1)} }, registry.NodeMetadata{
		ID: "conn", Type: "conn", Name: "conn", Category: ConfigCategory,
		ConfigSchema: registry.Schema{Properties: map[string]registry.Property{
			"tag": {Type: "string"}, "via": {Type: "string"}, "password": {Type: "string", Widget: registry.WidgetCredential},
		}},
	}))
	register(t, reg, "use", oneInOneOut, func() registry.Node { return &useNode{} })
	sink := &captureSinkNode{}
	registerSink(t, reg, "sink", sink)
	e := newTestEngine(reg)
	t.Cleanup(func() { _ = e.Stop() })
	return e, sink, reg
}

func conn(id, tag string) *Node {
	return &Node{ID: id, Type: "conn", Config: map[string]any{"tag": tag}}
}

// userFlow is "u" -> sink, u using the config node ref.
func userFlow(id, ref string) *Flow {
	f := newFlow(id, map[string]string{"u": "use", "end": "sink"}, wire("u", "output", "end"))
	f.Nodes["u"].Config = map[string]any{"conn": ref}
	return f
}

func setShared(t *testing.T, e *FlowEngine, nodes ...*Node) {
	t.Helper()
	_, err := e.UpdateFlow(SharedFlowID, func(f *Flow) error {
		for _, n := range nodes {
			f.Nodes[n.ID] = n
		}
		return nil
	})
	require.NoError(t, err)
}

// ask sends a message through a flow and returns what its user node has.
func ask(t *testing.T, e *FlowEngine, sink *captureSinkNode, flow string) registry.Msg {
	t.Helper()
	n := len(sink.all())
	require.NoError(t, e.InjectMessage(flow, "u", registry.Msg{}))
	msg := sink.waitFor(t, n+1)[n]
	assert.Equal(t, false, msg["closed"], "the connection is in use")
	return msg
}

func TestShared_SeveralFlowsUseOneConnection(t *testing.T) {
	e, sink, _ := sharedEngine(t)
	setShared(t, e, conn("c", "one"))
	require.NoError(t, e.Deploy(userFlow("f", "c")))
	require.NoError(t, e.Deploy(userFlow("g", "c")))
	a, b := ask(t, e, sink, "f"), ask(t, e, sink, "g")
	assert.Equal(t, "one", a["conn"])
	assert.Equal(t, a["n"], b["n"], "the same instance")

	require.NoError(t, e.Undeploy("f"))
	assert.Equal(t, a["n"], ask(t, e, sink, "g")["n"], "it goes on for the other")
}

func TestShared_AnEditRunsWithTheNextDeployForEveryUser(t *testing.T) {
	for name, deploy := range map[string]func(*FlowEngine) error{
		"a flow":           func(e *FlowEngine) error { return e.DeployFlow("f") },
		"changed nodes":    func(e *FlowEngine) error { return e.DeployFlowMode("f", DeployNodes) },
		"the shared nodes": func(e *FlowEngine) error { return e.DeployFlowMode(SharedFlowID, DeployNodes) },
	} {
		t.Run(name, func(t *testing.T) {
			e, sink, _ := sharedEngine(t)
			setShared(t, e, conn("c", "one"), conn("d", "other"))
			require.NoError(t, e.Deploy(userFlow("f", "c")))
			require.NoError(t, e.Deploy(userFlow("g", "c")))
			require.NoError(t, e.Deploy(userFlow("h", "d")))
			ask(t, e, sink, "g")
			h := runtimeOf(e, "h").nodes()["u"]
			gSink := runtimeOf(e, "g").nodes()["end"]

			setShared(t, e, conn("c", "two"))
			assert.Equal(t, "one", ask(t, e, sink, "g")["conn"], "not deployed yet")
			_, err := e.UpdateFlow("g", func(f *Flow) error { f.Nodes["u"].Config["conn"] = "nowhere"; return nil })
			require.NoError(t, err)

			require.NoError(t, deploy(e))
			assert.Equal(t, "two", ask(t, e, sink, "f")["conn"])
			assert.Equal(t, "two", ask(t, e, sink, "g")["conn"], "with its deployed definition, not the draft")
			assert.Same(t, h, runtimeOf(e, "h").nodes()["u"], "uses another one")
			assert.Same(t, gSink, runtimeOf(e, "g").nodes()["end"], "only the users restart")
		})
	}
}

func TestShared_DeployOfAFlowLeavesOtherSharedDraftsAlone(t *testing.T) {
	e, sink, _ := sharedEngine(t)
	setShared(t, e, conn("c", "one"), conn("d", "one"))
	require.NoError(t, e.Deploy(userFlow("f", "c")))
	require.NoError(t, e.Deploy(userFlow("g", "d")))
	setShared(t, e, conn("c", "two"), conn("d", "two"))
	require.NoError(t, e.DeployFlow("f"))
	assert.Equal(t, "two", ask(t, e, sink, "f")["conn"])
	assert.Equal(t, "one", ask(t, e, sink, "g")["conn"])

	def, err := e.GetFlow(SharedFlowID)
	require.NoError(t, err)
	assert.True(t, def.UpdatedAt.After(def.DeployedAt), "d waits for its deploy")
	for _, n := range e.ConfigNodes() {
		assert.Equal(t, n.Node.ID == "d", n.Changed, n.Node.ID)
	}
	require.NoError(t, e.DeployFlow("g"))
	def, _ = e.GetFlow(SharedFlowID)
	assert.False(t, def.UpdatedAt.After(def.DeployedAt))
}

func TestShared_ConfigNodesThatUseOthers(t *testing.T) {
	e, sink, _ := sharedEngine(t)
	c := conn("c", "one")
	c.Config["via"] = "p"
	setShared(t, e, c, conn("p", "proxy"))
	require.NoError(t, e.Deploy(userFlow("f", "c")))
	local := userFlow("g", "own")
	local.Nodes["own"] = conn("own", "own")
	local.Nodes["own"].Config["via"] = "p"
	require.NoError(t, e.Deploy(local))
	assert.Equal(t, "one+proxy", ask(t, e, sink, "f")["conn"])
	assert.Equal(t, "own+proxy", ask(t, e, sink, "g")["conn"])

	setShared(t, e, conn("p", "new"))
	require.NoError(t, e.DeployFlowMode("f", DeployNodes))
	assert.Equal(t, "one+new", ask(t, e, sink, "f")["conn"])
	assert.Equal(t, "own+new", ask(t, e, sink, "g")["conn"], "through its own config node")
}

func TestShared_OwnNodesComeFirst(t *testing.T) {
	e, sink, _ := sharedEngine(t)
	setShared(t, e, conn("c", "shared"))
	f := userFlow("f", "c")
	f.Nodes["c"] = conn("c", "own")
	require.NoError(t, e.Deploy(f))
	assert.Equal(t, "own", ask(t, e, sink, "f")["conn"])
}

func TestShared_AddedAndRemoved(t *testing.T) {
	e, sink, _ := sharedEngine(t)
	require.NoError(t, e.Deploy(userFlow("f", "c")))
	assert.Equal(t, "none", ask(t, e, sink, "f")["conn"])
	setShared(t, e, conn("c", "one"))
	require.NoError(t, e.DeployFlow(SharedFlowID))
	assert.Equal(t, "one", ask(t, e, sink, "f")["conn"], "it had asked for it")
	_, err := e.UpdateFlow(SharedFlowID, func(f *Flow) error { return f.RemoveNode("c") })
	require.NoError(t, err)
	require.NoError(t, e.DeployFlow(SharedFlowID))
	assert.Equal(t, "none", ask(t, e, sink, "f")["conn"])
}

func TestShared_AFailedDeployChangesNothing(t *testing.T) {
	e, sink, _ := sharedEngine(t)
	setShared(t, e, conn("c", "one"))
	require.NoError(t, e.Deploy(userFlow("f", "c")))
	require.NoError(t, e.Deploy(userFlow("g", "c")))
	was := ask(t, e, sink, "g")["n"]
	setShared(t, e, conn("c", "fail"))
	for _, deploy := range []func() error{
		func() error { return e.DeployFlow("f") },
		func() error { return e.DeployFlowMode("f", DeployNodes) },
		func() error { return e.DeployFlow(SharedFlowID) },
	} {
		assert.ErrorIs(t, deploy(), ErrNodeInit)
		assert.Equal(t, was, ask(t, e, sink, "f")["n"])
		assert.Equal(t, was, ask(t, e, sink, "g")["n"])
	}
}

func TestShared_IsNoOrdinaryFlow(t *testing.T) {
	e, _, _ := sharedEngine(t)
	setShared(t, e, conn("c", "one"))
	assert.Empty(t, e.GetAllFlows())
	assert.Zero(t, e.FlowCounts()[FlowStatusActive])
	assert.Error(t, e.DeleteFlow(SharedFlowID))
	assert.Error(t, e.Undeploy(SharedFlowID))
	assert.Error(t, e.SetFlowOrder(SharedFlowID, 3))
	assert.Error(t, e.Deploy(NewFlow(SharedFlowID, "x")))
	assert.ErrorIs(t, e.AddFlow(NewFlow(SharedFlowID, "x")), ErrFlowExists)
	_, err := e.CreateFlow("_other", "x", "")
	assert.ErrorIs(t, err, ErrInvalidFlowID)

	_, err = e.UpdateFlow(SharedFlowID, func(f *Flow) error {
		f.Nodes["u"] = &Node{ID: "u", Type: "use"}
		return nil
	})
	assert.ErrorIs(t, err, ErrInvalidFlow)
	def, err := e.GetFlow(SharedFlowID)
	require.NoError(t, err)
	assert.Len(t, def.Nodes, 1, "the refused edit left nothing behind")
}

func TestShareNode(t *testing.T) {
	e, sink, _ := sharedEngine(t)
	f := userFlow("f", "c")
	f.Nodes["c"] = conn("c", "one")
	f.Nodes["c"].Config["via"], f.Nodes["c"].Config["password"] = "p", "hidden"
	f.Nodes["p"] = conn("p", "proxy")
	require.NoError(t, e.Deploy(f))

	flow, shared, err := e.ShareNode("f", "c")
	require.NoError(t, err)
	assert.NotContains(t, flow.Nodes, "c")
	assert.NotContains(t, flow.Nodes, "p", "what it uses goes with it")
	assert.Equal(t, registry.SecretPlaceholder, shared.Nodes["c"].Config["password"])
	assert.Equal(t, "hidden", e.flows[SharedFlowID].Nodes["c"].Config["password"])
	assert.Equal(t, "one+proxy", ask(t, e, sink, "f")["conn"])
	require.NoError(t, e.DeployFlowMode("f", DeployNodes))
	assert.Equal(t, "one+proxy", ask(t, e, sink, "f")["conn"])
	require.NoError(t, e.Deploy(userFlow("g", "c")))

	_, _, err = e.UnshareNode("f", "c")
	assert.ErrorIs(t, err, ErrNodeInUse)
	require.NoError(t, e.DeleteFlow("g"))
	_, _, err = e.UnshareNode("f", "p")
	assert.ErrorIs(t, err, ErrNodeInUse, "c uses it")
	flow, shared, err = e.UnshareNode("f", "c")
	require.NoError(t, err)
	assert.Contains(t, flow.Nodes, "c")
	assert.NotContains(t, shared.Nodes, "c")
	require.NoError(t, e.DeployFlow("f"))
	assert.Equal(t, "one+proxy", ask(t, e, sink, "f")["conn"])
	assert.NotContains(t, runtimeOf(e, SharedFlowID).nodes(), "c", "not two connections")

	for _, id := range []string{"u", "nope"} {
		_, _, err = e.ShareNode("f", id)
		assert.Error(t, err, id)
	}
	setShared(t, e, conn("c", "different"))
	_, _, err = e.ShareNode("f", "c")
	assert.ErrorIs(t, err, ErrNodeExists)
}

func TestShared_SurvivesARestart(t *testing.T) {
	e, _, reg := sharedEngine(t)
	store := newMemoryFlowStore()
	e.SetFlowStore(store)
	setShared(t, e, conn("c", "one"), conn("bad", "one"))
	require.NoError(t, e.Deploy(userFlow("f", "c")))
	require.NoError(t, e.DeployFlow(SharedFlowID))
	require.NoError(t, store.SaveFlow(e.flows["f"]))
	store.flows[SharedFlowID].Nodes["bad"].Config["tag"] = "fail"
	require.NoError(t, e.Stop())

	next := newTestEngine(reg)
	t.Cleanup(func() { _ = next.Stop() })
	next.SetFlowStore(store)
	require.NoError(t, next.LoadAllFlows())
	assert.Len(t, next.GetAllFlows(), 1)
	require.NoError(t, next.InjectMessage("f", "u", registry.Msg{}))
	assert.Contains(t, runtimeOf(next, SharedFlowID).nodes(), "c", "one broken node does not keep the others from running")
	assert.NotContains(t, runtimeOf(next, SharedFlowID).nodes(), "bad")
	assert.NotEmpty(t, next.GetDebugLog(SharedFlowID))
}

func TestShared_UsageAcrossFlows(t *testing.T) {
	e, _, _ := sharedEngine(t)
	setShared(t, e, conn("c", "one"))
	for _, id := range []string{"f", "g"} {
		require.NoError(t, e.AddFlow(userFlow(id, "c")))
	}
	own := userFlow("h", "c")
	own.Nodes["c"] = conn("c", "own")
	require.NoError(t, e.AddFlow(own))
	for _, n := range e.ConfigNodes() {
		if n.Container.Shared() {
			assert.Equal(t, []string{"u", "u"}, n.UsedBy)
			assert.Len(t, n.UsedIn, 2)
		}
	}
	f, err := e.GetFlow("f")
	require.NoError(t, err)
	assert.Len(t, e.SharedUsedBy(f, nil), 1)
	h, _ := e.GetFlow("h")
	assert.Empty(t, e.SharedUsedBy(h, nil))
}

// Several flows deploy, the shared node changes and messages keep coming: no
// message is lost, and none meets a connection that is closed.
func TestShared_ChangesUnderLoad(t *testing.T) {
	const perFlow = 300
	e, sink, _ := sharedEngine(t)
	e.config.MessageBufferSize = perFlow // a slow computer must not fill it up, that is refused
	setShared(t, e, conn("c", "0"))
	flows := []string{"f", "g", "h"}
	for _, id := range flows {
		require.NoError(t, e.Deploy(userFlow(id, "c")))
	}
	var wg sync.WaitGroup
	for _, id := range flows {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range perFlow {
				assert.NoError(t, e.InjectMessage(id, "u", registry.Msg{}))
				time.Sleep(50 * time.Microsecond)
			}
		}()
	}
	for i := range 30 {
		setShared(t, e, conn("c", strconv.Itoa(i)))
		id := SharedFlowID
		if i%2 == 0 {
			id = flows[i/2%3]
		}
		require.NoError(t, e.DeployFlowMode(id, DeployNodes))
	}
	wg.Wait()
	for _, msg := range sink.waitFor(t, 3*perFlow) {
		assert.Equal(t, false, msg["closed"])
		assert.NotEqual(t, "none", msg["conn"])
	}
	for _, id := range flows {
		assert.Equal(t, "29", ask(t, e, sink, id)["conn"])
	}
}

// A change that was taken back leaves nothing to deploy, but the draft is
// newer than the deploy: "deploy all" settles that.
func TestDeployFlows_SettlesASharedChangeThatWasTakenBack(t *testing.T) {
	e := newTestEngine(registry.NewNodeRegistry())
	t.Cleanup(func() { _ = e.Stop() })
	for range 2 {
		_, err := e.UpdateFlow(SharedFlowID, func(f *Flow) error { return nil })
		require.NoError(t, err)
	}
	require.Len(t, e.DeployFlows(true, DeployNodes), 1)
	assert.Empty(t, e.DeployFlows(true, DeployNodes))
}
