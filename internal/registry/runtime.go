package registry

import (
	"context"
	"fmt"
	"sync"
	"time"

	"github.com/GrimbiXcode/Go-RED/internal/hostguard"
	"github.com/GrimbiXcode/Go-RED/internal/tracing"
)

// Status is a node's status indicator in the editor, Node-RED's
// node.status({fill, shape, text}). Fill is red, green, yellow, blue or
// grey; Shape is dot or ring. The zero Status clears the indicator.
type Status struct {
	Fill  string
	Shape string
	Text  string
}

// DebugOutput is one entry for the editor's debug sidebar.
type DebugOutput struct {
	// Payload is what the sidebar shows: a message, a property or a text.
	Payload any
	// Topic is shown next to the entry.
	Topic string
	// Level is "debug" (default), "warn" or "error".
	Level string
}

// PointCommand is what somebody operated on a dashboard: the value a data
// point shall get.
type PointCommand struct {
	ID    uint64
	Path  string
	Name  string
	Value any // bool, float64, string or, of a form, map[string]any
	User  string
	At    time.Time
}

// PointSource is the node that writes to a data point, or takes its
// commands.
type PointSource struct {
	FlowID, NodeID, NodeName string
}

// PointSink connects nodes with the data points (internal/points), which
// dashboards show and operate.
type PointSink interface {
	// AttachPoint says that a running node writes to path, until detach is
	// called.
	AttachPoint(path string, src PointSource) (detach func())
	// WritePoint sets the value of the point.
	WritePoint(path string, value any, src PointSource) error
	// ListenPoint calls take for every command of the point until detach
	// is called. take must not block; it returns false when the command
	// did not get into the flow.
	ListenPoint(path string, src PointSource, take func(PointCommand) bool) (detach func())
}

// RuntimeOptions are the services the engine wires into a NodeRuntime. Every
// field is optional; a missing service makes the matching method a no-op,
// which is what node unit tests rely on.
type RuntimeOptions struct {
	FlowID, NodeID, NodeType, NodeName string

	// NodeContext, FlowContext and GlobalContext are the node's own, its
	// flow's and the global context scope.
	NodeContext, FlowContext, GlobalContext ContextStore

	// Context returns the node's view of scope in the named context store
	// (Node-RED's flow.get(key, store)). The empty name is the default
	// store, which the three fields above already hold; nil means only the
	// default store exists.
	Context func(scope ContextScope, store string) ContextStore

	// Env looks up an environment variable as the node sees it (flow
	// environment first). Nil means the process environment.
	Env func(name string) (string, bool)

	// Events is the flow's event bus (status, error, complete).
	Events *EventBus

	// Send routes a message from one of the node's output ports.
	Send func(port int, msg Msg)
	// SendWait is Send for messages from outside, see the function SendWait;
	// nil means Send.
	SendWait func(ctx context.Context, port int, msg Msg) error
	// SendTracked and Wired: see the methods of NodeRuntime.
	SendTracked func(ctx context.Context, port int, msg Msg, t Tracking) error
	// ForwardTracked implements NodeRuntime.ForwardTracked.
	ForwardTracked func(port int, msg Msg, t Tracking) error
	Wired          func(port int) bool
	// Lost counts messages from outside that the node had to discard.
	Lost func(n int)
	// Deliver hands a message to another node's input (link nodes): a node
	// of the same flow by ID, or a Link In of another running flow as
	// "flowID:nodeID".
	Deliver func(nodeID string, msg Msg) bool
	// FindLink resolves a Link In node by ID or name, first in the node's
	// own flow, then in every running flow, to a Deliver target.
	FindLink func(nameOrID string) (string, error)
	// GetNode returns another deployed node instance (config nodes).
	GetNode func(nodeID string) (Node, bool)
	// Debug writes a debug sidebar entry.
	Debug func(DebugOutput)
	// Status takes the node's status instead of Events; nil: Events.
	Status func(Status)
	// Points takes values for the dashboards.
	Points PointSink
	// Queue opens the node's queue on disk.
	Queue func() (Queue, error)
	// Notices shows notices and questions on the dashboards.
	Notices NoticeSink
	// Leads implements NodeRuntime.Leads; nil means always.
	Leads func() bool
	// Error reports a failed message; nil publishes a NodeErrorEvent on
	// Events instead.
	Error func(err error, msg Msg)
	// StartSpan implements NodeRuntime.StartSpan; nil if no traces are
	// recorded.
	StartSpan func(parent, name string, kind tracing.Kind) (*tracing.Span, string)
}

// NodeRuntime is a deployed node's handle on the engine, Node-RED's `node`
// object: it sends messages, reports status, warnings and errors, and gives
// access to context, environment and other nodes. The engine builds one per
// node instance and deploy and passes it to Receive and Start as their
// Output; the same pointer is reachable from their context through
// RuntimeFromContext (nodes/base.Runtime). All methods are safe for
// concurrent use and nil-safe, so a node unit-tested without an engine sees
// no-ops.
type NodeRuntime struct {
	FlowID, NodeID, NodeType, NodeName string

	// NodeContext, FlowContext and GlobalContext may be nil outside the
	// engine.
	NodeContext, FlowContext, GlobalContext ContextStore

	opts RuntimeOptions

	subsMu sync.Mutex
	subs   []Subscription
}

// NewNodeRuntime builds a runtime from opts.
func NewNodeRuntime(opts RuntimeOptions) *NodeRuntime {
	return &NodeRuntime{
		FlowID:        opts.FlowID,
		NodeID:        opts.NodeID,
		NodeType:      opts.NodeType,
		NodeName:      opts.NodeName,
		NodeContext:   opts.NodeContext,
		FlowContext:   opts.FlowContext,
		GlobalContext: opts.GlobalContext,
		opts:          opts,
	}
}

// Send sends msg on output port (zero-based). It implements Output.
func (r *NodeRuntime) Send(port int, msg Msg) {
	if r == nil || r.opts.Send == nil {
		return
	}
	r.opts.Send(port, msg)
}

// SendWait implements the function SendWait.
func (r *NodeRuntime) SendWait(ctx context.Context, port int, msg Msg) error {
	if r == nil || r.opts.SendWait == nil {
		r.Send(port, msg)
		return nil
	}
	return r.opts.SendWait(ctx, port, msg)
}

// Lost counts n messages that came from outside and that the node had to
// discard before it could send them. The editor shows them with those that
// the flow lost.
func (r *NodeRuntime) Lost(n int) {
	if r != nil && r.opts.Lost != nil {
		r.opts.Lost(n)
	}
}

// Deliver hands msg to the input of another node, as if a wire connected
// them (Link Out to Link In): nodeID is a node of the same flow, or
// "flowID:nodeID" for a Link In node of another running flow. It reports
// whether the target exists and is running.
func (r *NodeRuntime) Deliver(nodeID string, msg Msg) bool {
	if r == nil || r.opts.Deliver == nil {
		return false
	}
	return r.opts.Deliver(nodeID, msg)
}

// FindLink resolves a Link In node by ID or name (Link Call's dynamic
// target) to a Deliver target.
func (r *NodeRuntime) FindLink(nameOrID string) (string, error) {
	if r == nil || r.opts.FindLink == nil {
		return "", fmt.Errorf("no link in node %q", nameOrID)
	}
	return r.opts.FindLink(nameOrID)
}

// GetNode returns the live instance of another node in the same flow, for
// config nodes. Resolve it lazily in Receive or Start, never in SetConfig:
// deploy configures nodes in no particular order.
func (r *NodeRuntime) GetNode(nodeID string) (Node, bool) {
	if r == nil || r.opts.GetNode == nil {
		return nil, false
	}
	return r.opts.GetNode(nodeID)
}

// Debug writes an entry to the editor's debug sidebar.
func (r *NodeRuntime) Debug(out DebugOutput) {
	if r == nil || r.opts.Debug == nil {
		return
	}
	r.opts.Debug(out)
}

// Warn writes a warning to the debug sidebar (node.warn).
func (r *NodeRuntime) Warn(text string) {
	r.Debug(DebugOutput{Payload: text, Level: "warn"})
}

// Error reports err for msg without a returned error (node.error): the
// engine counts it, writes it to the debug sidebar and Catch nodes receive
// msg. msg may be nil for errors not tied to a message.
func (r *NodeRuntime) Error(err error, msg Msg) {
	if r == nil || err == nil {
		return
	}
	if r.opts.Error != nil {
		r.opts.Error(err, msg)
		return
	}
	if r.opts.Events != nil {
		r.opts.Events.PublishError(NodeErrorEvent{
			FlowID: r.FlowID, NodeID: r.NodeID, NodeType: r.NodeType,
			Err: err, Msg: msg, Timestamp: time.Now().UTC(),
		})
	}
}

func (r *NodeRuntime) pointSource() PointSource {
	return PointSource{FlowID: r.FlowID, NodeID: r.NodeID, NodeName: r.NodeName}
}

// AttachPoint announces that the node writes to the data point path for as
// long as it runs: call it from Start and detach when Start returns.
// Dashboards show a point nobody is attached to as stopped.
func (r *NodeRuntime) AttachPoint(path string) (detach func()) {
	if r == nil || r.opts.Points == nil {
		return func() {}
	}
	return r.opts.Points.AttachPoint(path, r.pointSource())
}

// ListenPoint takes the commands of the data point path for as long as the
// node runs: call it from Start and detach when Start returns. take must not
// block. Writing a point never causes a command, so there are no loops.
func (r *NodeRuntime) ListenPoint(path string, take func(PointCommand) bool) (detach func()) {
	if r == nil || r.opts.Points == nil {
		return func() {}
	}
	return r.opts.Points.ListenPoint(path, r.pointSource(), take)
}

// WritePoint sets the value of the data point path, for the dashboards.
func (r *NodeRuntime) WritePoint(path string, value any) error {
	if r == nil || r.opts.Points == nil {
		return nil
	}
	return r.opts.Points.WritePoint(path, value, r.pointSource())
}

// Status sets the node's status indicator (node.status). Status nodes in the
// flow receive it as well.
func (r *NodeRuntime) Status(s Status) {
	if r != nil && r.opts.Status != nil {
		r.opts.Status(s)
		return
	}
	if r == nil || r.opts.Events == nil {
		return
	}
	r.opts.Events.PublishStatus(NodeStatusEvent{
		FlowID: r.FlowID, NodeID: r.NodeID, NodeType: r.NodeType,
		Status: s, Timestamp: time.Now().UTC(),
	})
}

// Context returns scope (node, flow or global) in the named context store.
// The empty name, a runtime without named stores and a store the engine
// does not know all give the default store (NodeContext, FlowContext,
// GlobalContext). The result may be nil outside the engine.
func (r *NodeRuntime) Context(scope ContextScope, store string) ContextStore {
	if r == nil {
		return nil
	}
	if store != "" && r.opts.Context != nil {
		if s := r.opts.Context(scope, store); s != nil {
			return s
		}
	}
	switch scope {
	case ContextScopeNode:
		return r.NodeContext
	case ContextScopeFlow:
		return r.FlowContext
	case ContextScopeGlobal:
		return r.GlobalContext
	}
	return nil
}

// Env returns the environment variable name as the node sees it: the flow's
// environment first, then what the server releases of the process environment
// (internal/hostguard).
func (r *NodeRuntime) Env(name string) (string, bool) {
	if r != nil && r.opts.Env != nil {
		return r.opts.Env(name)
	}
	return hostguard.LookupEnv(name)
}

// OnError subscribes to failed messages of every node in the flow, for the
// flow's lifetime. Call it once, from Start.
func (r *NodeRuntime) OnError(handler func(NodeErrorEvent)) {
	if r == nil || r.opts.Events == nil {
		return
	}
	r.track(r.opts.Events.OnError(handler))
}

// OnUncaught subscribes to the failed messages that no OnError handler took
// care of, for the lifetime of the node.
func (r *NodeRuntime) OnUncaught(handler func(NodeErrorEvent)) {
	if r == nil || r.opts.Events == nil {
		return
	}
	r.track(r.opts.Events.OnUncaught(handler))
}

// OnStatus subscribes to status changes of every node in the flow.
func (r *NodeRuntime) OnStatus(handler func(NodeStatusEvent)) {
	if r == nil || r.opts.Events == nil {
		return
	}
	r.track(r.opts.Events.OnStatus(handler))
}

// OnComplete subscribes to completed messages of every node in the flow.
func (r *NodeRuntime) OnComplete(handler func(NodeCompleteEvent)) {
	if r == nil || r.opts.Events == nil {
		return
	}
	r.track(r.opts.Events.OnComplete(handler))
}

func (r *NodeRuntime) track(sub Subscription) {
	r.subsMu.Lock()
	r.subs = append(r.subs, sub)
	r.subsMu.Unlock()
}

// Unsubscribe removes every event handler the node registered through
// this runtime. The engine calls it when it retires the node while its
// flow keeps running.
func (r *NodeRuntime) Unsubscribe() {
	if r == nil || r.opts.Events == nil {
		return
	}
	r.subsMu.Lock()
	subs := r.subs
	r.subs = nil
	r.subsMu.Unlock()
	r.opts.Events.Unsubscribe(subs...)
}

type runtimeContextKey struct{}

// WithRuntime returns a copy of ctx carrying rt.
func WithRuntime(ctx context.Context, rt *NodeRuntime) context.Context {
	return context.WithValue(ctx, runtimeContextKey{}, rt)
}

// RuntimeFromContext returns the NodeRuntime the engine attached to the
// context of Receive or Start.
func RuntimeFromContext(ctx context.Context) (*NodeRuntime, bool) {
	rt, ok := ctx.Value(runtimeContextKey{}).(*NodeRuntime)
	return rt, ok && rt != nil
}

// Leads reports whether this server is the one that acts: the active one of
// its standby group, or a server without a group. In a flow that also runs on
// the reserve it is false there.
func (rt *NodeRuntime) Leads() bool {
	return rt == nil || rt.opts.Leads == nil || rt.opts.Leads()
}
