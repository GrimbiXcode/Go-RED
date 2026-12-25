package websocketin

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/GrimbiXcode/Go-RED/internal/nodes/nodetest"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// fakeServer implements Provider (and registry.Node, since
// NodeRuntime.GetNode returns that interface) without a real connection.
type fakeServer struct {
	mu       sync.Mutex
	handlers []func([]byte, bool)
	removed  bool
}

func (f *fakeServer) OnMessage(handler func(data []byte, isText bool)) func() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.handlers = append(f.handlers, handler)
	return func() {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.removed = true
	}
}

func (f *fakeServer) fire(data []byte, isText bool) {
	f.mu.Lock()
	handlers := append([]func([]byte, bool){}, f.handlers...)
	f.mu.Unlock()
	for _, h := range handlers {
		h(data, isText)
	}
}

func (f *fakeServer) SetConfig(config map[string]interface{}) error { return nil }

func (f *fakeServer) registered() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.handlers) > 0
}

// runtimeWith returns a runtime whose GetNode finds fs under "s1" (fs may
// be nil for none).
func runtimeWith(fs *fakeServer) *registry.NodeRuntime {
	return registry.NewNodeRuntime(registry.RuntimeOptions{
		FlowID: "f1", NodeID: "wsin-1", NodeType: "websocket in",
		GetNode: func(nodeID string) (registry.Node, bool) {
			if fs != nil && nodeID == "s1" {
				return fs, true
			}
			return nil, false
		},
	})
}

func TestNode_Validate(t *testing.T) {
	assert.Error(t, (&Node{}).Validate())
	assert.NoError(t, (&Node{Server: "s1"}).Validate())
}

func TestNode_SetConfig(t *testing.T) {
	n := &Node{}
	require.NoError(t, n.SetConfig(map[string]interface{}{"server": "s1"}))
	assert.Equal(t, "s1", n.Server)
	assert.Error(t, (&Node{}).SetConfig(map[string]interface{}{}))
}

func TestNode_Start_SendsOnMessage(t *testing.T) {
	fs := &fakeServer{}
	rec := &nodetest.Recorder{}
	nodetest.Start(t, &Node{Server: "s1"}, runtimeWith(fs), rec)

	require.Eventually(t, fs.registered, time.Second, 5*time.Millisecond)
	fs.fire([]byte("hello"), true)

	sent := rec.WaitFor(t, 1, time.Second)
	assert.Equal(t, 0, sent[0].Port)
	assert.Equal(t, "hello", sent[0].Msg["payload"])
	assert.Equal(t, true, sent[0].Msg["isText"])

	fs.fire([]byte("hello"), false)
	sent = rec.WaitFor(t, 2, time.Second)
	assert.Equal(t, []byte("hello"), sent[1].Msg["payload"], "a binary message is a buffer, also if it is text")
	assert.Equal(t, false, sent[1].Msg["isText"])
}

func TestNode_Start_NoRuntime_Errors(t *testing.T) {
	n := &Node{Server: "s1"}
	err := n.Start(context.Background(), &nodetest.Recorder{})
	assert.Error(t, err)
}

func TestNode_Start_UnknownServer_Errors(t *testing.T) {
	ctx := registry.WithRuntime(context.Background(), runtimeWith(nil))
	n := &Node{Server: "missing"}
	err := n.Start(ctx, &nodetest.Recorder{})
	assert.Error(t, err)
}

func TestNode_Start_TakesItsHandlerBack(t *testing.T) {
	server := &fakeServer{}
	ctx, cancel := context.WithCancel(registry.WithRuntime(context.Background(), runtimeWith(server)))
	done := make(chan error, 1)
	go func() { done <- (&Node{Server: "s1"}).Start(ctx, &nodetest.Recorder{}) }()
	require.Eventually(t, server.registered, time.Second, time.Millisecond)
	cancel()
	require.NoError(t, <-done)
	assert.True(t, server.removed)
}
