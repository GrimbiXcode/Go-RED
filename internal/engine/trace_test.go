package engine

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/GrimbiXcode/Go-RED/internal/registry"
	"github.com/GrimbiXcode/Go-RED/internal/tracing"
	"github.com/GrimbiXcode/Go-RED/internal/tracing/tracetest"
)

// traced runs source and nodes as a flow "f" named "Press".
func traced(t *testing.T, tracer *tracing.Tracer, source func(context.Context, registry.Output), nodes ...func(context.Context, registry.Msg, registry.Output) error) {
	t.Helper()
	reg := registry.NewNodeRegistry()
	flow := NewFlow("f", "Press")
	require.NoError(t, reg.RegisterFactory("src", func() registry.Node { return &sourceNode{start: source} }, registry.NodeMetadata{Type: "src"}))
	flow.Nodes["src"] = &Node{ID: "src", Type: "src"}
	prev := "src"
	for i, receive := range nodes {
		id := string(rune('a' + i))
		require.NoError(t, reg.RegisterFactory(id, func() registry.Node { return &recvNode{receive: receive} }, registry.NodeMetadata{Type: id}))
		flow.Nodes[id] = &Node{ID: id, Type: id, Name: "Node " + id}
		flow.Connections = append(flow.Connections, NodeConnection{ID: prev + id, SourceNode: prev, SourcePort: "output", TargetNode: id, TargetPort: "input"})
		prev = id
	}
	e := NewFlowEngine(EngineConfig{MessageBufferSize: 10, MaxInflightPerFlow: 8, DefaultTimeout: 2 * time.Second, Tracer: tracer}, reg)
	require.NoError(t, e.Start())
	t.Cleanup(func() { _ = e.Stop() })
	require.NoError(t, e.Deploy(flow))
}

type lockedBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *lockedBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *lockedBuffer) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

func sendOne(msg registry.Msg) func(context.Context, registry.Output) {
	return func(ctx context.Context, out registry.Output) { _ = registry.SendWait(ctx, out, 0, msg) }
}

func TestTrace_EveryNodeIsAStep(t *testing.T) {
	log := &lockedBuffer{}
	before := slog.Default()
	t.Cleanup(func() { slog.SetDefault(before) })
	slog.SetDefault(slog.New(slog.NewTextHandler(log, nil)))

	c := tracetest.Start(t, nil)
	traced(t, c.Tracer(t, 1), sendOne(registry.Msg{"payload": 1.0}),
		func(ctx context.Context, _ registry.Msg, out registry.Output) error {
			registry.SpanOf(ctx).Set("seen", "yes")
			out.Send(0, registry.Msg{"payload": "a message of its own"})
			return nil
		},
		func(ctx context.Context, msg registry.Msg, out registry.Output) error {
			done := registry.Defer(ctx)
			go func() { time.Sleep(20 * time.Millisecond); out.Send(0, msg); done(nil) }()
			return nil
		},
		func(context.Context, registry.Msg, registry.Output) error { return errors.New("broken") })

	got := c.Spans(t, 4)
	src, a, b, last := got["src"], got["Node a"], got["Node b"], got["Node c"]
	assert.Empty(t, src.ParentSpanID)
	for _, step := range [][2]tracetest.Span{{src, a}, {a, b}, {b, last}} {
		assert.Equal(t, step[0].TraceID, step[1].TraceID)
		assert.Equal(t, step[0].SpanID, step[1].ParentSpanID, step[1].Name)
	}
	assert.Equal(t, []any{"f", "Press", "a", "a", "yes"}, []any{a.Get("gored.flow.id"), a.Get("gored.flow.name"), a.Get("gored.node.id"), a.Get("gored.node.type"), a.Get("seen")})
	assert.GreaterOrEqual(t, b.End-b.Start, (20 * time.Millisecond).Nanoseconds(), "until it is through")
	assert.Zero(t, b.Status.Code)
	assert.Equal(t, 2, last.Status.Code)
	assert.Equal(t, "broken", last.Status.Message)
	assert.Eventually(t, func() bool { return strings.Contains(log.String(), "trace="+last.TraceID) }, time.Second, time.Millisecond)
}

func TestTrace_FromAnotherServer(t *testing.T) {
	const remote = "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01"
	msg := func() registry.Msg {
		m := registry.Msg{}
		registry.NoteRemoteTrace(m, remote)
		return m
	}
	got := make(chan registry.Msg, 1)
	keep := func(_ context.Context, msg registry.Msg, _ registry.Output) error { got <- msg; return nil }

	c := tracetest.Start(t, nil)
	traced(t, c.Tracer(t, 0), sendOne(msg()), keep)
	spans := c.Spans(t, 2)
	assert.Equal(t, "00f067aa0ba902b7", spans["src"].ParentSpanID)
	assert.Equal(t, tracing.Consumer, spans["src"].Kind)
	assert.Equal(t, spans["src"].SpanID, spans["Node a"].ParentSpanID)
	assert.Equal(t, "00-4bf92f3577b34da6a3ce929d0e0e4736-"+spans["Node a"].SpanID+"-01", registry.Traceparent(<-got))

	traced(t, nil, sendOne(msg()), keep)
	assert.NotContains(t, <-got, registry.KeyTrace, "without tracing nothing of it is left")
}

func TestTrace_NotRecorded(t *testing.T) {
	c := tracetest.Start(t, nil)
	tracer := c.Tracer(t, 0)
	got := make(chan registry.Msg, 1)
	traced(t, tracer, sendOne(registry.Msg{}),
		func(_ context.Context, _ registry.Msg, out registry.Output) error {
			out.Send(0, registry.Msg{})
			return nil
		},
		func(_ context.Context, msg registry.Msg, _ registry.Output) error { got <- msg; return nil })
	assert.Regexp(t, `^00-[0-9a-f]{32}-[0-9a-f]{16}-00$`, registry.Traceparent(<-got), "other servers are told")
	tracer.Close(t.Context())
	sent, dropped := tracer.Counts()
	assert.Zero(t, sent+dropped)
}
