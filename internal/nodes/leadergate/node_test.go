package leadergate

import (
	"context"
	"fmt"
	"sync/atomic"
	"testing"
	"time"

	"github.com/GrimbiXcode/Go-RED/internal/nodes/nodetest"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type gate struct {
	*Node
	t     *testing.T
	leads atomic.Bool
	out   nodetest.Recorder
	ctx   context.Context
	at    time.Time
}

func newGate(t *testing.T, config map[string]any) *gate {
	g := &gate{Node: &Node{}, t: t, at: time.Unix(1000, 0)}
	g.now = func() time.Time { return g.at }
	require.NoError(t, g.SetConfig(config))
	rt := registry.NewNodeRuntime(registry.RuntimeOptions{Leads: g.leads.Load})
	g.ctx = registry.WithRuntime(context.Background(), rt)
	return g
}

func (g *gate) send(topic string, payload any) {
	require.NoError(g.t, g.Receive(g.ctx, registry.Msg{"topic": topic, "payload": payload}, &g.out))
}

func (g *gate) got(port int) string {
	var all []any
	for _, m := range g.out.Port(port) {
		all = append(all, m["payload"])
	}
	return fmt.Sprint(all)
}

func TestOnlyTheActiveServerPasses(t *testing.T) {
	g := newGate(t, map[string]any{})
	g.send("a", 1)
	g.leads.Store(true)
	g.send("a", 2)
	g.leads.Store(false)
	g.send("a", 3)
	assert.Equal(t, "[2]", g.got(outActive))
	assert.Equal(t, "[1 3]", g.got(outReserve))
}

func TestTakeoverSendsTheLastOfEachTopic(t *testing.T) {
	g := newGate(t, map[string]any{"takeover": "last"})
	g.send("old", 0)
	g.at = g.at.Add(61 * time.Second)
	for i, topic := range []string{"b", "a", "b", "c"} {
		g.at = g.at.Add(time.Second)
		g.send(topic, i+1)
	}
	g.out.Port(outReserve)[3]["payload"] = "changed by a later node"
	g.leads.Store(true)
	g.send("c", 5)
	assert.Equal(t, "[2 3 5]", g.got(outActive), "in order, without the old one and the one that is out of date")
	g.send("c", 6)
	assert.Equal(t, "[2 3 5 6]", g.got(outActive), "once")
}

func TestTakeoverWithoutAMessage(t *testing.T) {
	defer func(d time.Duration) { lookEvery = d }(lookEvery)
	lookEvery = time.Millisecond
	g := newGate(t, map[string]any{"takeover": "last", "maxAge": 0})
	g.send("a", 1)
	ctx, cancel := context.WithCancel(g.ctx)
	done := make(chan error)
	go func() { done <- g.Start(ctx, &g.out) }()
	time.Sleep(10 * time.Millisecond)
	assert.Equal(t, "[]", g.got(outActive))
	g.leads.Store(true)
	require.Eventually(t, func() bool { return g.got(outActive) == "[1]" }, 5*time.Second, time.Millisecond)
	cancel()
	require.NoError(t, <-done)
}

func TestKeepsALimitedNumberOfTopics(t *testing.T) {
	g := newGate(t, map[string]any{"takeover": "last"})
	for i := range maxTopics + 2 {
		g.at = g.at.Add(time.Millisecond)
		g.send(fmt.Sprint(i), i)
	}
	g.leads.Store(true)
	g.send("x", "x")
	got := g.out.Port(outActive)
	require.Len(t, got, maxTopics+1)
	assert.Equal(t, 2, got[0]["payload"], "the oldest are gone")
}

func TestWithoutARuntimeItPasses(t *testing.T) {
	g := newGate(t, nil)
	require.NoError(t, g.Receive(context.Background(), registry.Msg{"payload": 1}, &g.out))
	assert.Equal(t, "[1]", g.got(outActive))
}

func TestConfig(t *testing.T) {
	for _, bad := range []map[string]any{{"takeover": "x"}, {"maxAge": -1}} {
		assert.Error(t, (&Node{}).SetConfig(bad))
	}
}
