package engine

import (
	"context"

	"github.com/GrimbiXcode/Go-RED/internal/registry"
	"github.com/GrimbiXcode/Go-RED/internal/tracing"
)

// startSpan begins a step of inst after the one parent names.
func (inst *nodeInstance) startSpan(parent, name string, kind tracing.Kind) (*tracing.Span, string) {
	span, next := inst.fr.engine.config.Tracer.Start(parent, name, kind)
	if span == nil {
		return nil, next
	}
	span.Set("gored.flow.id", inst.fr.id)
	if name := inst.fr.name.Load(); name != nil && *name != "" {
		span.Set("gored.flow.name", *name)
	}
	span.Set("gored.node.id", inst.shown)
	span.Set("gored.node.type", inst.typ)
	return span, next
}

// spanName is what the steps of inst are called.
func (inst *nodeInstance) spanName() string {
	name := inst.name
	if name == "" {
		name = inst.typ
	}
	if inst.isBuffer() {
		name += " (buffer)"
	}
	return name
}

// receiveSpan begins the step of inst handling msg, and marks msg for the
// steps that follow.
func (inst *nodeInstance) receiveSpan(msg registry.Msg) (*tracing.Span, registry.Output) {
	parent, _ := msg[registry.KeyTrace].(string)
	span, next := inst.startSpan(parent, inst.spanName(), tracing.Internal)
	msg[registry.KeyTrace] = next
	return span, tracedOutput{inst.rt, next}
}

// traceSent marks a message that inst sends without having got it from another
// node: a trace begins, or goes on from another server, with a step of inst.
func (inst *nodeInstance) traceSent(msg registry.Msg) {
	remote, isRemote := msg[registry.KeyTrace].(registry.RemoteTrace)
	if inst.fr.engine.config.Tracer == nil {
		if isRemote {
			delete(msg, registry.KeyTrace)
		}
		return
	}
	if _, marked := msg[registry.KeyTrace].(string); marked {
		return
	}
	kind := tracing.Internal
	if isRemote {
		kind = tracing.Consumer
	}
	span, next := inst.startSpan(string(remote), inst.spanName(), kind)
	span.End(nil)
	msg[registry.KeyTrace] = next
}

// tracedOutput is the output of one Receive call: a message the node makes
// anew belongs to the trace of the one it got.
type tracedOutput struct {
	*registry.NodeRuntime
	traceparent string
}

func (o tracedOutput) mark(msg registry.Msg) {
	if msg == nil {
		return
	}
	if _, ok := msg[registry.KeyTrace]; !ok {
		msg[registry.KeyTrace] = o.traceparent
	}
}

func (o tracedOutput) Send(port int, msg registry.Msg) {
	o.mark(msg)
	o.NodeRuntime.Send(port, msg)
}

func (o tracedOutput) SendWait(ctx context.Context, port int, msg registry.Msg) error {
	o.mark(msg)
	return o.NodeRuntime.SendWait(ctx, port, msg)
}
