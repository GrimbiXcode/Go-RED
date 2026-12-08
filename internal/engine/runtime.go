package engine

import (
	"context"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"sync"
	"sync/atomic"
	"time"

	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

// flowRuntime is a deployed flow: the node instances built from a snapshot
// of the definition, their wiring, the flow's queue and dispatcher, and the
// flow-scoped services (context, event bus). It is created by deploy and
// never changed afterwards except for counters; stop tears it down.
//
// Routing does not look at the flow definition per message: every instance
// knows, per output port, the instances its wires lead to (wires), so a
// send is a slice walk plus one queue operation per target. The graph is
// built from a flat list of node specs and wires (plan, scope.go), in which
// subflow instances are already expanded into their nodes.
type flowRuntime struct {
	engine *FlowEngine

	// def is the deploy-time snapshot of the flow definition and subflows
	// the snapshot of every subflow it uses. Never mutated.
	def      *Flow
	subflows map[string]*Subflow

	nodes map[string]*nodeInstance

	queue chan delivery
	slots chan struct{}

	ctx    context.Context
	cancel context.CancelFunc

	// wg tracks the dispatcher and the Start goroutines; inflight tracks
	// running Receive calls.
	wg       sync.WaitGroup
	inflight sync.WaitGroup

	dropped atomic.Uint64

	// root is the flow's own scope; flowContext and events are its
	// services (subflow instances have scopes of their own).
	root        *scope
	flowContext registry.ContextStore
	events      *registry.EventBus

	// lastMetrics is the last published counter snapshot; only the metrics
	// loop touches it.
	lastMetrics map[string]NodeMetrics
}

// nodeInstance is one deployed node. id is its full ID, local its ID in
// its scope (the same at the root).
type nodeInstance struct {
	id, local, typ, name string
	sc                   *scope

	node  registry.Node
	input registry.InputNode // nil for nodes without Receive
	rt    *registry.NodeRuntime

	// wires[port] are the instances a message sent on that output port goes
	// to, in connection order.
	wires [][]*nodeInstance

	messages atomic.Uint64
	errors   atomic.Uint64

	fr *flowRuntime
}

// delivery is one message on its way to one node's input.
type delivery struct {
	target *nodeInstance
	msg    registry.Msg
}

// nodeSpec and wireSpec are the flat graph a runtime is built from. IDs
// are full IDs (see scope.go).
type nodeSpec struct {
	id, local, typ, name string
	config               map[string]any
	sc                   *scope
}

type wireSpec struct {
	source, sourcePort, target string
}

// newFlowRuntime instantiates and configures every node of def and wires
// them. It starts nothing. On failure it closes what it created and returns
// the failing node's ID with the error.
func (e *FlowEngine) newFlowRuntime(def *Flow, subflows map[string]*Subflow) (*flowRuntime, string, error) {
	g, err := plan(def, subflows)
	if err != nil {
		node, err := errPlan(err)
		return nil, node, err
	}
	fr := &flowRuntime{
		engine:   e,
		def:      def,
		subflows: subflows,
		nodes:    make(map[string]*nodeInstance, len(g.nodes)),
		queue:    make(chan delivery, e.config.MessageBufferSize),
		slots:    make(chan struct{}, e.inflightLimit(def)),
	}
	fr.ctx, fr.cancel = context.WithCancel(e.ctx)
	for _, sc := range g.scopes {
		sc.init(e, fr)
	}
	fr.root = g.scopes[0]
	fr.flowContext, fr.events = fr.root.flowContext, fr.root.events

	specs, wires := g.nodes, g.wires
	portIDs := make(map[string][]string, len(specs))
	for i := range specs {
		spec := &specs[i]
		node, err := e.registry.InitializeNode(spec.typ, spec.config)
		if err != nil {
			fr.cancel()
			fr.closeNodes()
			return nil, spec.id, err
		}
		inst := &nodeInstance{id: spec.id, local: spec.local, typ: spec.typ, name: spec.name, sc: spec.sc, node: node, fr: fr}
		inst.input, _ = node.(registry.InputNode)
		inst.rt = e.newNodeRuntime(fr, inst, builtinEnv(def, spec.sc, spec))
		fr.nodes[spec.id] = inst

		meta, _ := e.registry.GetMetadata(spec.typ)
		portIDs[spec.id] = registry.OutputPortIDs(meta, spec.config)
		inst.wires = make([][]*nodeInstance, len(portIDs[spec.id]))
	}

	for _, w := range wires {
		src, dst := fr.nodes[w.source], fr.nodes[w.target]
		if dst.input == nil {
			slog.Warn("wire to a node without input ignored", "flow", def.ID, "node", w.target, "type", dst.typ)
			continue
		}
		port := portIndex(portIDs[w.source], w.sourcePort)
		if port < 0 {
			slog.Warn("wire from an unknown output port ignored", "flow", def.ID, "node", w.source, "port", w.sourcePort)
			continue
		}
		src.wires[port] = append(src.wires[port], dst)
	}
	return fr, "", nil
}

// portIndex maps a connection's SourcePort to the port index. An empty
// SourcePort (hand-written flows, old tests) means the first port.
func portIndex(ids []string, port string) int {
	if port == "" {
		if len(ids) > 0 {
			return 0
		}
		return -1
	}
	for i, id := range ids {
		if id == port {
			return i
		}
	}
	return -1
}

// newNodeRuntime builds the registry.NodeRuntime of one instance.
// The node sees its scope: its local ID, the scope's event bus and flow
// context, Deliver within the scope, GetNode in the scope and then in the
// enclosing ones (config nodes of the flow are usable inside a subflow).
func (e *FlowEngine) newNodeRuntime(fr *flowRuntime, inst *nodeInstance, builtins map[string]string) *registry.NodeRuntime {
	sc := inst.sc
	return registry.NewNodeRuntime(registry.RuntimeOptions{
		FlowID:        fr.def.ID,
		NodeID:        inst.local,
		NodeType:      inst.typ,
		NodeName:      inst.name,
		NodeContext:   e.newContext(ContextScopeNode, fr.def.ID+"/"+inst.id),
		FlowContext:   sc.flowContext,
		GlobalContext: e.globalContext,
		Env:           withBuiltins(builtins, sc.nodeEnv(inst.local)),
		Events:        sc.events,
		Send:          inst.send,
		Deliver:       func(nodeID string, msg registry.Msg) bool { return fr.deliver(sc.prefix+nodeID, msg) },
		GetNode: func(nodeID string) (registry.Node, bool) {
			for s := sc; s != nil; s = s.parent {
				if target, ok := fr.nodes[s.prefix+nodeID]; ok {
					return target.node, true
				}
			}
			return nil, false
		},
		Debug: func(out registry.DebugOutput) {
			e.recordDebug(DebugEvent{
				FlowID:   fr.def.ID,
				NodeID:   inst.id,
				NodeName: inst.name,
				NodeType: inst.typ,
				Level:    DebugLevel(out.Level),
				Topic:    out.Topic,
				Payload:  out.Payload,
			})
		},
		Error: func(err error, msg registry.Msg) {
			if msg != nil && sc.wantsErrors() {
				msg = registry.CloneMsg(msg)
			}
			fr.fail(inst, msg, err)
		},
	})
}

// send routes msg from one of inst's output ports. The first target gets
// msg itself, every further target its own deep copy, so concurrently
// running nodes never share mutable values. A message without _msgid gets
// one here.
func (inst *nodeInstance) send(port int, msg registry.Msg) {
	if port < 0 || port >= len(inst.wires) || msg == nil {
		return
	}
	targets := inst.wires[port]
	if len(targets) == 0 {
		return
	}
	if _, ok := msg["_msgid"]; !ok {
		msg["_msgid"] = newMsgID()
	}
	for i, target := range targets {
		m := msg
		if i > 0 {
			m = registry.CloneMsg(msg)
		}
		inst.fr.enqueue(target, m)
	}
}

// newMsgID returns a random 16 hex digit message ID, the shape of
// Node-RED's _msgid.
func newMsgID() string {
	return fmt.Sprintf("%016x", rand.Uint64())
}

// deliver hands msg to the input of the node with the full ID nodeID. It is the
// one place that resolves a node by ID at runtime (Link nodes, editor
// injection); routing across flows will extend the lookup here.
func (fr *flowRuntime) deliver(nodeID string, msg registry.Msg) bool {
	target, ok := fr.nodes[nodeID]
	if !ok || target.input == nil || msg == nil {
		return false
	}
	if _, ok := msg["_msgid"]; !ok {
		msg["_msgid"] = newMsgID()
	}
	return fr.enqueue(target, msg)
}

// enqueue puts a delivery on the flow queue. It never blocks: a stopped
// flow or a full queue drops the message and counts it.
func (fr *flowRuntime) enqueue(target *nodeInstance, msg registry.Msg) bool {
	if fr.ctx.Err() != nil {
		return false
	}
	select {
	case fr.queue <- delivery{target: target, msg: msg}:
		return true
	default:
		fr.engine.droppedMessages.Add(1)
		if n := fr.dropped.Add(1); n == 1 || n%1000 == 0 {
			slog.Warn("flow queue full, dropping messages", "flow", fr.def.ID, "dropped", n, "queue", cap(fr.queue))
		}
		return false
	}
}

// start launches the dispatcher and every Starter, and waits until every
// EagerlyReadyNode signalled ready (bounded by eagerReadyTimeout).
func (fr *flowRuntime) start() {
	fr.wg.Add(1)
	go fr.dispatch()

	var ready sync.WaitGroup
	for _, inst := range fr.nodes {
		starter, ok := inst.node.(registry.Starter)
		if !ok {
			continue
		}
		ctx := registry.WithRuntime(fr.ctx, inst.rt)
		if _, eager := inst.node.(registry.EagerlyReadyNode); eager {
			signalled := make(chan struct{})
			var once sync.Once
			ctx = registry.WithReady(ctx, func() { once.Do(func() { close(signalled) }) })
			ready.Add(1)
			go func(id string) {
				defer ready.Done()
				timer := time.NewTimer(eagerReadyTimeout)
				defer timer.Stop()
				select {
				case <-signalled:
				case <-timer.C:
					slog.Warn("node did not signal ready in time, proceeding", "flow", fr.def.ID, "node", id, "timeout", eagerReadyTimeout)
				}
			}(inst.id)
		}
		fr.wg.Add(1)
		go func(inst *nodeInstance, starter registry.Starter, ctx context.Context) {
			defer fr.wg.Done()
			if err := starter.Start(ctx, inst.rt); err != nil {
				slog.Warn("node Start returned an error", "flow", fr.def.ID, "node", inst.id, "err", err)
			}
		}(inst, starter, ctx)
	}
	ready.Wait()
}

// dispatch is the flow's dispatcher: it takes deliveries off the queue and
// runs each in its own goroutine, bounded by the flow's execution slots;
// when every slot is taken it waits (and the queue fills up) instead of
// spawning without limit.
func (fr *flowRuntime) dispatch() {
	defer fr.wg.Done()
	for {
		select {
		case d := <-fr.queue:
			select {
			case fr.slots <- struct{}{}:
			case <-fr.ctx.Done():
				return
			}
			fr.inflight.Add(1)
			go func(d delivery) {
				defer fr.inflight.Done()
				defer func() { <-fr.slots }()
				fr.execute(d.target, d.msg)
			}(d)
		case <-fr.ctx.Done():
			return
		}
	}
}

// execute runs one Receive call and reports its outcome: on return, or
// later when the node deferred completion (registry.Defer).
func (fr *flowRuntime) execute(inst *nodeInstance, msg registry.Msg) {
	inst.messages.Add(1)

	// Completion handlers (Catch, Complete) get the message as it arrived.
	// The node owns msg and may change or send it, so they get a copy, made
	// only when someone listens.
	var snapshot registry.Msg
	if inst.sc.wantsErrors() || inst.sc.events.HasCompleteHandlers() {
		snapshot = registry.CloneMsg(msg)
	}

	c := &completion{fr: fr, inst: inst, msg: snapshot}
	ctx, cancel := context.WithTimeout(fr.ctx, fr.engine.config.DefaultTimeout)
	defer cancel()
	ctx = registry.WithRuntime(ctx, inst.rt)
	ctx = registry.WithExecution(ctx, c.deferCompletion)

	err := inst.input.Receive(ctx, msg, inst.rt)
	if err != nil || !c.deferred.Load() {
		c.finish(err)
	}
}

// completion reports one message's outcome exactly once.
type completion struct {
	fr       *flowRuntime
	inst     *nodeInstance
	msg      registry.Msg
	deferred atomic.Bool
	once     sync.Once
}

func (c *completion) deferCompletion() func(error) {
	c.deferred.Store(true)
	return c.finish
}

func (c *completion) finish(err error) {
	c.once.Do(func() {
		if err != nil {
			c.fr.fail(c.inst, c.msg, err)
			return
		}
		c.inst.sc.events.PublishComplete(registry.NodeCompleteEvent{
			FlowID:    c.fr.def.ID,
			NodeID:    c.inst.local,
			NodeType:  c.inst.typ,
			Msg:       c.msg,
			Timestamp: time.Now().UTC(),
		})
	})
}

// fail records a failed message: counter, log, debug entry, Catch nodes
// (of the node's scope, or escalated, see scope.publishError).
func (fr *flowRuntime) fail(inst *nodeInstance, msg registry.Msg, err error) {
	inst.errors.Add(1)
	slog.Warn("node execution failed", "flow", fr.def.ID, "node", inst.id, "type", inst.typ, "err", err)
	fr.engine.recordDebug(DebugEvent{
		FlowID:   fr.def.ID,
		NodeID:   inst.id,
		NodeName: inst.name,
		NodeType: inst.typ,
		Level:    DebugLevelError,
		Payload:  err.Error(),
	})
	inst.sc.publishError(registry.NodeErrorEvent{
		FlowID:    fr.def.ID,
		NodeID:    inst.local,
		NodeType:  inst.typ,
		Err:       err,
		Msg:       msg,
		Timestamp: time.Now().UTC(),
	})
}

// stop cancels the runtime, waits for the dispatcher and Start goroutines,
// then (bounded) for running Receive calls, and closes every node. It always
// terminates.
func (fr *flowRuntime) stop(timeout time.Duration) {
	fr.cancel()
	fr.wg.Wait()
	if !waitTimeout(&fr.inflight, timeout) {
		slog.Warn("node executions still running after undeploy", "flow", fr.def.ID)
	}
	fr.closeNodes()
}

// closeNodes calls Close on every Closeable node, best effort: a failing
// Close is logged and does not keep the rest from being released.
func (fr *flowRuntime) closeNodes() {
	for id, inst := range fr.nodes {
		closer, ok := inst.node.(registry.Closeable)
		if !ok {
			continue
		}
		if err := closer.Close(); err != nil {
			slog.Warn("node Close returned an error", "flow", fr.def.ID, "node", id, "err", err)
		}
	}
}

// waitTimeout waits for wg, giving up after d. It reports whether wg was
// done in time.
func waitTimeout(wg *sync.WaitGroup, d time.Duration) bool {
	done := make(chan struct{})
	go func() {
		wg.Wait()
		close(done)
	}()
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-done:
		return true
	case <-timer.C:
		return false
	}
}

// onStatus turns node statuses into editor status events.
func (fr *flowRuntime) onStatus(evt registry.NodeStatusEvent) {
	fr.engine.setNodeStatus(evt.FlowID, evt.NodeID, evt.NodeType, NodeStatus{
		Fill:      evt.Status.Fill,
		Shape:     evt.Status.Shape,
		Text:      evt.Status.Text,
		Timestamp: evt.Timestamp,
	})
}

// metricsSnapshot reads the counters of every node that handled a message.
func (fr *flowRuntime) metricsSnapshot() map[string]NodeMetrics {
	out := make(map[string]NodeMetrics)
	for id, inst := range fr.nodes {
		messages, errors := inst.messages.Load(), inst.errors.Load()
		if messages == 0 && errors == 0 {
			continue
		}
		out[id] = NodeMetrics{Messages: messages, Errors: errors}
	}
	return out
}

// ContextScope names a context scope for EngineConfig.NewContext.
type ContextScope string

// Context scopes.
const (
	ContextScopeNode   ContextScope = "node"
	ContextScopeFlow   ContextScope = "flow"
	ContextScopeGlobal ContextScope = "global"
)

// newContext returns the store for one context scope: EngineConfig.NewContext
// when set, else an in-memory store.
func (e *FlowEngine) newContext(scope ContextScope, id string) registry.ContextStore {
	if e.config.NewContext != nil {
		if store := e.config.NewContext(scope, id); store != nil {
			return store
		}
	}
	return registry.NewMemoryContext()
}
