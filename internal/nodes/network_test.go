package nodes_test

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/GrimbiXcode/Go-RED/internal/hostguard"
	"github.com/GrimbiXcode/Go-RED/internal/knx"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/bacnetdevice"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/knxgateway"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/logixplc"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/modbusdevice"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/nodetest"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/opcuaendpoint"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/s7plc"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/websocketclient"
	"github.com/GrimbiXcode/Go-RED/internal/opcua"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
	"github.com/GrimbiXcode/Go-RED/internal/s7"
)

// Every node that connects to others goes through hostguard; mqtt-broker has
// tests of its own. "localhost" shows that the address a name resolves to
// counts, not only the name.
func TestNodesConnectOnlyToReleasedTargets(t *testing.T) {
	reached := make(chan string, 100)
	server := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) { reached <- r.URL.Path }))
	defer server.Close()
	server.Config.ConnState = func(net.Conn, http.ConnState) { reached <- "connection" }
	_, p, _ := net.SplitHostPort(strings.TrimPrefix(server.URL, "http://"))
	port, _ := strconv.Atoi(p)

	configs := func(host string) map[string]map[string]any {
		target := map[string]any{"host": host, "port": float64(port)}
		url := "http://" + net.JoinHostPort(host, p)
		return map[string]map[string]any{
			"http request": {"url": map[string]any{"type": "str", "value": url}},
			"tcp in":       {"host": host, "port": float64(port), "server": false},
			"tcp out":      target,
			"tcp request":  target,
			"udp out":      target,
			"feedparse":    {"url": url},
			"e-mail":       {"server": host, "port": float64(port), "userid": "a@example.org"},
			"e-mail in":    {"server": host, "port": float64(port), "input": "auto"},
		}
	}
	for policy, host := range map[string]string{"10.0.0.0/8": "localhost", "10.0.0.1": "127.0.0.1"} {
		nodetest.Release(t, hostguard.Policy{Network: []string{policy}})
		for nodeType, config := range configs(host) {
			t.Run(nodeType+" to "+host, func(t *testing.T) {
				node, err := registry.GetGlobalRegistry().InitializeNode(nodeType, config)
				require.NoError(t, err)
				var mu sync.Mutex
				var failed []error
				status := 0
				bus := registry.NewEventBus()
				rt := registry.NewNodeRuntime(registry.RuntimeOptions{NodeID: "n", Events: bus})
				rt.OnError(func(e registry.NodeErrorEvent) { mu.Lock(); failed = append(failed, e.Err); mu.Unlock() })
				rt.OnStatus(func(registry.NodeStatusEvent) { mu.Lock(); status++; mu.Unlock() })
				ctx, cancel := context.WithTimeout(registry.WithRuntime(context.Background(), rt), 5*time.Second)
				defer cancel()

				started := make(chan error, 1)
				go func() { started <- node.(registry.Starter).Start(ctx, nil) }()
				if in, ok := node.(registry.InputNode); ok {
					_, err := nodetest.Run(ctx, in, registry.Msg{"payload": "x", "to": "b@example.org"})
					assert.ErrorIs(t, err, hostguard.ErrTargetNotReleased)
				} else {
					assert.Eventually(t, func() bool {
						select {
						case err := <-started:
							started <- err
							return errors.Is(err, hostguard.ErrTargetNotReleased)
						default:
						}
						mu.Lock()
						defer mu.Unlock()
						return len(failed) > 0 && errors.Is(failed[0], hostguard.ErrTargetNotReleased)
					}, 5*time.Second, 5*time.Millisecond)
				}
				cancel()
				<-started
				if policy == "10.0.0.1" { // a fixed address that can never be right
					mu.Lock()
					defer mu.Unlock()
					assert.NotZero(t, status)
				}
			})
		}
	}
	c := &websocketclient.Node{}
	require.NoError(t, c.SetConfig(map[string]any{"url": "ws://127.0.0.1:" + p}))
	require.NoError(t, c.Open(nil))
	defer c.Close()
	assert.ErrorIs(t, c.Refused(), hostguard.ErrTargetNotReleased)
	assert.ErrorIs(t, c.Send([]byte("x"), true), hostguard.ErrTargetNotReleased)

	for _, connection := range []string{"tcp", "rtu-tcp"} {
		m := &modbusdevice.Node{}
		require.NoError(t, m.SetConfig(map[string]any{"connection": connection, "host": "127.0.0.1", "port": float64(port)}))
		require.NoError(t, m.Open(registry.NewNodeRuntime(registry.RuntimeOptions{})))
		_, _, err := m.ReadRange(context.Background(), modbusdevice.Range{Area: "holding", Count: 1})
		assert.ErrorIs(t, err, hostguard.ErrTargetNotReleased)
		require.NoError(t, m.Close())
	}

	plc := &s7plc.Node{}
	require.NoError(t, plc.SetConfig(map[string]any{"host": "127.0.0.1", "port": float64(port)}))
	require.NoError(t, plc.Open(nil))
	defer plc.Close()
	_, err := plc.ReadRange(context.Background(), s7.Range{Area: s7.Memory, Length: 1})
	assert.ErrorIs(t, err, hostguard.ErrTargetNotReleased)

	l := &logixplc.Node{}
	require.NoError(t, l.SetConfig(map[string]any{"host": "127.0.0.1", "port": float64(port), "tags": []any{map[string]any{"address": "A"}}}))
	require.NoError(t, l.Open(nil))
	defer l.Close()
	tags, err := l.Tags(nil)
	require.NoError(t, err)
	_, err = l.Read(context.Background(), tags)
	assert.ErrorIs(t, err, hostguard.ErrTargetNotReleased)

	b := &bacnetdevice.Node{}
	require.NoError(t, b.SetConfig(map[string]any{"by": "address", "host": "127.0.0.1", "port": float64(port), "values": []any{map[string]any{"object": "AI 1"}}}))
	require.NoError(t, b.Open(nil))
	defer b.Close()
	_, _, err = bacnetdevice.Find(nodetest.Context(nodetest.Nodes(map[string]registry.Node{"b": b})), "b")
	require.NoError(t, err)
	objects, err := b.Tags(nil)
	require.NoError(t, err)
	_, err = b.Device().Read(context.Background(), objects)
	assert.ErrorIs(t, err, hostguard.ErrTargetNotReleased)

	k := &knxgateway.Node{}
	require.NoError(t, k.SetConfig(map[string]any{"way": "tcp", "host": "127.0.0.1", "port": float64(port)}))
	require.NoError(t, k.Open(nil))
	defer k.Close()
	failed := make(chan error, 100)
	defer k.Client().Listen(func(knx.Event) {}, func(err error) { failed <- err })()
	assert.ErrorIs(t, <-failed, hostguard.ErrTargetNotReleased)

	o := &opcuaendpoint.Node{}
	require.NoError(t, o.SetConfig(map[string]any{"url": "opc.tcp://127.0.0.1:" + p, "security": "none"}))
	require.NoError(t, o.Open(registry.NewNodeRuntime(registry.RuntimeOptions{})))
	defer o.Close()
	_, _, err = o.Client().Browse(context.Background(), opcua.RootAddress)
	assert.ErrorIs(t, err, hostguard.ErrTargetNotReleased)

	select {
	case what := <-reached:
		t.Fatal("something reached the server: ", what)
	default:
	}
}
