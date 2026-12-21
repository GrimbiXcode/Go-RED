package serialrequest

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/GrimbiXcode/Go-RED/internal/nodes/nodetest"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/serialin"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/serialout"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

// fakePort is a serial-port config node without hardware; it covers the
// three nodes that use one.
type fakePort struct {
	written []any
	timeout time.Duration
	answer  any
	ok      bool
	hang    bool
}

func (p *fakePort) SetConfig(map[string]any) error { return nil }
func (p *fakePort) Path() string                   { return "/dev/x" }
func (p *fakePort) Control(registry.Msg) error     { return nil }
func (p *fakePort) Listen(ctx context.Context, _ *registry.NodeRuntime, data func(any)) {
	if data != nil {
		data("in")
	}
	<-ctx.Done()
}
func (p *fakePort) Write(_ context.Context, payload any) error {
	p.written = append(p.written, payload)
	return nil
}
func (p *fakePort) Request(ctx context.Context, payload any, timeout time.Duration) (any, bool, error) {
	p.timeout = timeout
	if p.hang {
		<-ctx.Done()
		return nil, false, ctx.Err()
	}
	return p.answer, p.ok, p.Write(ctx, payload)
}

func runtime(p *fakePort) *registry.NodeRuntime {
	return nodetest.Runtime(nil, registry.RuntimeOptions{GetNode: func(id string) (registry.Node, bool) { return p, id == "p" }})
}

func TestRequestMessage(t *testing.T) {
	n := &Node{}
	require.Error(t, n.SetConfig(map[string]any{}))
	require.NoError(t, n.SetConfig(map[string]any{"serial": "p"}))
	p := &fakePort{answer: "pong", ok: true}
	msg, err := nodetest.Single(t, nodetest.Context(runtime(p)), n, registry.Msg{"payload": "ping", "_msgid": "1", "timeout": 5.0, "keep": true})
	require.NoError(t, err)
	assert.Equal(t, registry.Msg{"payload": "pong", "status": "OK", "request_payload": "ping", "request_msgid": "1", "_msgid": "1", "port": "/dev/x", "timeout": 5.0, "keep": true}, msg)
	assert.Equal(t, 5*time.Millisecond, p.timeout)

	msg, err = nodetest.Single(t, nodetest.Context(runtime(&fakePort{})), n, registry.Msg{"payload": "ping"})
	require.NoError(t, err)
	assert.Equal(t, "ERR_TIMEOUT", msg["status"])
	assert.NotContains(t, msg, "payload")
}

func TestCancellation(t *testing.T) {
	n := &Node{port: "p"}
	ctx, cancel := context.WithTimeout(nodetest.Context(runtime(&fakePort{hang: true})), 20*time.Millisecond)
	defer cancel()
	_, err := nodetest.Run(ctx, n, registry.Msg{"payload": "x"})
	assert.ErrorIs(t, err, context.DeadlineExceeded)
	nodetest.Start(t, n, runtime(&fakePort{}), &nodetest.Recorder{})()
}

func TestSerialInAndOut(t *testing.T) {
	p := &fakePort{}
	in, out := &serialin.Node{}, &serialout.Node{}
	require.NoError(t, in.SetConfig(map[string]any{"serial": "p"}))
	require.NoError(t, out.SetConfig(map[string]any{"serial": "p"}))
	rec := &nodetest.Recorder{}
	stop := nodetest.Start(t, in, runtime(p), rec)
	assert.Equal(t, registry.Msg{"payload": "in", "port": "/dev/x"}, rec.WaitFor(t, 1, time.Second)[0].Msg)
	stop()
	_, err := nodetest.Run(nodetest.Context(runtime(p)), out, registry.Msg{"payload": "o"})
	require.NoError(t, err)
	assert.Equal(t, []any{"o"}, p.written)
	missing := nodetest.Context(nodetest.Runtime(nil, registry.RuntimeOptions{GetNode: func(string) (registry.Node, bool) { return nil, false }}))
	_, err = nodetest.Run(missing, out, registry.Msg{"payload": "o"})
	assert.ErrorContains(t, err, "not found")
}
