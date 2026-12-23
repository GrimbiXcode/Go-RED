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

// Every engine copy of a message that contains itself would end the process
// with a stack overflow.
func TestAMessageNeverContainsItself(t *testing.T) {
	move := func(from, to string) Rule {
		return Rule{Action: "move", Target: typedvalue.PropertyRef{Type: typedvalue.TypeMsg, Path: from}, MoveTo: typedvalue.PropertyRef{Type: typedvalue.TypeMsg, Path: to}}
	}
	set := func(path string, typ typedvalue.Type, from string) Rule {
		return setRule(typedvalue.TypeMsg, typ, path, from)
	}
	in := func() registry.Msg {
		return registry.Msg{"payload": map[string]any{"n": 1.0}, "list": []any{1.0, 2.0}}
	}
	n1 := map[string]any{"n": 1.0}
	for name, tc := range map[string]struct {
		rules []Rule
		want  registry.Msg
	}{
		"whole message":  {[]Rule{set("payload", typedvalue.TypeMsg, "")}, registry.Msg{"payload": in(), "list": in()["list"]}},
		"jsonata $":      {[]Rule{set("payload", typedvalue.TypeJSONata, "$")}, registry.Msg{"payload": in(), "list": in()["list"]}},
		"inside a value": {[]Rule{set("x", typedvalue.TypeJSONata, `{"a": $}`)}, registry.Msg{"payload": n1, "list": in()["list"], "x": map[string]any{"a": in()}}},
		"own property":   {[]Rule{set("payload.original", typedvalue.TypeMsg, "payload")}, registry.Msg{"payload": map[string]any{"n": 1.0, "original": n1}, "list": in()["list"]}},
		"new objects":    {[]Rule{set("payload.a.b", typedvalue.TypeMsg, "payload")}, registry.Msg{"payload": map[string]any{"n": 1.0, "a": map[string]any{"b": n1}}, "list": in()["list"]}},
		"array":          {[]Rule{set("list[1]", typedvalue.TypeMsg, "list")}, registry.Msg{"payload": n1, "list": []any{1.0, []any{1.0, 2.0}}}},
		"through a second name": {
			[]Rule{set("copy", typedvalue.TypeMsg, "payload"), set("payload.copy", typedvalue.TypeMsg, "copy"), {Action: "delete", Target: typedvalue.PropertyRef{Type: typedvalue.TypeMsg, Path: "copy"}}},
			registry.Msg{"payload": map[string]any{"n": 1.0, "copy": n1}, "list": in()["list"]},
		},
		"move": {
			[]Rule{set("copy", typedvalue.TypeMsg, "payload"), move("copy", "payload.copy")},
			registry.Msg{"payload": map[string]any{"n": 1.0, "copy": n1}, "list": in()["list"]},
		},
	} {
		t.Run(name, func(t *testing.T) {
			rec := &nodetest.Recorder{}
			n := &Node{Rules: tc.rules}
			require.NoError(t, n.Receive(nodetest.Context(contextRuntime(registry.NewMemoryContext(), rec)), in(), rec))
			assert.Equal(t, tc.want, registry.CloneMsg(rec.Last()))
		})
	}
}
