package main

import (
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A sign-in provider alone is access protection: the server neither locks
// itself nor offers to create a first user.
func TestSignInProviderCountsAsProtection(t *testing.T) {
	cfg := defaultConfig()
	cfg.DataDir = t.TempDir()
	cfg.Host = "0.0.0.0"
	cfg.AdminAuth = &AdminAuthConfig{OIDC: &OIDCConfig{
		Issuer: "https://id.example.com", ClientID: "go-red", ClientSecret: "secret",
		RedirectURL: "https://red.example.com" + oidcCallbackPath, Permissions: "read",
	}}
	access, err := openLogins(cfg)
	require.NoError(t, err)
	assert.Nil(t, access.Setup)
	assert.False(t, access.LocalOnly)
	provider, err := openOIDC(cfg)
	require.NoError(t, err)

	auth := newAuthenticator(routerOptions{Users: access.Users, Sessions: access.Sessions, OIDC: provider, Setup: access.Setup})
	assert.True(t, auth.guarded())
	w := serve(http.HandlerFunc(auth.handleGetSetup), adminRequest(http.MethodGet, "/auth/setup", "", nil))
	assert.Contains(t, w.Body.String(), `"none"`)
}
