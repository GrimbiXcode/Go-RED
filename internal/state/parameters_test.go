package state

import (
	"os"
	"runtime"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/GrimbiXcode/Go-RED/internal/parameters"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

func parameterStore(t *testing.T, data DataDir) *ParameterStore {
	t.Helper()
	creds, _, err := OpenCredentialStore(data, CredentialOptions{})
	require.NoError(t, err)
	s, err := OpenParameters(data, creds)
	require.NoError(t, err)
	return s
}

func TestParameterStore(t *testing.T) {
	data, err := OpenDataDir(t.TempDir())
	require.NoError(t, err)
	s := parameterStore(t, data)
	set, revision := s.Current()
	assert.Empty(t, set.All())

	list := []parameters.Parameter{
		{Name: "FILE", Kind: parameters.Secret, Value: "${secret:plc}"},
		{Name: "HOST", Kind: parameters.Text, Value: "10.0.0.7", Description: "The press"},
		{Name: "ON", Kind: parameters.Boolean, Value: false},
		{Name: "PASS", Kind: parameters.Secret, Value: "hunter2"},
		{Name: "PORT", Kind: parameters.Number, Value: 0.0},
	}
	applied := 0
	apply := func(before, now *parameters.Set) { applied += len(now.All()) - len(before.All()) }
	require.NoError(t, s.Replace(revision, list, apply))
	assert.Equal(t, 5, applied)
	assert.ErrorIs(t, s.Replace(revision, nil, apply), ErrParametersChanged)

	info, err := os.Stat(data.Parameters())
	require.NoError(t, err)
	if runtime.GOOS != "windows" {
		assert.Equal(t, os.FileMode(0o600), info.Mode().Perm())
	}
	raw, err := os.ReadFile(data.Parameters())
	require.NoError(t, err)
	assert.NotContains(t, string(raw), "hunter2")
	assert.Contains(t, string(raw), "${secret:plc}")

	s = parameterStore(t, data)
	set, revision = s.Current()
	assert.Equal(t, list, set.All())

	masked := set.All()[1:]
	masked[2].Value = registry.SecretPlaceholder
	require.NoError(t, s.Replace(revision, masked, apply))
	set, revision = parameterStore(t, data).Current()
	assert.Equal(t, list[1:], set.All(), "an unchanged secret keeps its value")

	err = s.Replace(revision, []parameters.Parameter{{Name: "NEW", Kind: parameters.Secret, Value: registry.SecretPlaceholder}}, apply)
	assert.ErrorIs(t, err, parameters.ErrInvalid, "there is no value to keep")
	set, _ = s.Current()
	assert.Len(t, set.All(), 4)

	require.NoError(t, s.Replace(revision, nil, apply))
	assert.Empty(t, s.creds.Flow(parameterCreds))
}

func TestOpenParameters_Trouble(t *testing.T) {
	data, err := OpenDataDir(t.TempDir())
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(data.Parameters(), []byte(`{"schemaVersion":1,"revision":3,"parameters":[{"name":"A","kind":"text","value":"x"},{"name":"LOST","kind":"secret"}]}`), 0o600))
	set, revision := parameterStore(t, data).Current()
	assert.Len(t, set.All(), 1, "a secret without its value is left out")
	assert.EqualValues(t, 3, revision)

	require.NoError(t, os.WriteFile(data.Parameters(), []byte(`{"schemaVersion":99}`), 0o600))
	_, err = OpenParameters(data, nil)
	assert.ErrorContains(t, err, "version 99")

	require.NoError(t, os.WriteFile(data.Parameters(), []byte(`{`), 0o600))
	set, _ = parameterStore(t, data).Current()
	assert.Empty(t, set.All())
	left, err := os.ReadDir(data.Quarantine())
	require.NoError(t, err)
	assert.Len(t, left, 1)
}
