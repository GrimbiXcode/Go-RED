package join

import (
	"context"
	"fmt"
	"slices"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/GrimbiXcode/Go-RED/internal/nodes/nodetest"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

// limited is a running join with a limit of a minute, in the fake time of
// synctest.
type limited struct {
	*Node
	ctx  context.Context
	out  nodetest.Recorder
	mu   sync.Mutex
	errs []string
	msgs []registry.Msg
}

// errors are the errors reported so far.
func (n *limited) errors() []string {
	n.mu.Lock()
	defer n.mu.Unlock()
	return slices.Clone(n.errs)
}

func withLimit(t *testing.T, config map[string]any, test func(n *limited)) {
	synctest.Test(t, func(t *testing.T) {
		n := &limited{Node: &Node{}}
		config["timeoutMs"] = 60000.0
		require.NoError(t, n.SetConfig(config))
		rt := nodetest.Runtime(&n.out, registry.RuntimeOptions{NodeID: "j", Error: func(err error, msg registry.Msg) {
			n.mu.Lock()
			defer n.mu.Unlock()
			n.errs, n.msgs = append(n.errs, err.Error()), append(n.msgs, msg)
		}})
		n.ctx = nodetest.Context(rt)
		stop := nodetest.Start(t, n.Node, rt, &n.out)
		synctest.Wait()
		test(n)
		stop()
		require.NoError(t, n.Close())
	})
}

func (n *limited) part(id string, index, count int, partType string, payload any, extra map[string]any) error {
	return n.Receive(n.ctx, partsMsg(id, index, count, partType, payload, extra), &n.out)
}

func (n *limited) after(d time.Duration) {
	time.Sleep(d)
	synctest.Wait()
}

func TestTimeoutReportsAnIncompleteSequence(t *testing.T) {
	withLimit(t, map[string]any{}, func(n *limited) {
		require.NoError(t, n.part("a", 0, 3, "array", "x", nil))
		n.after(40 * time.Second)
		require.NoError(t, n.part("a", 1, 3, "array", "y", nil))
		require.NoError(t, n.part("b", 0, 2, "array", "z", nil))
		n.after(19 * time.Second)
		assert.Empty(t, n.errors())
		n.after(2 * time.Second)
		require.Equal(t, []string{`join: sequence "a" is incomplete after 1m0s: 2 of 3 parts came`}, n.errors(), "counted from the first part")
		assert.Equal(t, "y", n.msgs[0]["payload"], "Catch gets the last message")
		assert.NotNil(t, n.msgs[0]["parts"])

		// The other sequence has its own limit and still completes.
		require.NoError(t, n.part("b", 1, 2, "array", "z", nil))
		assert.Equal(t, 1, n.out.Len())
		n.after(time.Hour)
		assert.Len(t, n.errors(), 1)
		assert.Empty(t, n.groups, "nothing is left in memory")
		assert.Zero(t, n.waiting.Len())
	})
}

func TestTimeoutSendsWhatThereIs(t *testing.T) {
	for name, tt := range map[string]struct {
		config map[string]any
		typ    string
		extra  map[string]any
		want   any
	}{
		"array":  {map[string]any{}, "array", nil, []any{1.0, 3.0}},
		"string": {map[string]any{}, "string", map[string]any{"ch": "-"}, "1-3"},
		"object": {map[string]any{}, "object", nil, map[string]any{"k1": 1.0, "k3": 3.0}},
		"reduce": {map[string]any{"mode": "reduce", "reduceExp": "$A + payload * $N"}, "array", nil, int64(8)},
		"right":  {map[string]any{"mode": "reduce", "reduceExp": "$A * 10 + payload", "reduceRight": true}, "array", nil, int64(31)},
	} {
		t.Run(name, func(t *testing.T) {
			tt.config["onTimeout"] = "send"
			withLimit(t, tt.config, func(n *limited) {
				for _, i := range []int{3, 1} {
					extra := map[string]any{"key": fmt.Sprintf("k%d", i)}
					for k, v := range tt.extra {
						extra[k] = v
					}
					require.NoError(t, n.part("a", i, 1000000000, tt.typ, float64(i), extra))
				}
				n.after(time.Minute)
				require.Equal(t, 1, n.out.Len())
				msg := n.out.Last()
				assert.Equal(t, tt.want, msg["payload"])
				assert.Equal(t, map[string]any{"received": 2.0, "count": 1e9}, msg["incomplete"])
				assert.NotContains(t, msg, "parts")
				assert.Empty(t, n.errors())
			})
		})
	}
}

func TestTimeoutLatePartsAreErrorsAndTheIDCanBeUsedAgain(t *testing.T) {
	withLimit(t, map[string]any{"onTimeout": "send"}, func(n *limited) {
		require.NoError(t, n.part("a", 0, 3, "array", "x", nil))
		n.after(61 * time.Second)
		require.Equal(t, 1, n.out.Len())
		assert.ErrorContains(t, n.part("a", 1, 3, "array", "y", nil), "after the time limit")
		assert.Equal(t, 1, n.out.Len())

		// Part 0 again is a new sequence under the old id.
		for i := range 3 {
			require.NoError(t, n.part("a", i, 3, "array", i, nil))
		}
		assert.Equal(t, 2, n.out.Len())
		assert.Equal(t, []any{0, 1, 2}, n.out.Last()["payload"])
		assert.NotContains(t, n.out.Last(), "incomplete")
		assert.Empty(t, n.groups)

		// Once the last late part came there is nothing to remember.
		require.NoError(t, n.part("b", 0, 2, "array", "x", nil))
		n.after(61 * time.Second)
		assert.Len(t, n.groups, 1)
		assert.Error(t, n.part("b", 1, 2, "array", "x", nil))
		assert.Empty(t, n.groups)
		assert.Zero(t, n.waiting.Len())
	})
}

func TestTimeoutEndsWithTheFlow(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		n, rec := &Node{}, &nodetest.Recorder{}
		require.NoError(t, n.SetConfig(map[string]any{"timeoutMs": 1000.0, "onTimeout": "send"}))
		stop := nodetest.Start(t, n, nil, rec)
		_, err := nodetest.Run(context.Background(), n, partsMsg("a", 0, 2, "array", "x", nil))
		require.NoError(t, err)
		stop()
		require.NoError(t, n.Close())
		time.Sleep(time.Hour)
		assert.Zero(t, rec.Len())
		assert.Zero(t, n.waiting.Len())
	})
}

func TestNoTimeLimitByDefault(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		n, rec := &Node{}, &nodetest.Recorder{}
		require.NoError(t, n.SetConfig(map[string]any{}))
		nodetest.Start(t, n, nil, rec)
		_, err := nodetest.Run(context.Background(), n, partsMsg("a", 0, 2, "array", "x", nil))
		require.NoError(t, err)
		time.Sleep(1000 * time.Hour)
		got, err := nodetest.Single(t, context.Background(), n, partsMsg("a", 1, 2, "array", "y", nil))
		require.NoError(t, err)
		assert.Equal(t, []any{"x", "y"}, got["payload"])
	})
}

func TestTimeoutConfigIsChecked(t *testing.T) {
	for _, config := range []map[string]any{{"timeoutMs": -1.0}, {"timeoutMs": 1e18}, {"onTimeout": "drop"}} {
		assert.Error(t, (&Node{}).SetConfig(config), "%v", config)
	}
}
