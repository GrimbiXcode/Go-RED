// Package endpointtest sets up an OPC UA endpoint with a server for tests of
// the nodes that use one.
package endpointtest

import (
	"context"
	"maps"
	"net"
	"sync"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/GrimbiXcode/Go-RED/internal/nodes/nodetest"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/opcuaendpoint"
	"github.com/GrimbiXcode/Go-RED/internal/opcua/opcuatest"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

// Fixture is the runtime of a node that finds the endpoint as "plc".
type Fixture struct {
	*opcuatest.Server
	RT *registry.NodeRuntime

	mu       sync.Mutex
	errs     []string
	statuses []string
}

// ID is the node ID of something the server has.
func ID(name string) string { return "nsu=" + opcuatest.Namespace + ";s=" + name }

// New starts a server and an endpoint with the values speed, count and fault.
// config adds to the settings of the endpoint.
func New(t testing.TB, config map[string]any) *Fixture {
	t.Helper()
	f := &Fixture{Server: opcuatest.New(t, nil)}
	f.connect(t, f.URL(), config)
	return f
}

// Silent is an endpoint whose server accepts connections and never answers.
func Silent(t testing.TB) *Fixture {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { _ = l.Close() })
	f := &Fixture{}
	f.connect(t, "opc.tcp://"+l.Addr().String(), map[string]any{"timeoutMs": 60000.0, "writes": "all", "methods": true})
	return f
}

func (f *Fixture) connect(t testing.TB, url string, config map[string]any) {
	all := map[string]any{"url": url, "security": "none", "timeoutMs": 3000.0, "values": []any{
		map[string]any{"name": "speed", "nodeId": ID("Speed"), "unit": "m/s"},
		map[string]any{"name": "count", "nodeId": ID("Count")},
	}}
	maps.Copy(all, config)
	endpoint := &opcuaendpoint.Node{}
	require.NoError(t, endpoint.SetConfig(all))
	require.NoError(t, endpoint.Open(registry.NewNodeRuntime(registry.RuntimeOptions{})))
	t.Cleanup(func() { _ = endpoint.Close() })
	f.RT = nodetest.Runtime(nil, registry.RuntimeOptions{FlowID: "f", NodeID: "n", Events: registry.NewEventBus(),
		GetNode: func(id string) (registry.Node, bool) { return endpoint, id == "plc" }})
	f.RT.OnError(func(e registry.NodeErrorEvent) {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.errs = append(f.errs, e.Err.Error())
	})
	f.RT.OnStatus(func(e registry.NodeStatusEvent) {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.statuses = append(f.statuses, e.Status.Fill+" "+e.Status.Text)
	})
}

// Errors are what the node reported so far.
func (f *Fixture) Errors() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.errs...)
}

// Statuses are what the node showed so far.
func (f *Fixture) Statuses() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.statuses...)
}

// Context carries the runtime.
func (f *Fixture) Context() context.Context { return nodetest.Context(f.RT) }
