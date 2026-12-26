package registry

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestBlock(t *testing.T) {
	r := NewNodeRegistry()
	for _, typ := range []string{"tcp in", "tcp out", "exec", "debug"} {
		require.NoError(t, r.RegisterFactory(typ, func() Node { return nil }, NodeMetadata{Type: typ}))
	}
	require.NoError(t, r.Block())
	require.NoError(t, r.Block("tcp*", "exec"))
	for typ, want := range map[string]bool{"tcp in": true, "tcp out": true, "exec": true, "debug": false} {
		meta, err := r.GetMetadata(typ)
		require.NoError(t, err)
		assert.Equal(t, want, meta.Blocked, typ)
	}
	_, err := r.InitializeNode("exec", nil)
	assert.ErrorContains(t, err, "blocked")
	assert.Error(t, r.Block("exce"), "a mistyped entry must not go unnoticed")
	assert.Error(t, r.Block("udp*"))

	// One configuration fits every build.
	r.SetAbsent(map[string]AbsentType{"udp in": {Pack: "udp", Secrets: []string{"key"}}, "exec": {Pack: "x", Secrets: []string{"y"}}})
	assert.NoError(t, r.Block("udp*", "udp in"))
	assert.Equal(t, "udp", r.AbsentPack("udp in"))
	assert.Empty(t, r.AbsentPack("exec"), "it is registered after all")
	assert.Empty(t, r.AbsentPack("typo"))

	assert.Equal(t, []string{"key"}, r.SecretFields("udp in"))
	r.LearnSecrets("udp in", "token", "key")
	r.LearnSecrets("exec", "command")
	assert.Equal(t, []string{"key", "token"}, r.SecretFields("udp in"))
	assert.Empty(t, r.SecretFields("exec"), "a registered type says itself what is secret")
}
