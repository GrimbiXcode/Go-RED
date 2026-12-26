package main

import (
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/GrimbiXcode/Go-RED/internal/hostguard"
)

// Docker and Kubernetes provide secrets as files; GORED_*_FILE names them.
func TestServerSecretsFromFiles(t *testing.T) {
	dir := t.TempDir()
	write := func(name, value string) string {
		file := filepath.Join(dir, name)
		require.NoError(t, os.WriteFile(file, []byte(value), 0o600))
		return file
	}
	token, key := write("token", "file-auth-token-0123456789\n"), write("key", "secret key")
	cfg, _, err := loadConfig([]string{"-data-dir", dir, "-flow-secrets", "/run/secrets"}, envOf(map[string]string{
		"GORED_AUTH_TOKEN_FILE": token, "GORED_CREDENTIAL_SECRET_FILE": key, "GORED_FLOW_SECRETS": "/elsewhere"}))
	require.NoError(t, err)
	assert.Equal(t, "file-auth-token-0123456789", cfg.AuthToken)
	assert.Equal(t, "secret key", cfg.CredentialSecret)
	assert.Equal(t, "/run/secrets", cfg.flowPolicy().Secrets)
	assert.Subset(t, cfg.secretFiles(), []string{token, key}, "flows cannot read them")

	for name, env := range map[string]map[string]string{
		"both":    {"GORED_AUTH_TOKEN_FILE": token, "GORED_AUTH_TOKEN": "other-auth-token-0123456789"},
		"missing": {"GORED_AUTH_TOKEN_FILE": filepath.Join(dir, "nope")},
		"empty":   {"GORED_CREDENTIAL_SECRET_FILE": write("empty", "\n")},
	} {
		_, _, err := loadConfig(nil, envOf(env))
		assert.Error(t, err, name)
	}
}

func TestSecretNames(t *testing.T) {
	_, h := newTestServer(t)
	names := func() (out []string) {
		w := do(t, h, http.MethodGet, "/api/secrets", nil)
		require.Equal(t, http.StatusOK, w.Code)
		assert.NotContains(t, w.Body.String(), "hunter2")
		decodeBody(t, w, &out)
		return out
	}
	assert.Equal(t, []string{}, names())

	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "mqtt"), []byte("hunter2"), 0o600))
	before, err := hostguard.SetPolicy(hostguard.Policy{Secrets: dir})
	require.NoError(t, err)
	t.Cleanup(func() { _, _ = hostguard.SetPolicy(before) })
	assert.Equal(t, []string{"mqtt"}, names())
}
