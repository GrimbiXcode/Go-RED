package base

import (
	"math"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

func TestFingerprint(t *testing.T) {
	of := func(values ...any) string {
		s, err := Fingerprint(values...)
		require.NoError(t, err)
		return s
	}
	assert.Equal(t, of(map[string]any{"a": 1.0, "b": 2.0}), of(map[string]any{"b": 2.0, "a": 1.0}))
	assert.NotEqual(t, of(1.0), of("1"))
	assert.NotEqual(t, of("a", "bc"), of("ab", "c"))
	assert.Len(t, of(make([]byte, 1000)), 32)
	_, err := Fingerprint(math.NaN())
	assert.Error(t, err)
}

func TestSentAgain(t *testing.T) {
	assert.False(t, SentAgain(registry.Msg{}))
	assert.False(t, SentAgain(registry.Msg{"queue": map[string]any{"attempts": 1.0}}))
	assert.True(t, SentAgain(registry.Msg{"queue": map[string]any{"attempts": 2.0}}))
	assert.True(t, SentAgain(registry.Msg{"retry": map[string]any{"attempt": 2.0}}))
}
