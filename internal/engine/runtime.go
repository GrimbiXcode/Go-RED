package engine

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"sync"
	"sync/atomic"
	"time"

	"github.com/GrimbiXcode/Go-RED/internal/parameters"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
	"github.com/GrimbiXcode/Go-RED/internal/tracing"
)

// flowRuntime is a deployed flow: the node instances built from a snapshot
// of the definition, their wiring, the flow's scheduler, and the
// flow-scoped services (context, event bus). It is created by deploy; a
// deploy of modified nodes (redeployNodes, partial.go) swaps instances and
// wires in place, everything else stays; stop tears it down.
//
// Routing does not look at the flow definition per message: every instance
// knows, per output port, the instances its wires lead to (wires), so a
// send is a slice walk plus one queue operation per target. The graph is
// built from a flat list of node specs and wires (plan, scope.go), in which
// subflow instances are already expanded into their nodes.
type flowRuntime struct {
	engine *FlowEngine
	id     string

	// def is the deploy-time snapshot of the flow definition and subflows
	// the snapshot of every subflow it uses. Never mutated; a deploy of
	// modified nodes replaces def under the engine lock, and only code
	// holding that lock reads it.
	def      *Flow
	subflows map[string]*Subflow
	// name is that of def, for code without the lock.
	name atomic.Pointer[string]
	// params are the parameters of the server it was started with. The shared
	// nodes start one by one; there nodeInstance.params counts.
	params *parameters.Set

	// nodeSet maps full IDs to instances; nodes read it without a lock, a
	// deploy of modified nodes publishes a new map.
	nodeSet atomic.Pointer[map[string]*nodeInstance]

	// keep is def.Config.KeepFailed, which only a new runtime changes.
	keep KeepFailed

	// hot says that it runs in a passive engine as well, started that its nodes
	// were started (passive.go). The latter is guarded by e.mu; for the shared
	// nodes, both count per node.
	hot, started bool

	// sched queues the messages and runs the nodes (scheduler.go).
	sched *scheduler

	ctx    context.Context
	cancel context.CancelFunc

	// wg tracks the Start goroutines; the scheduler tracks running Receive
	// calls.
	wg sync.WaitGroup

	dropped atomic.Uint64
	// waitLogged is set once the log said that sources wait.
	waitLogged atomic.Bool

	// root is the flow's own scope; flowContext and events are its
	// services (subflow instances have scopes of their own, by prefix in
	// scopes).
	root        *scope
	scopes      map[string]*scope
	flowContext registry.ContextStore
	events      *registry.EventBus

	// statuses holds a *sharedStatus for every node with a buffer.
	statuses sync.Map

	// print is the last fingerprint of what it runs.
	print atomic.Pointer[fingerprint]

	// lastMetrics is the last published counter snapshot; only the metrics
	// loop touches it.
	lastMetrics map[string]NodeMetrics
}

// nodeInstance is one deployed node. id is its full ID, local its ID in
// its scope (the same at the root).
type nodeInstance struct {
	id, local, typ, name string
	// shown is the ID that events and counters carry: id, or for a buffer
	// that of its node (buffer.go).
	shown  string
	sc     *scope
	config map[string]any // as deployed
	// params are the parameters of the server it was created with.
	params *parameters.Set

	node  registry.Node
	input registry.InputNode // nil for nodes without Receive
	rt    *registry.NodeRuntime
	// hot: see flowRuntime.hot.
	hot bool
	// timeout bounds one Receive.
	timeout time.Duration

	// wires[port] are the instances a message sent on that output port goes
	// to, in connection order. A deploy of modified nodes stores new wires.
	wires atomic.Pointer[[][]*nodeInstance]

	// ctx ends when the instance's flow stops or the instance is retired
	// (a deploy of modified nodes replaced or removed it).
	ctx    context.Context
	cancel context.CancelFunc
	// started is closed when Start returned (nil for non-Starters).
	started chan struct{}
	// mu guards running and retired: execute counts Receive calls, retire
	// waits for them (idle is closed when a retired instance runs none).
	mu      sync.Mutex
	running int
	retired bool
	idle    chan struct{}

	runtime  histogram
	messages atomic.Uint64
	errors   atomic.Uint64
	dropped  atomic.Uint64
	// lossShown and lossShownAt are what reportLosses last told; only the
	// metrics loop touches them.
	lossShown   uint64
	lossShownAt time.Time

	// processing is the node's order setting. lane, topics (lanes by topic)
	// and queued (messages waiting for the node) belong to the scheduler
	// and are guarded by its lock.
	processing Processing
	lane       lane
	topics     map[string]*lane
	queued     int
	// While held, messages go to backlog; next took the instance's place.
	// The scheduler's lock guards them, too.
	held    bool
	backlog []letter
	next    *nodeInstance

	// lookups are the config nodes the node asked for: lookup ->
	// *nodeInstance, nil if there was none (shared.go).
	lookups sync.Map

	fr *flowRuntime
}

// delivery is one message on its way to one node's input.
type delivery struct {
	target *nodeInstance
	msg    registry.Msg
	// entered is set when target counts the execution (enter). The scheduler
	// does so when it takes the message, so that a deploy that replaces the
	// node waits for it and the message keeps its place.
	entered bool
	// receipt is set if the sender wants to know what becomes of the message.
	receipt *receipt
}

// receipt is what the sender of a tracked message asked for, see
// nodeInstance.sendTracked.
type receipt registry.Tracking

func (r *receipt) handling(err error) registry.Handling {
	if err == nil || r.OnFailure == nil {
		return registry.Unhandled
	}
	return r.OnFailure(err)
}

// errLost is what becomes of a message that no node handled.
var errLost = errors.New("the message was lost: the flow is full, or the node was stopped or removed")

func (d delivery) lost() {
	if d.receipt != nil {
		d.receipt.Done(errLost)
	}
}

// nodeSpec and wireSpec are the flat graph a runtime is built from. IDs
// are full IDs (see scope.go).
type nodeSpec struct {
	id, local, typ, name string
	config               map[string]any
	processing           Processing
	sc                   *scope
	// buffer is the configuration of the queue if this is the buffer of the
	// node, see buffer.go.
	buffer map[string]any
}

type wireSpec struct {
	source, sourcePort, target string
}

// newFlowRuntime instantiates and configures every node of def and wires
// them. It starts nothing. On failure it closes what it created and returns
// the failing node's ID with the error.
func (e *FlowEngine) newFlowRuntime(def *Flow, subflows map[string]*Subflow) (*flowRuntime, string, error) {
	g, err := e.plan(def, subflows)
	if err != nil {
		node, err := errPlan(err)
		return nil, node, err
	}
	fr := &flowRuntime{
		engine:   e,
		id:       def.ID,
		def:      def,
		subflows: subflows,
		params:   e.params,
		keep:     def.Config.KeepFailed,
		hot:      def.Config.RunOnReserve,
	}
	fr.name.Store(&def.Name)
	fr.sched = newScheduler(e.config.MessageBufferSize, e.inflightLimit(def), def.Config.Overflow == OverflowDrop, e.config.DefaultTimeout, fr.execute)
	parent := e.running.context()
	if fr.hot || fr.id == SharedFlowID {
		parent = e.ctx
	}
	fr.ctx, fr.cancel = context.WithCancel(parent)
	nodes := make(map[string]*nodeInstance, len(g.nodes))
	fr.nodeSet.Store(&nodes)
	fr.scopes = make(map[string]*scope, len(g.scopes))
	for _, sc := range g.scopes {
		sc.init(e, fr)
		fr.scopes[sc.prefix] = sc
	}
	fr.root = g.scopes[0]
	fr.flowContext, fr.events = fr.root.flowContext, fr.root.events

	for i := range g.nodes {
		spec := &g.nodes[i]
		inst, err := fr.newInstance(def, spec)
		if err != nil {
			fr.cancel()
			fr.closeNodes()
			return nil, ownerOf(spec.id), err
		}
		nodes[spec.id] = inst
	}
	fr.wire(nodes, g.nodes, g.wires)
	return fr, "", nil
}

// nodes returns the current instances by full ID. Callers must not change
// the map.
func (fr *flowRuntime) nodes() map[string]*nodeInstance {
	return *fr.nodeSet.Load()
}

// newInstance creates and configures the node of spec. It starts nothing.
func (fr *flowRuntime) newInstance(def *Flow, spec *nodeSpec) (*nodeInstance, error) {
	params, env := fr.params, spec.sc.nodeEnv(spec.local)
	if fr.id == SharedFlowID {
		params = fr.engine.params
		env = rootEnv(params, def.Config.Environment)
	}
	env = withBuiltins(builtinEnv(def, spec.sc, spec), env)
	var node registry.Node
	var err error
	if spec.buffer != nil {
		node, err = fr.engine.newBuffer(spec, env)
	} else {
		node, err = fr.engine.newNode(fr.id, spec, env)
	}
	if err != nil {
		return nil, err
	}
	inst := &nodeInstance{id: spec.id, shown: ownerOf(spec.id), local: spec.local, typ: spec.typ, name: spec.name, sc: spec.sc, config: spec.config, params: params, node: node, processing: spec.processing, fr: fr, hot: fr.hot}
	inst.lane.inst = inst
	inst.input, _ = node.(registry.InputNode)
	inst.timeout = fr.engine.config.DefaultTimeout
	if n, ok := node.(registry.TimeLimited); ok {
		inst.timeout = max(inst.timeout, n.ReceiveTimeout())
	}
	parent := fr.ctx
	if fr.id == SharedFlowID {
		if inst.hot = fr.engine.hotShared[spec.id]; !inst.hot {
			parent = fr.engine.running.context()
		}
	}
	inst.ctx, inst.cancel = context.WithCancel(parent)
	inst.rt = fr.engine.newNodeRuntime(fr, inst, env)
	return inst, nil
}

// wire stores the wires of every instance in nodes from the flat graph
// (specs for the port IDs of each node, wires for the connections).
func (fr *flowRuntime) wire(nodes map[string]*nodeInstance, specs []nodeSpec, wires []wireSpec) {
	portIDs := make(map[string][]string, len(specs))
	out := make(map[string][][]*nodeInstance, len(specs))
	for i := range specs {
		spec := &specs[i]
		meta, _ := fr.engine.registry.GetMetadata(spec.typ)
		portIDs[spec.id] = registry.OutputPortIDs(meta, spec.config)
		if spec.buffer != nil {
			portIDs[spec.id] = []string{bufferPort}
		}
		out[spec.id] = make([][]*nodeInstance, len(portIDs[spec.id]))
	}
	for _, w := range wires {
		if _, missing := nodes[w.source].node.(*missingNode); missing {
			continue // sends nothing, and its ports are unknown
		}
		dst := nodes[w.target]
		if dst.input == nil {
			slog.Warn("wire to a node without input ignored", "flow", fr.id, "node", w.target, "type", dst.typ)
			continue
		}
		port := portIndex(portIDs[w.source], w.sourcePort)
		if port < 0 {
			slog.Warn("wire from an unknown output port ignored", "flow", fr.id, "node", w.source, "port", w.sourcePort)
			continue
		}
		out[w.source][port] = append(out[w.source][port], dst)
	}
	for id, ports := range out {
		ports := ports
		nodes[id].wires.Store(&ports)
	}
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
// context, Deliver within the scope, GetNode in the scope, then in the
// enclosing ones (config nodes of the flow are usable inside a subflow) and
// then among the shared nodes.
func (e *FlowEngine) newNodeRuntime(fr *flowRuntime, inst *nodeInstance, env envFunc) *registry.NodeRuntime {
	sc := inst.sc
	return registry.NewNodeRuntime(registry.RuntimeOptions{
		FlowID:        fr.id,
		NodeID:        inst.local,
		NodeType:      inst.typ,
		NodeName:      inst.name,
		NodeContext:   e.defaultContext.Open(ContextScopeNode, nodeContextID(fr.id, inst.id)),
		FlowContext:   sc.flowContext,
		GlobalContext: e.globalContext,
		Context: func(scope registry.ContextScope, store string) registry.ContextStore {
			storage := e.contextStorage(store)
			switch scope {
			case ContextScopeNode:
				return storage.Open(scope, nodeContextID(fr.id, inst.id))
			case ContextScopeFlow:
				return storage.Open(scope, sc.flowContextID)
			default:
				return storage.Open(scope, "")
			}
		},
		Env:            env.public,
		Events:         sc.events,
		Send:           inst.send,
		SendWait:       inst.sendWait,
		SendTracked:    inst.sendTracked,
		ForwardTracked: inst.forwardTracked,
		Wired:          func(port int) bool { return len(inst.targets(port, registry.Msg{})) > 0 },
		Queue: func() (registry.Queue, error) {
			if e.config.Queues == nil {
				return nil, registry.ErrNoQueues
			}
			return e.config.Queues.OpenQueue(nodeContextID(fr.id, inst.id))
		},
		Lost:     func(n int) { fr.lose(inst, n) },
		Deliver:  func(target string, msg registry.Msg) bool { return e.deliverLink(fr, sc, target, msg) },
		FindLink: func(nameOrID string) (string, error) { return e.findLink(fr, sc, nameOrID) },
		GetNode:  inst.getNode,
		Debug: func(out registry.DebugOutput) {
			e.recordDebug(DebugEvent{
				FlowID:   fr.id,
				NodeID:   inst.shown,
				NodeName: inst.name,
				NodeType: inst.typ,
				Level:    DebugLevel(out.Level),
				Topic:    out.Topic,
				Payload:  out.Payload,
			})
		},
		Status:  fr.statusOf(inst),
		Points:  e.config.Points,
		Notices: e.config.Notices,
		Leads:   e.leads,
		StartSpan: func(parent, name string, kind tracing.Kind) (*tracing.Span, string) {
			if e.config.Tracer == nil {
				return nil, ""
			}
			return inst.startSpan(parent, name, kind)
		},
		Error: func(err error, msg registry.Msg) {
			if msg != nil && (fr.keep != KeepFailedOff || sc.wantsErrors()) {
				msg = registry.CloneMsg(msg)
			}
			fr.fail(inst, msg, err, registry.Unhandled, "")
		},
	})
}

// send routes msg from one of inst's output ports. The first target gets
// msg itself, every further target its own deep copy, so concurrently
// running nodes never share mutable values. A message without _msgid gets
// one here.
//
// It never waits: node code sends from Receive, from timers and while
// holding locks. Only sendWait does, for messages from outside.
func (inst *nodeInstance) send(port int, msg registry.Msg) {
	inst.route(inst.targets(port, msg), msg, false, nil)
}

// sendWait is send for a message from outside the flow (registry.SendWait):
// it waits while the flow is full, or fails if the flow drops messages then.
func (inst *nodeInstance) sendWait(ctx context.Context, port int, msg registry.Msg) error {
	targets := inst.targets(port, msg)
	if len(targets) == 0 {
		return ctx.Err()
	}
	fr := inst.fr
	if fr.sched.full() && !fr.sched.refuse && !fr.waitLogged.Swap(true) {
		slog.Info("flow is full, its sources wait", "flow", fr.id, "node", inst.id, "queue", fr.sched.limit)
	}
	if err := fr.sched.reserve(ctx, inst.ctx); err != nil {
		if errors.Is(err, registry.ErrFlowFull) {
			fr.lose(inst, 1)
		}
		return err
	}
	inst.route(targets, msg, true, nil)
	return nil
}

// sendTracked is sendWait for a message its sender keeps until it is handled
// (registry.NodeRuntime.SendTracked): t.Done is told once, when every node it
// went to is through with it. A message that is not sent is not lost.
func (inst *nodeInstance) sendTracked(ctx context.Context, port int, msg registry.Msg, t registry.Tracking) error {
	targets := inst.targets(port, msg)
	if len(targets) == 0 {
		return registry.ErrNotWired
	}
	if err := inst.fr.sched.reserve(ctx, inst.ctx); err != nil {
		return err
	}
	inst.route(targets, msg, true, newReceipt(len(targets), t))
	return nil
}

// forwardTracked is sendTracked without waiting, for a message from inside
// the flow (registry.NodeRuntime.ForwardTracked).
func (inst *nodeInstance) forwardTracked(port int, msg registry.Msg, t registry.Tracking) error {
	targets := inst.targets(port, msg)
	if len(targets) == 0 {
		return registry.ErrNotWired
	}
	inst.route(targets, msg, false, newReceipt(len(targets), t))
	return nil
}

// newReceipt returns the receipt for each of the given number of targets;
// t.Done is told once, when all are through.
func newReceipt(targets int, t registry.Tracking) *receipt {
	if targets > 1 {
		var mu sync.Mutex
		left, first, all := targets, error(nil), t.Done
		t.Done = func(err error) {
			mu.Lock()
			if left--; first == nil {
				first = err
			}
			over, err := left == 0, first
			mu.Unlock()
			if over {
				all(err)
			}
		}
	}
	return (*receipt)(&t)
}

// targets returns the instances wired to one of inst's output ports.
func (inst *nodeInstance) targets(port int, msg registry.Msg) []*nodeInstance {
	wires := inst.wires.Load()
	if wires == nil || port < 0 || port >= len(*wires) || msg == nil {
		return nil
	}
	return (*wires)[port]
}

// route queues msg for every target. With reserved set the scheduler holds
// room for the first one. The receipt, if set, is for each target.
func (inst *nodeInstance) route(targets []*nodeInstance, msg registry.Msg, reserved bool, r *receipt) {
	if len(targets) == 0 {
		return
	}
	if _, ok := msg["_msgid"]; !ok {
		msg["_msgid"] = newMsgID()
	}
	if inst.input == nil || inst.fr.engine.config.Tracer != nil {
		inst.traceSent(msg)
	}
	enqueue := func(i int, m registry.Msg) {
		inst.fr.enqueue(delivery{target: targets[i], msg: m, receipt: r}, reserved && i == 0)
	}
	if len(targets) == 1 {
		enqueue(0, msg)
		return
	}
	// All copies are made before the first target gets msg itself: it may
	// change it at once.
	copies := make([]registry.Msg, len(targets))
	copies[0] = msg
	for i := 1; i < len(targets); i++ {
		copies[i] = registry.CloneMsg(msg)
	}
	for i, m := range copies {
		enqueue(i, m)
	}
}

// newMsgID returns a random 16 hex digit message ID, the shape of
// Node-RED's _msgid.
func newMsgID() string {
	return fmt.Sprintf("%016x", rand.Uint64())
}

// deliver hands msg to the input of the node with the full ID nodeID. It is the
// one place that resolves a node by ID at runtime (Link nodes, editor
// injection); routing across flows will extend the lookup here. A message
// from outside is refused when the flow is full.
func (fr *flowRuntime) deliver(nodeID string, msg registry.Msg, outside bool) bool {
	target := fr.entry(nodeID)
	if target == nil || target.input == nil || msg == nil {
		return false
	}
	if _, ok := msg["_msgid"]; !ok {
		msg["_msgid"] = newMsgID()
	}
	if !outside {
		return fr.enqueue(delivery{target: target, msg: msg}, false)
	}
	ok, full := fr.sched.pushWithin(delivery{target: target, msg: msg})
	if full {
		fr.lose(target, 1)
	}
	return ok
}

// enqueue queues a message for a node without waiting. A stopped flow
// refuses it; beyond the scheduler's hard limit it is lost and counted.
func (fr *flowRuntime) enqueue(d delivery, reserved bool) bool {
	ok, full := fr.sched.push(d, reserved)
	if full {
		fr.lose(d.target, 1)
	}
	if !ok {
		d.lost()
	}
	return ok
}

// lose counts n messages that inst could not send or did not get. The
// metrics loop tells the editor (reportLosses).
func (fr *flowRuntime) lose(inst *nodeInstance, n int) {
	if n <= 0 {
		return
	}
	inst.dropped.Add(uint64(n))
	fr.engine.droppedMessages.Add(uint64(n))
	total := fr.dropped.Add(uint64(n))
	if before := total - uint64(n); before == 0 || before/1000 != total/1000 {
		slog.Warn("messages lost", "flow", fr.id, "node", inst.id, "lost", total)
	}
}

// lossInterval is how often a node that keeps losing messages says so.
const lossInterval = 10 * time.Second

// reportLosses writes a debug entry for every node that lost messages since
// its last one. Only the metrics loop calls it.
func (fr *flowRuntime) reportLosses(now time.Time) {
	for _, inst := range fr.nodes() {
		lost := inst.dropped.Load()
		if lost == inst.lossShown || now.Sub(inst.lossShownAt) < lossInterval {
			continue
		}
		fr.showLoss(inst, lost-inst.lossShown, "the flow has too many messages waiting, or the node gave them up")
		inst.lossShown, inst.lossShownAt = lost, now
	}
}

func (fr *flowRuntime) showLoss(inst *nodeInstance, n uint64, reason string) {
	noun := "messages"
	if n == 1 {
		noun = "message"
	}
	fr.engine.recordDebug(DebugEvent{
		FlowID:   fr.id,
		NodeID:   inst.shown,
		NodeName: inst.name,
		NodeType: inst.typ,
		Level:    DebugLevelError,
		Payload:  fmt.Sprintf("%d %s lost: %s", n, noun, reason),
	})
}

// start calls every Starter and waits until every EagerlyReadyNode
// signalled ready (bounded by eagerReadyTimeout).
func (fr *flowRuntime) start() {
	fr.started = fr.hot || !fr.engine.passive.Load()
	fr.startNodes(fr.nodes())
}

// startNodes calls Start of every Starter in insts, each in a goroutine of
// its own with the instance's context, and waits until every
// EagerlyReadyNode signalled ready (bounded by eagerReadyTimeout). In a passive
// engine only the hot ones start (passive.go). Must be called with e.mu held.
func (fr *flowRuntime) startNodes(all map[string]*nodeInstance) {
	insts := make(map[string]*nodeInstance, len(all))
	for id, inst := range all {
		if inst.hot || !fr.engine.passive.Load() {
			insts[id] = inst
		}
	}
	for _, inst := range insts {
		if opener, ok := inst.node.(registry.Opener); ok {
			if err := opener.Open(inst.rt); err != nil {
				fr.startFailed(inst, err)
			}
		}
	}
	var ready sync.WaitGroup
	for _, inst := range insts {
		starter, ok := inst.node.(registry.Starter)
		if !ok {
			continue
		}
		inst.started = make(chan struct{})
		ctx := registry.WithRuntime(inst.ctx, inst.rt)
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
					slog.Warn("node did not signal ready in time, proceeding", "flow", fr.id, "node", id, "timeout", eagerReadyTimeout)
				}
			}(inst.id)
		}
		fr.wg.Add(1)
		go func(inst *nodeInstance, starter registry.Starter, ctx context.Context) {
			defer fr.wg.Done()
			defer close(inst.started)
			if err := starter.Start(ctx, inst.rt); err != nil {
				fr.startFailed(inst, err)
			}
		}(inst, starter, ctx)
	}
	ready.Wait()
}

// startFailed reports a node that could not start (a port in use, a missing
// config node): the flow runs on without it, so whoever deployed it has to
// see it in the editor.
func (fr *flowRuntime) startFailed(inst *nodeInstance, err error) {
	slog.Warn("node could not start", "flow", fr.id, "node", inst.id, "err", err)
	if inst.ctx.Err() == nil {
		inst.rt.Error(err, nil)
	}
}

// execute runs one Receive call and reports its outcome: on return, or
// later when the node deferred completion (registry.Defer). t is the
// message's turn in its lane, nil without one. It reports true when the
// turn lasts until the deferred completion.
func (fr *flowRuntime) execute(d delivery, t *turn) (held bool) {
	inst, msg := d.target, d.msg
	if !d.entered {
		fr.passOn(d)
		return false
	}
	defer inst.leave()
	if inst.ctx.Err() != nil {
		fr.passOn(d)
		return false
	}
	if d.receipt != nil && d.receipt.Void != nil && d.receipt.Void() {
		d.receipt.Done(registry.ErrVoid)
		return false
	}
	inst.messages.Add(1)

	var span *tracing.Span
	var out registry.Output = inst.rt
	if fr.engine.config.Tracer != nil {
		span, out = inst.receiveSpan(msg)
	}

	// Completion handlers (Catch, Complete) and the flow's failed messages get
	// the message as it arrived.
	// The node owns msg and may change or send it, so they get a copy, made
	// only when someone wants it.
	var snapshot registry.Msg
	if fr.keep != KeepFailedOff || inst.sc.wantsErrors() || inst.sc.events.HasCompleteHandlers() {
		snapshot = registry.CloneMsg(msg)
	}

	// A strict order lasts until the message is complete; otherwise a node
	// that waits for something may let the next message start.
	strict := t != nil && inst.processing != ProcessingAuto
	c := &completion{fr: fr, inst: inst, msg: snapshot, receipt: d.receipt, start: time.Now(), span: span}
	var allowNext func()
	if strict {
		c.turn = t
	} else if t != nil {
		allowNext = func() { fr.sched.endTurn(t) }
	}
	ctx, cancel := context.WithTimeout(fr.ctx, inst.timeout)
	defer cancel()
	ctx = registry.WithRuntime(ctx, inst.rt)
	ex := registry.Execution{Defer: c.deferCompletion, AllowNext: allowNext, Span: span}
	if d.receipt != nil {
		ex.Entry = d.receipt.Entry
	}
	ctx = registry.WithExecution(ctx, ex)

	err := inst.input.Receive(ctx, msg, out)
	if err != nil || !c.deferred.Load() {
		c.finish(err)
		return false
	}
	return strict
}

// passOn handles a message whose node just ended: its successor gets it if a
// deploy replaced the node, otherwise (the node was removed, the flow stops)
// it is lost.
func (fr *flowRuntime) passOn(d delivery) {
	if !fr.sched.giveBack(d) {
		fr.lose(d.target, 1)
		d.lost()
	}
}

// enter counts a Receive call; it reports false for a retired instance.
func (inst *nodeInstance) enter() bool {
	inst.mu.Lock()
	defer inst.mu.Unlock()
	if inst.retired {
		return false
	}
	inst.running++
	return true
}

// leave ends a Receive call counted by enter.
func (inst *nodeInstance) leave() {
	inst.mu.Lock()
	defer inst.mu.Unlock()
	inst.running--
	if inst.retired && inst.running == 0 {
		close(inst.idle)
	}
}

// completion reports one message's outcome exactly once.
type completion struct {
	fr       *flowRuntime
	inst     *nodeInstance
	msg      registry.Msg
	turn     *turn // ends with the completion; nil if it does not wait for it
	deferred atomic.Bool
	once     sync.Once
	receipt  *receipt
	start    time.Time
	span     *tracing.Span
}

func (c *completion) deferCompletion() func(error) {
	c.deferred.Store(true)
	return c.finish
}

func (c *completion) finish(err error) {
	c.once.Do(func() {
		now := time.Now()
		c.inst.runtime.add(now.Sub(c.start))
		c.span.End(err)
		defer c.fr.sched.endTurn(c.turn)
		onFailure := registry.Unhandled
		if c.receipt != nil {
			onFailure = c.receipt.handling(err)
			defer c.receipt.Done(err)
		}
		if err != nil {
			c.fr.fail(c.inst, c.msg, err, onFailure, c.span.TraceID())
			return
		}
		c.inst.sc.events.PublishComplete(registry.NodeCompleteEvent{
			FlowID:    c.fr.id,
			NodeID:    c.inst.local,
			NodeType:  c.inst.typ,
			Msg:       c.msg,
			Stored:    c.inst.isBuffer(),
			Timestamp: now.UTC(),
		})
	})
}

// fail records a failed message: counter, log, debug entry, Catch nodes
// (of the node's scope, or escalated, see scope.publishError), and the
// flow's failed messages (failed.go). handling is what the sender does, trace the
// ID of the message's trace, if it is recorded.
func (fr *flowRuntime) fail(inst *nodeInstance, msg registry.Msg, err error, handling registry.Handling, trace string) {
	inst.errors.Add(1)
	log := slog.Default()
	if trace != "" {
		log = log.With("trace", trace)
	}
	log.Warn("node execution failed", "flow", fr.id, "node", inst.id, "type", inst.typ, "err", err)
	fr.engine.recordDebug(DebugEvent{
		FlowID:   fr.id,
		NodeID:   inst.shown,
		NodeName: inst.name,
		NodeType: inst.typ,
		Level:    DebugLevelError,
		Payload:  err.Error(),
	})
	evt := registry.NodeErrorEvent{
		FlowID:    fr.id,
		NodeID:    inst.local,
		NodeType:  inst.typ,
		Err:       err,
		Msg:       msg,
		Timestamp: time.Now().UTC(),
	}
	handling = max(handling, inst.sc.events.PublishFailure(evt))
	if handling != registry.Quiet {
		handling = max(handling, inst.sc.publishError(evt))
	}
	fr.keepFailed(inst, msg, err, handling)
}

// stop cancels the runtime, discards the messages that did not start yet,
// waits for Start goroutines and for running Receive calls, for at most
// timeout in all, and closes every node. It always terminates, also when a node ignores its context.
func (fr *flowRuntime) stop(timeout time.Duration) {
	// In this order: a message that ends because of the cancellation must not
	// let the next one start.
	fr.sched.stop()
	fr.cancel()
	fr.discardQueued()
	deadline := time.Now().Add(timeout)
	if !waitTimeout(&fr.wg, timeout) {
		slog.Warn("nodes still starting or running after undeploy", "flow", fr.id)
	}
	if !waitTimeout(&fr.sched.workers, time.Until(deadline)) {
		slog.Warn("node executions still running after undeploy", "flow", fr.id)
	}
	fr.closeNodes()
}

// discardQueued counts and shows the messages that were still waiting when
// the flow stopped.
func (fr *flowRuntime) discardQueued() {
	for _, inst := range fr.nodes() {
		fr.discardQueuedFor(inst, "the flow stopped before they had their turn")
	}
}

func (fr *flowRuntime) discardQueuedFor(inst *nodeInstance, reason string) {
	gone := fr.sched.discard(inst)
	if len(gone) == 0 {
		return
	}
	fr.lose(inst, len(gone))
	fr.showLoss(inst, uint64(len(gone)), reason)
	for _, l := range gone {
		delivery{receipt: l.receipt}.lost()
	}
}

// closeNodes calls Close on every Closeable node, best effort: a failing
// Close is logged and does not keep the rest from being released.
func (fr *flowRuntime) closeNodes() {
	for _, inst := range fr.nodes() {
		closeNode(fr.id, inst)
	}
}

// closeNode calls Close if the node is Closeable; an error is logged.
func closeNode(flowID string, inst *nodeInstance) {
	closer, ok := inst.node.(registry.Closeable)
	if !ok {
		return
	}
	if err := closer.Close(); err != nil {
		slog.Warn("node Close returned an error", "flow", flowID, "node", inst.id, "err", err)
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
	for _, inst := range fr.nodes() {
		if m := out[inst.shown].plus(inst); m != (NodeMetrics{}) {
			out[inst.shown] = m
		}
	}
	return out
}
