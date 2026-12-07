package junction

import (
	"testing"

	"github.com/GrimbiXcode/Go-RED/internal/nodes/nodetest"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestNode_Receive(t *testing.T) {
	t.Run("sends input unchanged", func(t *testing.T) {
		n := &Node{}
		input := registry.Msg{"payload": "hello"}

		output, err := nodetest.Single(t, nil, n, input)

		require.NoError(t, err)
		assert.Equal(t, registry.Msg{"payload": "hello"}, output)
	})
}

func TestNode_SetConfig(t *testing.T) {
	assert.NoError(t, (&Node{}).SetConfig(map[string]interface{}{}))
}
