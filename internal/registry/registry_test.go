package registry

import (
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// configNode records the config it received and fails on {"fail": true}.
type configNode struct{ config map[string]any }

func (n *configNode) SetConfig(config map[string]any) error {
	if config["fail"] == true {
		return errors.New("bad config")
	}
	n.config = config
	return nil
}

func newConfigNode() Node { return &configNode{} }

func TestRegisterFactory(t *testing.T) {
	r := NewNodeRegistry()
	meta := NodeMetadata{ID: "a", Type: "a", Name: "A"}

	require.NoError(t, r.RegisterFactory("a", newConfigNode, meta))
	assert.True(t, r.IsRegistered("a"))
	assert.False(t, r.IsRegistered("b"))

	assert.ErrorContains(t, r.RegisterFactory("a", newConfigNode, meta), "already registered")
	assert.ErrorContains(t, r.RegisterFactory("", newConfigNode, meta), "empty")
	assert.ErrorContains(t, r.RegisterFactory("c", nil, meta), "no factory")

	got, err := r.GetMetadata("a")
	require.NoError(t, err)
	assert.Equal(t, "A", got.Name)
	_, err = r.GetMetadata("b")
	assert.Error(t, err)

	typ, ok := r.Lookup("a")
	require.True(t, ok)
	assert.Equal(t, "a", typ.Type)
	assert.Len(t, r.GetAllNodes(), 1)
}

func TestGetAllNodesSortsByName(t *testing.T) {
	r := NewNodeRegistry()
	for typ, name := range map[string]string{"z": "alpha", "a": "Gamma", "m": "beta", "b": "beta"} {
		require.NoError(t, r.RegisterFactory(typ, newConfigNode, NodeMetadata{Type: typ, Name: name}))
	}
	var types []string
	for _, meta := range r.GetAllNodes() {
		types = append(types, meta.Type)
	}
	assert.Equal(t, []string{"z", "b", "m", "a"}, types)
}

func TestInitializeNode(t *testing.T) {
	r := NewNodeRegistry()
	require.NoError(t, r.RegisterFactory("a", newConfigNode, NodeMetadata{Type: "a"}))

	node, err := r.InitializeNode("a", map[string]any{"x": 1.0})
	require.NoError(t, err)
	assert.Equal(t, map[string]any{"x": 1.0}, node.(*configNode).config)

	_, err = r.InitializeNode("a", map[string]any{"fail": true})
	assert.EqualError(t, err, "bad config")

	_, err = r.InitializeNode("missing", nil)
	assert.ErrorContains(t, err, "not found")

	// Every call creates a fresh instance.
	other, err := r.InitializeNode("a", nil)
	require.NoError(t, err)
	assert.NotSame(t, node, other)
}

func TestGlobalRegistryIsASingleton(t *testing.T) {
	assert.Same(t, GetGlobalRegistry(), GetGlobalRegistry())
}
