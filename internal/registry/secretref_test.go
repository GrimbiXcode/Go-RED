package registry

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestSecretRef(t *testing.T) {
	name, ok := SecretRef("${secret:mqtt-password.v2}")
	assert.True(t, ok)
	assert.Equal(t, "mqtt-password.v2", name)
	for _, v := range []any{nil, 1, "", "${secret:}", "${secret:../x}", "${secret:.x}", "x${secret:a}", "${secret:a}\n", "${env:a}"} {
		_, ok := SecretRef(v)
		assert.False(t, ok, v)
	}
}
