package registry

import (
	"context"
	"errors"
	"strconv"
	"time"

	"github.com/GrimbiXcode/Go-RED/internal/tracing"
)

// Msg is a message as a node sees it: the Node-RED msg object, a JSON-like
// map (payload, topic, parts, ...). Values are what encoding/json produces
// (float64, string, bool, nil, []any, map[string]any) plus a few Go values
// nodes attach on purpose (e.g. []byte payloads, an HTTP response handle).
type Msg = map[string]any

// Node is a configured node instance. Every node type implements it; what a
// node can do beyond holding its configuration is expressed by the optional
// interfaces below, which the engine detects by type assertion.
//
// The engine creates one instance per node and deploy with the type's
// NodeFactory, calls SetConfig once and, if that succeeds, starts the
// instance. SetConfig decodes and validates the editor configuration (JSON
// numbers are float64); an error fails the deploy.
type Node interface {
	SetConfig(config map[string]any) error
}

// NodeFactory creates an unconfigured node instance.
type NodeFactory func() Node

// Output sends messages from a node. port is the zero-based index of the
// node's output port (see OutputPortIDs). Send never blocks and is safe to
// call from any goroutine, during Receive and after it returned (timers,
// callbacks, listeners), for as long as the node is deployed; afterwards
// messages are dropped. The node hands the message over: it must not read
// or modify msg after Send.
type Output interface {
	Send(port int, msg Msg)
}

// InputNode is a node with an input port. The engine calls Receive for every
// message wired to the node, in the order they came: the next call starts
// when the current one returned or called AllowNext. A user can choose to
// have messages run at the same time (bounded per flow), so Receive must be
// safe for concurrent use.
//
// Receive may send any number of messages on any port through out, now or
// later. It owns msg (the engine clones messages on fan-out) and may modify
// and send it. Returning nil reports the message as handled (Complete
// nodes), returning an error reports it as failed (debug sidebar, Catch
// nodes). A node that finishes a message asynchronously calls Defer first.
//
// ctx is cancelled when the node's flow stops and when the per-execution
// timeout expires; it also carries the node's *NodeRuntime
// (RuntimeFromContext). Work that outlives Receive must not use ctx; it
// watches Start's context or stops in Close.
type InputNode interface {
	Node
	Receive(ctx context.Context, msg Msg, out Output) error
}

// Starter is a node that runs for as long as it is deployed: a listener, a
// subscription, a timer. The engine calls Start once per deploy in its own
// goroutine; Start must block until ctx is cancelled (undeploy, redeploy,
// shutdown), stop sending and release what it opened. out is the same
// Output Receive gets. ctx carries the node's *NodeRuntime.
type Starter interface {
	Node
	Start(ctx context.Context, out Output) error
}

// Opener is a config node that needs other config nodes to open what it
// offers (a WebSocket endpoint its listener and access profile): they cannot
// be looked up in SetConfig yet. The engine calls Open once per instance,
// after every node of the flow was configured and before any Start. An error
// is reported like that of Start; the flow runs without the node.
type Opener interface {
	Node
	Open(rt *NodeRuntime) error
}

// TimeLimited is an InputNode that bounds its Receive itself, because a
// message may take longer than the engine allows by default: a request with a
// long timeout, or one that is repeated. The engine gives Receive at least
// this long, asked once after SetConfig. The message occupies one of the
// flow's executions all the time, and its context still ends with the flow.
type TimeLimited interface {
	InputNode
	ReceiveTimeout() time.Duration
}

// Closeable is a node holding resources (connections, timers, queued
// messages) that must be released when its flow stops. The engine calls
// Close exactly once per instance, after the flow context is cancelled,
// Start has returned and running Receive calls have finished (or timed out),
// and also when a deploy fails after the instance was configured.
type Closeable interface {
	Close() error
}

// EagerlyReadyNode is a Starter whose Start does synchronous setup other
// nodes' first messages could race against (subscribing to this flow's
// events). Deploy waits until Start calls SignalReady(ctx), bounded by the
// engine's timeout, so a message injected right after Deploy is observed.
// Catch, Status and Complete implement it. Not for nodes whose readiness
// depends on an external source (listeners, brokers).
type EagerlyReadyNode interface {
	Starter
	EagerlyReady()
}

// OutputPortIDs returns the IDs of a node's output ports in index order, the
// mapping between Output.Send's port index and the SourcePort of a flow
// connection. It mirrors outputPortIds in web/src/schema/ports.ts:
//
//   - a type with OutputsFrom has one port per element of that config array
//     (at least OutputsFrom.Min), or as many as that number property says
//     (OutputsFrom.Min while it is missing), with IDs "0", "1", ...;
//   - otherwise the declared Outputs in order;
//   - a type that declares neither inputs nor outputs gets one "output" port.
func OutputPortIDs(meta NodeMetadata, config map[string]any) []string {
	if from := meta.OutputsFrom; from != nil {
		n := from.Min
		switch v := config[from.Property].(type) {
		case []any:
			n = max(len(v), from.Min)
		case float64:
			n = max(int(v), 0)
		case int:
			n = max(v, 0)
		}
		ids := make([]string, n)
		for i := range ids {
			ids[i] = strconv.Itoa(i)
		}
		return ids
	}
	if len(meta.Outputs) == 0 && len(meta.Inputs) == 0 {
		return []string{"output"}
	}
	ids := make([]string, len(meta.Outputs))
	for i, port := range meta.Outputs {
		ids[i] = port.ID
	}
	return ids
}

// CloneMsg returns a deep copy of msg: nested maps and slices are copied,
// []byte payloads too; other values (numbers, strings, handles such as an
// HTTP response) are shared. The engine uses it when one message fans out to
// several nodes, so concurrently running nodes never share mutable state.
func CloneMsg(msg Msg) Msg {
	if msg == nil {
		return nil
	}
	out := make(Msg, len(msg))
	for k, v := range msg {
		out[k] = cloneValue(v)
	}
	return out
}

// CloneValue deep-copies v the way CloneMsg copies a message's values.
// Persistent context stores use it so a stored value never changes behind
// their back.
func CloneValue(v any) any { return cloneValue(v) }

func cloneValue(v any) any {
	switch t := v.(type) {
	case map[string]any:
		return CloneMsg(t)
	case []any:
		out := make([]any, len(t))
		for i, e := range t {
			out[i] = cloneValue(e)
		}
		return out
	case []byte:
		return append([]byte(nil), t...)
	case []string:
		return append([]string(nil), t...)
	case map[string]string:
		out := make(map[string]string, len(t))
		for k, s := range t {
			out[k] = s
		}
		return out
	default:
		return v
	}
}

// Execution is what the engine attaches to the context of one Receive call.
// Everything may be nil.
type Execution struct {
	// Defer is called at most once, by the function Defer, and returns the
	// completion function.
	Defer func() func(error)
	// AllowNext lets the node's next message start.
	AllowNext func()
	// Entry is set if the sender keeps the message on disk.
	Entry *Entry
	// Span is the message's step in its trace, see SpanOf.
	Span *tracing.Span
}

// Entry identifies a message that a queue or a buffer sends to a node. It is
// the same when the message comes again.
type Entry struct {
	ID int64     // rises with every message
	At time.Time // when it came, in milliseconds
}

// EntryOf returns the entry of the message whose Receive call has the context
// ctx. A node uses it to do the same again when the message comes again.
func EntryOf(ctx context.Context) (Entry, bool) {
	if ex, ok := ctx.Value(executionKey{}).(*Execution); ok && ex.Entry != nil {
		return *ex.Entry, true
	}
	return Entry{}, false
}

type executionKey struct{}

// WithExecution attaches the hooks of one Receive call to ctx. It is the
// engine's side of Defer and AllowNext.
func WithExecution(ctx context.Context, ex Execution) context.Context {
	return context.WithValue(ctx, executionKey{}, &ex)
}

// AllowNext tells the engine that the rest of the current Receive call (ctx
// is its context) does not depend on the order of messages: the node's next
// message may start now. A node calls it before it waits for something that
// other messages need not wait for, such as an HTTP answer; everything it
// did before happens in the order the messages came. Without the call the
// next message starts when Receive returns. A user can ask for a strict
// order in the node's settings, then the call has no effect.
func AllowNext(ctx context.Context) {
	if ex, ok := ctx.Value(executionKey{}).(*Execution); ok && ex.AllowNext != nil {
		ex.AllowNext()
	}
}

// ErrFlowFull is returned by SendWait when the flow is set to lose messages
// rather than make their source wait, and it has too many.
var ErrFlowFull = errors.New("the flow has too many messages waiting")

// waitingOutput is an Output that can make the sender wait.
type waitingOutput interface {
	SendWait(ctx context.Context, port int, msg Msg) error
}

// SendWait sends a message that comes from outside the flow: a request, a
// line from a connection, a timer. While too many messages wait in the
// flow it waits, so that the source slows down instead of messages getting
// lost, until ctx ends. Every source sends with it from its own goroutine.
//
// Never call it from Receive, or while holding something the flow needs to
// make progress: use Output.Send there. An error means that the message was
// not sent; a loss (ErrFlowFull) has been counted already. An Output that
// cannot wait (unit tests) just sends.
func SendWait(ctx context.Context, out Output, port int, msg Msg) error {
	if w, ok := out.(waitingOutput); ok {
		return w.SendWait(ctx, port, msg)
	}
	out.Send(port, msg)
	return nil
}

// Defer tells the engine that the message handled by the current Receive
// call (ctx is Receive's context) completes later: it is reported as done or
// failed when the returned function is called, not when Receive returns.
// Call the function exactly once, from any goroutine; later calls are
// ignored. If Receive returns an error after Defer, that error completes the
// message and the function becomes a no-op. Without an engine (unit tests)
// Defer returns a no-op.
func Defer(ctx context.Context) func(error) {
	if ex, ok := ctx.Value(executionKey{}).(*Execution); ok && ex.Defer != nil {
		return ex.Defer()
	}
	return func(error) {}
}
