package engine_test

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/GrimbiXcode/Go-RED/internal/engine"
	_ "github.com/GrimbiXcode/Go-RED/internal/nodes/retry"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

func TestRetry_InAFlow(t *testing.T) {
	for _, confirm := range []string{"next", "nodes"} {
		t.Run(confirm, func(t *testing.T) {
			caught := make(chan registry.Msg, 10)
			typ := fmt.Sprintf("caught-%d", workers.Add(1))
			require.NoError(t, registry.GetGlobalRegistry().RegisterFactory(typ, func() registry.Node {
				return &failingNode{receive: func(_ context.Context, msg registry.Msg) error { caught <- msg; return nil }}
			}, registry.NodeMetadata{Type: typ}))
			p := newPlant(t, engine.KeepFailedAll, func(flow *engine.Flow) {
				flow.Nodes["first"] = &engine.Node{ID: "first", Type: "retry", Config: map[string]any{"pauseMs": 100.0, "attempts": 3.0, "confirm": confirm, "nodes": []any{"work"}}}
				flow.Nodes["catch"] = &engine.Node{ID: "catch", Type: "catch", Config: map[string]any{}}
				flow.Nodes["caught"] = &engine.Node{ID: "caught", Type: typ, Config: map[string]any{}}
				wire(flow, "first", "output", "work")
				wire(flow, "catch", "output", "caught")
			})
			p.breaks("x")
			p.inject("first", "a")
			require.Eventually(t, func() bool { return p.GetMetrics("f")["work"].Errors == 2 }, 5*time.Second, time.Millisecond)
			p.works()
			msg := p.receive()
			assert.Equal(t, "a", msg["payload"])
			assert.Equal(t, map[string]any{"attempt": 3.0, "attempts": 3.0}, msg["retry"])
			assert.Empty(t, caught, "nobody hears of the attempts")
			assert.Empty(t, p.list())

			p.breaks("y")
			p.inject("first", "b")
			m := p.waitFor(1)[0]
			assert.Equal(t, []string{"first", "retry: gave up after 3 attempts: y"}, []string{m.Node, m.Error})
			select {
			case msg := <-caught:
				assert.Equal(t, "b", msg["payload"])
				assert.Equal(t, "first", msg["error"].(map[string]any)["source"].(map[string]any)["id"])
			case <-time.After(5 * time.Second):
				t.Fatal("not reported")
			}
			assert.Empty(t, caught)

			// What waits when the flow stops is kept as well.
			p.inject("first", "c")
			require.Eventually(t, func() bool { return p.GetMetrics("f")["work"].Errors == 6 }, 5*time.Second, time.Millisecond)
			require.NoError(t, p.Undeploy("f"))
			m = p.waitFor(2)[0]
			assert.Contains(t, m.Error, "the flow was stopped before the next attempt")
			assert.Equal(t, "c", m.Preview)
		})
	}
}
