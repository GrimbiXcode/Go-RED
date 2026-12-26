package httpclientnode

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSetConfig(t *testing.T) {
	n := &Node{}
	require.NoError(t, n.SetConfig(map[string]any{"url": " https://erp/api ", "headers": map[string]any{"X-A": 1.0}}))
	s := n.HTTPClient()
	assert.Equal(t, "https://erp/api", s.Base.String())
	assert.Equal(t, 10, s.Parallel)
	assert.Equal(t, 5, s.Failures)
	assert.Equal(t, 30*time.Second, s.Pause)
	assert.Equal(t, "1", s.Headers["X-A"])

	require.NoError(t, n.Open(nil))
	require.NoError(t, n.Close())
	_, err := s.Transport()
	assert.Error(t, err)
	require.NoError(t, (&Node{}).Close())

	for _, bad := range []map[string]any{
		{}, {"url": "erp"}, {"url": "https://a:b@erp"}, {"url": "https://erp", "parallel": -1.0},
		{"url": "https://erp", "failures": -1.0}, {"url": "https://erp", "pauseMs": 0.0},
	} {
		assert.Error(t, (&Node{}).SetConfig(bad), "%v", bad)
	}
}
