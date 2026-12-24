package certcheck

import (
	"context"
	"crypto/tls"
	"net"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/GrimbiXcode/Go-RED/internal/nodes/nodetest"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/tlsconfig"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

func day(days float64) time.Time {
	return time.Now().Add(time.Duration(days * 24 * float64(time.Hour)))
}

// own runs a tls-config node with a certificate that ends then.
func own(t *testing.T, name string, end time.Time) *tlsconfig.Node {
	t.Helper()
	n := &tlsconfig.Node{}
	require.NoError(t, n.SetConfig(map[string]any{"certType": "pem", "ca": nodetest.NewAuthority(t, end).PEM}))
	require.NoError(t, n.Open(nodetest.Runtime(&nodetest.Recorder{}, registry.RuntimeOptions{FlowID: "f", NodeID: "id-" + name, NodeName: name})))
	t.Cleanup(func() { _ = n.Close() })
	return n
}

func open(t *testing.T, config map[string]any, store registry.ContextStore) (*Node, *registry.NodeRuntime) {
	t.Helper()
	n := &Node{}
	require.NoError(t, n.SetConfig(config))
	rt := nodetest.Runtime(&nodetest.Recorder{}, registry.RuntimeOptions{NodeContext: store})
	require.NoError(t, n.Open(rt))
	return n, rt
}

func texts(rec *nodetest.Recorder, port int) []any {
	out := []any{}
	for _, m := range rec.Port(port) {
		out = append(out, m["payload"])
	}
	return out
}

func TestOwnCertificates(t *testing.T) {
	soon := own(t, "broker", day(10.5))
	own(t, "", day(100.5))
	store := registry.NewMemoryContext()
	n, _ := open(t, nil, store)
	rec, err := nodetest.Run(t.Context(), n, registry.Msg{})
	require.NoError(t, err)
	assert.Equal(t, []any{"broker (CA): expires in 10 days, on " + day(10.5).UTC().Format(time.DateOnly)}, texts(rec, outExpiring))
	assert.ElementsMatch(t, []any{10.0, 100.0}, texts(rec, outEvery))
	msg := rec.Port(outExpiring)[0]
	assert.Equal(t, "broker (CA)", msg["topic"])
	info := msg["certificate"].(map[string]any)
	assert.Equal(t, "expiring", info["state"])
	assert.Equal(t, "ca", info["kind"])
	assert.Equal(t, "id-broker", info["node"])

	n, _ = open(t, nil, store) // a new deploy
	rec, _ = nodetest.Run(t.Context(), n, registry.Msg{})
	assert.Empty(t, rec.Port(outExpiring), "reported before")
	n.now = func() time.Time { return day(7.1) }
	rec, _ = nodetest.Run(t.Context(), n, registry.Msg{})
	assert.Len(t, rec.Port(outExpiring), 1, "again after a week")
	n.now = func() time.Time { return day(11) }
	rec, _ = nodetest.Run(t.Context(), n, registry.Msg{})
	assert.Equal(t, []any{"broker (CA): expired on " + day(10.5).UTC().Format(time.DateOnly)}, texts(rec, outExpiring), "at once when it is over")

	require.NoError(t, soon.Close())
	renewed := &tlsconfig.Node{}
	require.NoError(t, renewed.SetConfig(map[string]any{"certType": "pem", "ca": nodetest.NewAuthority(t, day(500.5)).PEM}))
	require.NoError(t, renewed.Open(nodetest.Runtime(nil, registry.RuntimeOptions{FlowID: "f", NodeID: "id-broker", NodeName: "broker"})))
	t.Cleanup(func() { _ = renewed.Close() })
	rec, _ = nodetest.Run(t.Context(), n, registry.Msg{})
	assert.Equal(t, []any{"broker (CA): valid until " + day(500.5).UTC().Format(time.DateOnly)}, texts(rec, outRenewed))
	rec, _ = nodetest.Run(t.Context(), n, registry.Msg{})
	assert.Empty(t, rec.Port(outRenewed))
}

func TestTheServerAndSameNames(t *testing.T) {
	tlsconfig.WatchServer(func() (time.Time, error) { return day(5.5), nil })
	t.Cleanup(func() { tlsconfig.WatchServer(nil) })
	a, b := own(t, "tls", day(50)), own(t, "tls", day(60))
	_ = a
	require.NoError(t, b.Close())
	require.NoError(t, b.SetConfig(nil))
	other := &tlsconfig.Node{}
	require.NoError(t, other.SetConfig(map[string]any{"certType": "pem", "ca": nodetest.NewAuthority(t, day(60)).PEM}))
	require.NoError(t, other.Open(nodetest.Runtime(nil, registry.RuntimeOptions{FlowID: "g", NodeID: "x", NodeName: "tls"})))
	t.Cleanup(func() { _ = other.Close() })

	n, _ := open(t, nil, nil)
	rec, err := nodetest.Run(t.Context(), n, registry.Msg{})
	require.NoError(t, err)
	topics := []any{}
	for _, m := range rec.Port(outEvery) {
		topics = append(topics, m["topic"])
	}
	assert.ElementsMatch(t, []any{"Go-RED server", "tls (CA) f/id-tls", "tls (CA) g/x"}, topics)
	assert.Equal(t, "Go-RED server", rec.Port(outExpiring)[0]["topic"])
}

// serveTLS shows a certificate that ends then and returns the address.
func serveTLS(t *testing.T, end time.Time, config *tls.Config) string {
	t.Helper()
	ca := nodetest.NewAuthority(t, day(1000))
	config.Certificates = []tls.Certificate{ca.Issue(t, "host", end).Pair}
	ln, err := tls.Listen("tcp", "127.0.0.1:0", config)
	require.NoError(t, err)
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func() { _ = conn.(*tls.Conn).Handshake(); _ = conn.Close() }()
		}
	}()
	return ln.Addr().String()
}

func TestHosts(t *testing.T) {
	good, over := serveTLS(t, day(90.5), &tls.Config{ClientAuth: tls.RequireAnyClientCert}), serveTLS(t, day(-1), &tls.Config{MaxVersion: tls.VersionTLS12})
	closed, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	gone := closed.Addr().String()
	require.NoError(t, closed.Close())

	n, _ := open(t, map[string]any{"own": false, "hosts": []any{good, over, gone, over}}, nil)
	assert.Len(t, n.Hosts, 3)
	n.told["host/"+gone] = told{stateExpiring, time.Now()}
	rec, err := nodetest.Run(t.Context(), n, registry.Msg{})
	assert.ErrorContains(t, err, gone)
	assert.NotContains(t, err.Error(), good)
	assert.Equal(t, []any{over + ": expired on " + day(-1).UTC().Format(time.DateOnly)}, texts(rec, outExpiring))
	assert.Len(t, rec.Port(outEvery), 2)
	assert.Contains(t, n.told, "host/"+gone, "no answer does not mean renewed")
}

func TestCancelled(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0") // accepts and says nothing
	require.NoError(t, err)
	defer ln.Close()
	n, _ := open(t, map[string]any{"own": false, "hosts": []any{ln.Addr().String()}}, nil)
	ctx, cancel := context.WithCancel(t.Context())
	time.AfterFunc(50*time.Millisecond, cancel)
	begin := time.Now()
	_, err = nodetest.Run(ctx, n, registry.Msg{})
	assert.ErrorIs(t, err, context.Canceled)
	assert.Less(t, time.Since(begin), 5*time.Second)
}

func TestRuns(t *testing.T) {
	old := firstCheck
	firstCheck = 10 * time.Millisecond
	t.Cleanup(func() { firstCheck = old })
	own(t, "broker", day(3))
	n, rt := open(t, nil, nil)
	rec := &nodetest.Recorder{}
	stop := nodetest.Start(t, n, rt, rec)
	rec.WaitFor(t, 2, 5*time.Second)
	stop()
}

func TestConfig(t *testing.T) {
	n, _ := open(t, map[string]any{"hosts": []any{" example.com ", "10.0.0.5:8443", "[::1]:99", "::1", ""}}, nil)
	assert.Equal(t, []string{"example.com:443", "10.0.0.5:8443", "[::1]:99", "[::1]:443"}, n.Hosts)
	for _, bad := range []map[string]any{
		{"hosts": []any{"https://example.com"}}, {"hosts": []any{"a:0"}}, {"hosts": []any{":443"}}, {"within": 0.0}, {"repeat": -1.0}, {"every": 0.0},
	} {
		assert.Error(t, (&Node{}).SetConfig(bad), "%v", bad)
	}
}
