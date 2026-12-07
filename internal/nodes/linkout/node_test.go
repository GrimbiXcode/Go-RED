package linkout

import (
	"testing"

	"github.com/GrimbiXcode/Go-RED/internal/nodes/nodetest"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestNode_SetConfig(t *testing.T) {
	n := &Node{}
	require.NoError(t, n.SetConfig(map[string]any{"links": []any{"link-in-1", 2.0, "link-in-2"}}))
	assert.Equal(t, []string{"link-in-1", "link-in-2"}, n.Links, "non-string entries are ignored")
}

func TestNode_DeliversToEveryTarget(t *testing.T) {
	n := &Node{Links: []string{"a", "b"}}
	got := map[string]registry.Msg{}
	rt := registry.NewNodeRuntime(registry.RuntimeOptions{Deliver: func(id string, msg registry.Msg) bool {
		got[id] = msg
		return true
	}})

	rec, err := nodetest.Run(nodetest.Context(rt), n, registry.Msg{"payload": map[string]any{"v": 1.0}})
	require.NoError(t, err)
	assert.Zero(t, rec.Len(), "link out has no output port")
	require.Len(t, got, 2)
	got["a"]["payload"].(map[string]any)["v"] = 2.0
	assert.Equal(t, 1.0, got["b"]["payload"].(map[string]any)["v"], "targets get separate copies")
}

func TestNode_WithoutRuntimeDoesNothing(t *testing.T) {
	rec, err := nodetest.Run(nil, &Node{Links: []string{"a"}}, registry.Msg{})
	require.NoError(t, err)
	assert.Zero(t, rec.Len())
}
