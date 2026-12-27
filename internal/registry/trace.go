package registry

import (
	"context"

	"github.com/GrimbiXcode/Go-RED/internal/tracing"
)

// KeyTrace is the message property that says which step of a trace the message
// comes from, as a W3C traceparent. The engine sets it on a server that records
// traces; nodes that pass a message on to another server send it along.
const KeyTrace = "_traceparent"

// RemoteTrace is the value of KeyTrace that a node gives a message from another
// server: what that one sent. The engine makes a step of its own of it, or
// removes it if this server records no traces.
type RemoteTrace string

// NoteRemoteTrace puts the traceparent another server sent, if it is one, into
// the message made of what it sent.
func NoteRemoteTrace(msg Msg, traceparent string) {
	if tracing.Valid(traceparent) {
		msg[KeyTrace] = RemoteTrace(traceparent)
	}
}

// Traceparent returns what to send along with msg to another server, empty for
// nothing.
func Traceparent(msg Msg) string {
	if text, ok := msg[KeyTrace].(string); ok && tracing.Valid(text) {
		return text
	}
	return ""
}

// SpanOf returns the span of the message whose Receive call has the context
// ctx, for a node that knows more about it than the engine. Without one it is
// nil, whose methods do nothing.
func SpanOf(ctx context.Context) *tracing.Span {
	if ex, ok := ctx.Value(executionKey{}).(*Execution); ok {
		return ex.Span
	}
	return nil
}

// StartSpan begins a step that no Receive call stands for, such as a request
// until it is answered: the node ends it and puts the traceparent into
// msg[KeyTrace], unless it is empty. parent is what the other server sent.
func (r *NodeRuntime) StartSpan(parent, name string, kind tracing.Kind) (span *tracing.Span, traceparent string) {
	if r == nil || r.opts.StartSpan == nil {
		return nil, ""
	}
	return r.opts.StartSpan(parent, name, kind)
}
