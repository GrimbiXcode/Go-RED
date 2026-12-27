package knxin

import (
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

func TestTelegrams(t *testing.T) {
	f := setUp(t, "off", map[string]any{"names": []any{"temperature", "light"}})
	rec := &nodetest.Recorder{}
	stop := nodetest.Start(t, f.node, f.rt, rec)
	m := rec.WaitFor(t, 2, 5*time.Second)
	assert.NotZero(t, m[0].Msg["timestamp"])
	delete(m[0].Msg, "timestamp")
	assert.Equal(t, registry.Msg{"topic": "temperature", "payload": 21.5, "unit": "°C", "event": "response", "address": "1/2/3", "source": "1.1.5"}, m[0].Msg, "the values at the start")
	assert.Equal(t, true, m[1].Msg["payload"])

	f.Telegram(0x1102, 0x0a04, 0, 0x80)
	f.Telegram(0x1102, 0x0a04, 0, 0)       // a read of somebody
	f.Telegram(0x1102, 0x0a06, 0, 0x80, 1) // not chosen
	f.Telegram(0x1102, 0x0a03, 0, 0x81)    // not a value of its type
	f.Telegram(0x1102, 0x0a03, 0, 0x81)
	f.Telegram(0x1102, 0x0a03, 0, 0x80, 0, 0)
	m = rec.WaitFor(t, 4, 5*time.Second)
	assert.Equal(t, []any{"light", false, "write", "1.1.2"}, []any{m[2].Msg["topic"], m[2].Msg["payload"], m[2].Msg["event"], m[2].Msg["source"]})
	assert.Equal(t, 0.0, m[3].Msg["payload"])
	errs, statuses := f.seen()
	require.Len(t, errs, 1, "a wrong type is reported once")
	assert.Contains(t, errs[0], "does not fit the type 9.001")
	assert.Equal(t, "green connected", statuses[len(statuses)-1])
	stop()
	assert.Equal(t, 4, rec.Len())
}

func TestAskingAgainAfterAnOutage(t *testing.T) {
	f := setUp(t, "off", map[string]any{"names": []any{"light"}})
	rec := &nodetest.Recorder{}
	defer nodetest.Start(t, f.node, f.rt, rec)()
	rec.WaitFor(t, 1, 5*time.Second)
	f.Hangup()
	rec.WaitFor(t, 2, 5*time.Second)
	errs, _ := f.seen()
	require.Len(t, errs, 1)
	assert.Contains(t, errs[0], "not connected")
}

func TestEverything(t *testing.T) {
	f := setUp(t, "off", map[string]any{"what": "all"})
	rec := &nodetest.Recorder{}
	defer nodetest.Start(t, f.node, f.rt, rec)()
	require.Eventually(t, func() bool { _, s := f.seen(); return len(s) > 0 && s[len(s)-1] == "green connected" }, 5*time.Second, time.Millisecond)
	f.Telegram(1, 0x0a04, 0, 0)
	f.Telegram(1, 0x0b01, 0, 0x85)
	f.Telegram(1, 0x0b01, 0, 0x80, 1, 2, 3)
	m := rec.WaitFor(t, 3, 5*time.Second)
	assert.Equal(t, []any{"light", nil, "read"}, []any{m[0].Msg["topic"], m[0].Msg["payload"], m[0].Msg["event"]})
	assert.Equal(t, []any{"1/3/1", 5.0}, []any{m[1].Msg["topic"], m[1].Msg["payload"]})
	assert.Equal(t, []byte{1, 2, 3}, m[2].Msg["payload"])
	assert.Empty(t, f.Telegrams(), "it asks for nothing")
}

func TestConfig(t *testing.T) {
	for _, bad := range []map[string]any{{}, {"gateway": "g", "what": "x"}} {
		assert.Error(t, (&Node{}).SetConfig(bad), "%v", bad)
	}
	f := setUp(t, "off", map[string]any{"names": []any{"nix"}})
	assert.ErrorContains(t, f.node.Start(nodetest.Context(f.rt), &nodetest.Recorder{}), "nix")
}

func TestCancellation(t *testing.T) {
	f := setUp(t, "off", map[string]any{})
	f.Silence(true)
	stop := nodetest.Start(t, f.node, f.rt, &nodetest.Recorder{})
	time.Sleep(20 * time.Millisecond)
	at := time.Now()
	stop()
	assert.Less(t, time.Since(at), time.Second)
}
