package state

import (
	"os"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestInstanceIDStays(t *testing.T) {
	data, err := OpenDataDir(t.TempDir())
	require.NoError(t, err)
	first, err := InstanceID(data)
	require.NoError(t, err)
	again, err := InstanceID(data)
	require.NoError(t, err)
	assert.Equal(t, first, again)

	require.NoError(t, os.WriteFile(data.Instance(), []byte("broken"), 0o644))
	other, err := InstanceID(data)
	require.NoError(t, err)
	assert.NotEqual(t, first, other)
	kept, err := os.ReadDir(data.Quarantine())
	require.NoError(t, err)
	assert.Len(t, kept, 1)
}
