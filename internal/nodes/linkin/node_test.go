package linkin

import (
	"testing"

	"github.com/GrimbiXcode/Go-RED/internal/nodes/nodetest"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestNode_ForwardsWhatItReceives(t *testing.T) {
	n := &Node{}
	require.NoError(t, n.SetConfig(nil))
	out, err := nodetest.Single(t, nil, n, registry.Msg{"payload": "x"})
	require.NoError(t, err)
	assert.Equal(t, registry.Msg{"payload": "x"}, out)
}
