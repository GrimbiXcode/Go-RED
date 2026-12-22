package change

import (
	"sync"
	"testing"

	"github.com/GrimbiXcode/Go-RED/internal/nodes/nodetest"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
	"github.com/GrimbiXcode/Go-RED/internal/typedvalue"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func setRule(target, value typedvalue.Type, path, from string) Rule {
	return Rule{Action: "set", Target: typedvalue.PropertyRef{Type: target, Path: path}, Value: typedvalue.Value{Type: value, Value: from}}
}

func contextRuntime(flow registry.ContextStore, rec *nodetest.Recorder) *registry.NodeRuntime {
	return nodetest.Runtime(rec, registry.RuntimeOptions{FlowContext: flow, GlobalContext: registry.NewMemoryContext()})
}

// A message that carries a context value may be changed, by this node or a
// later one, without changing the context.
func TestContextValuesAreCopiedIntoTheMessage(t *testing.T) {
	for name, value := range map[string]typedvalue.Value{
		"flow":    {Type: typedvalue.TypeFlow, Value: "table"},
		"nested":  {Type: typedvalue.TypeFlow, Value: "outer.table"},
		"jsonata": {Type: typedvalue.TypeJSONata, Value: `$flowContext("table")`},
	} {
		t.Run(name, func(t *testing.T) {
			flow := registry.NewMemoryContext()
			flow.Set("table", map[string]any{"n": 1.0})
			flow.Set("outer", map[string]any{"table": map[string]any{"n": 1.0}})
			rec := &nodetest.Recorder{}
			n := &Node{Rules: []Rule{
				{Action: "set", Target: typedvalue.PropertyRef{Type: typedvalue.TypeMsg, Path: "payload"}, Value: value},
				setRule(typedvalue.TypeMsg, typedvalue.TypeNumber, "payload.n", "5"),
			}}
			ctx := nodetest.Context(contextRuntime(flow, rec))

			// Several messages at once: a shared map would end the process
			// with "concurrent map writes".
			var wg sync.WaitGroup
			for i := 0; i < 4; i++ {
				wg.Add(1)
				go func() {
					defer wg.Done()
					for j := 0; j < 200; j++ {
						assert.NoError(t, n.Receive(ctx, registry.Msg{}, rec))
					}
				}()
			}
			wg.Wait()

			assert.Equal(t, map[string]any{"n": 5.0}, rec.Last()["payload"])
			table, _ := flow.Get("table")
			assert.Equal(t, map[string]any{"n": 1.0}, table)
			outer, _ := flow.Get("outer")
			assert.Equal(t, map[string]any{"table": map[string]any{"n": 1.0}}, outer)
		})
	}
}

func TestMessageValuesAreCopiedIntoTheContext(t *testing.T) {
	flow := registry.NewMemoryContext()
	rec := &nodetest.Recorder{}
	n := &Node{Rules: []Rule{
		setRule(typedvalue.TypeFlow, typedvalue.TypeMsg, "last", "payload"),
		setRule(typedvalue.TypeFlow, typedvalue.TypeMsg, "all.last", "payload"),
		setRule(typedvalue.TypeMsg, typedvalue.TypeNumber, "payload.n", "5"),
	}}
	require.NoError(t, n.Receive(nodetest.Context(contextRuntime(flow, rec)), registry.Msg{"payload": map[string]any{"n": 1.0}}, rec))

	assert.Equal(t, map[string]any{"n": 5.0}, rec.Last()["payload"])
	last, _ := flow.Get("last")
	assert.Equal(t, map[string]any{"n": 1.0}, last)
	all, _ := flow.Get("all")
	assert.Equal(t, map[string]any{"last": map[string]any{"n": 1.0}}, all)
}
