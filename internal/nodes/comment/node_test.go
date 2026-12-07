package comment

import (
	"testing"

	"github.com/GrimbiXcode/Go-RED/internal/registry"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestNode_HasNoPorts(t *testing.T) {
	var n registry.Node = &Node{}
	_, isInput := n.(registry.InputNode)
	_, isStarter := n.(registry.Starter)
	assert.False(t, isInput, "a comment has no input port")
	assert.False(t, isStarter, "a comment runs nothing")
}

func TestNode_SetConfig(t *testing.T) {
	n := &Node{}
	require.NoError(t, n.SetConfig(map[string]interface{}{"text": "hello world"}))
	assert.Equal(t, "hello world", n.Text)

	t.Run("ignores a non-string text value instead of erroring", func(t *testing.T) {
		require.NoError(t, n.SetConfig(map[string]interface{}{"text": 42}))
		assert.Equal(t, "hello world", n.Text, "previous value should be left untouched")
	})
}
