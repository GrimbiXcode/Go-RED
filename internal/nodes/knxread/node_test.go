package knxread

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/GrimbiXcode/Go-RED/internal/knx/knxtest"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/knxgateway"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/nodetest"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

// fixture is a node with a gateway and its bus.
type fixture struct {
	*knxtest.Gateway
	node *Node
	rt   *registry.NodeRuntime

	mu       sync.Mutex
	errs     []string
	statuses []string
}

func setUp(t *testing.T, writes string, config map[string]any) *fixture {
	f := &fixture{Gateway: knxtest.New(t), node: &Node{}}
	gateway := &knxgateway.Node{}
	require.NoError(t, gateway.SetConfig(map[string]any{"host": "127.0.0.1", "port": float64(f.Port()), "writes": writes, "values": []any{
		map[string]any{"name": "temperature", "address": "1/2/3", "type": "9.001"},
		map[string]any{"name": "light", "address": "1/2/4", "type": "1.001"},
		map[string]any{"name": "blind", "address": "1/2/5", "type": "3.008"},
		map[string]any{"name": "raw", "address": "1/2/6"},
	}}))
	require.NoError(t, gateway.Open(nil))
	t.Cleanup(func() { _ = gateway.Close() })
	config["gateway"] = "g"
	require.NoError(t, f.node.SetConfig(config))
	f.rt = nodetest.Runtime(nil, registry.RuntimeOptions{NodeID: "n", Events: registry.NewEventBus(), GetNode: func(id string) (registry.Node, bool) { return gateway, id == "g" }})
	f.rt.OnError(func(e registry.NodeErrorEvent) { f.mu.Lock(); f.errs = append(f.errs, e.Err.Error()); f.mu.Unlock() })
	f.rt.OnStatus(func(e registry.NodeStatusEvent) {
		f.mu.Lock()
		f.statuses = append(f.statuses, e.Status.Fill+" "+e.Status.Text)
		f.mu.Unlock()
	})
	f.Answer(0x0a03, 0, 0, 0x0c, 0x33)
	f.Answer(0x0a04, 0, 1)
	return f
}

func (f *fixture) seen() (errs, statuses []string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.errs...), append([]string(nil), f.statuses...)
}

func TestRead(t *testing.T) {
	f := setUp(t, "off", map[string]any{"names": []any{"temperature", "light"}})
	msg, err := nodetest.Single(t, nodetest.Context(f.rt), f.node, registry.Msg{"payload": "go", "keep": 1.0})
	require.NoError(t, err)
	assert.Equal(t, map[string]any{"temperature": 21.5, "light": true}, msg["payload"])
	assert.Equal(t, map[string]any{"temperature": "°C"}, msg["units"])
	assert.Equal(t, 1.0, msg["keep"])
	assert.NotZero(t, msg["timestamp"])
	_, statuses := f.seen()
	assert.Equal(t, []string{"green read"}, statuses)
}

func TestAMessageForEachValue(t *testing.T) {
	f := setUp(t, "off", map[string]any{"names": []any{"temperature", "light"}, "output": "each"})
	rec, err := nodetest.Run(nodetest.Context(f.rt), f.node, registry.Msg{})
	require.NoError(t, err)
	all := rec.All()
	require.Len(t, all, 2)
	assert.Equal(t, []any{"temperature", 21.5, "°C"}, []any{all[0].Msg["topic"], all[0].Msg["payload"], all[0].Msg["unit"]})
	assert.Equal(t, []any{"light", true, nil}, []any{all[1].Msg["topic"], all[1].Msg["payload"], all[1].Msg["unit"]})
}

func TestNobodyAnswers(t *testing.T) {
	f := setUp(t, "off", map[string]any{"timeoutMs": 30.0})
	rec, err := nodetest.Run(nodetest.Context(f.rt), f.node, registry.Msg{})
	assert.ErrorContains(t, err, "blind: no device answered")
	assert.Zero(t, rec.Len())
	_, statuses := f.seen()
	assert.Equal(t, []string{"red no answer"}, statuses)
}

func TestConfig(t *testing.T) {
	for _, bad := range []map[string]any{{}, {"gateway": "g", "output": "x"}, {"gateway": "g", "timeoutMs": 0.0}} {
		assert.Error(t, (&Node{}).SetConfig(bad), "%v", bad)
	}
	f := setUp(t, "off", map[string]any{"names": []any{"nix"}})
	assert.ErrorContains(t, f.node.Start(nodetest.Context(f.rt), nil), "nix")
}

func TestCancellation(t *testing.T) {
	f := setUp(t, "off", map[string]any{"names": []any{"raw"}, "timeoutMs": 60000.0})
	ctx, cancel := context.WithTimeout(nodetest.Context(f.rt), 50*time.Millisecond)
	defer cancel()
	at := time.Now()
	_, err := nodetest.Run(ctx, f.node, registry.Msg{})
	assert.ErrorIs(t, err, context.DeadlineExceeded)
	assert.Less(t, time.Since(at), time.Second)
}
