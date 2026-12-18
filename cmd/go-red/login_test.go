package main

import (
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/crypto/bcrypt"

	"github.com/GrimbiXcode/Go-RED/internal/adminauth"
)

// usersServer is a server with an admin and a reader (passwords "admin-pw"
// and "reader-pw") and the given anonymous permission.
func usersServer(t *testing.T, anonymous adminauth.Permission) http.Handler {
	t.Helper()
	adminHash, err := testHash("admin-pw")
	require.NoError(t, err)
	readerHash, err := testHash("reader-pw")
	require.NoError(t, err)
	users, err := adminauth.NewUsers([]adminauth.User{
		{Username: "admin", PasswordHash: adminHash, Permission: adminauth.PermissionAll},
		{Username: "reader", PasswordHash: readerHash, Permission: adminauth.PermissionRead},
	})
	require.NoError(t, err)
	sessions, err := adminauth.OpenSessions(filepath.Join(t.TempDir(), sessionsFile), 0)
	require.NoError(t, err)
	_, h := newTestServerWith(t, routerOptions{Users: users, Sessions: sessions, AnonymousPermission: anonymous, RateLimitPerMinute: 600})
	return h
}

// login posts a form the way Node-RED's editor and node-red-admin do.
func login(t *testing.T, h http.Handler, fields url.Values) (int, map[string]any) {
	t.Helper()
	req := withBody(request(http.MethodPost, "/auth/token", nil), fields.Encode())
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	w := serve(h, req)
	var body map[string]any
	_ = json.Unmarshal(w.Body.Bytes(), &body)
	return w.Code, body
}

func loginAs(t *testing.T, h http.Handler, user, password string) string {
	t.Helper()
	code, body := login(t, h, url.Values{"client_id": {"node-red-admin"}, "grant_type": {"password"}, "scope": {"*"}, "username": {user}, "password": {password}})
	require.Equal(t, http.StatusOK, code, body)
	return body["access_token"].(string)
}

// testHash is a bcrypt hash at the lowest cost, so tests stay fast.
func testHash(password string) (string, error) {
	hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.MinCost)
	return string(hash), err
}

// withBody gives req a body.
func withBody(req *http.Request, body string) *http.Request {
	req.Body = io.NopCloser(strings.NewReader(body))
	req.ContentLength = int64(len(body))
	return req
}

func bearer(token string) map[string]string {
	return map[string]string{"Authorization": "Bearer " + token}
}

func TestLoginPrompts(t *testing.T) {
	h := usersServer(t, adminauth.PermissionNone)
	w := serve(h, request(http.MethodGet, "/auth/login", nil))
	require.Equal(t, http.StatusOK, w.Code)
	assert.JSONEq(t, `{"type":"credentials","prompts":[{"id":"username","type":"text","label":"user.username"},{"id":"password","type":"password","label":"user.password"}]}`, w.Body.String())

	_, plain := newTestServerWith(t, routerOptions{})
	w = serve(plain, request(http.MethodGet, "/auth/login", nil))
	assert.JSONEq(t, `{}`, w.Body.String(), "no users: Node-RED's answer for no login")
	w = serve(plain, request(http.MethodPost, "/auth/token", nil))
	assert.Equal(t, http.StatusNotFound, w.Code)
}

func TestLoginAndPermissions(t *testing.T) {
	h := usersServer(t, adminauth.PermissionNone)

	assert.Equal(t, http.StatusUnauthorized, serve(h, request(http.MethodGet, "/api/flows", nil)).Code)

	code, body := login(t, h, url.Values{"client_id": {"node-red-editor"}, "grant_type": {"password"}, "scope": {"*"}, "username": {"admin"}, "password": {"admin-pw"}})
	require.Equal(t, http.StatusOK, code)
	assert.Equal(t, "Bearer", body["token_type"])
	assert.EqualValues(t, adminauth.DefaultExpiry.Seconds(), body["expires_in"])
	admin := body["access_token"].(string)

	for name, fields := range map[string]url.Values{
		"wrong password": {"client_id": {"node-red-admin"}, "grant_type": {"password"}, "username": {"admin"}, "password": {"nope"}},
		"unknown user":   {"client_id": {"node-red-admin"}, "grant_type": {"password"}, "username": {"eve"}, "password": {"admin-pw"}},
	} {
		code, _ := login(t, h, fields)
		assert.Equal(t, http.StatusForbidden, code, name)
	}
	for name, fields := range map[string]url.Values{
		"unknown client": {"client_id": {"curl"}, "grant_type": {"password"}, "username": {"admin"}, "password": {"admin-pw"}},
		"other grant":    {"client_id": {"node-red-admin"}, "grant_type": {"client_credentials"}, "username": {"admin"}, "password": {"admin-pw"}},
		"finer scope":    {"client_id": {"node-red-admin"}, "grant_type": {"password"}, "scope": {"flows.read"}, "username": {"admin"}, "password": {"admin-pw"}},
	} {
		code, _ := login(t, h, fields)
		assert.Equal(t, http.StatusBadRequest, code, name)
	}

	assert.Equal(t, http.StatusOK, serve(h, request(http.MethodGet, "/api/flows", bearer(admin))).Code)
	assert.Equal(t, http.StatusCreated, serve(h, withBody(request(http.MethodPost, "/api/flows", bearer(admin)), `{"name":"x"}`)).Code)

	// A reader reads, but writes nothing.
	reader := loginAs(t, h, "reader", "reader-pw")
	assert.Equal(t, http.StatusOK, serve(h, request(http.MethodGet, "/api/flows", bearer(reader))).Code)
	assert.NotEqual(t, http.StatusUnauthorized, serve(h, request(http.MethodGet, "/ws", map[string]string{"Sec-WebSocket-Protocol": "gored, gored.token." + reader})).Code)
	assert.Equal(t, http.StatusForbidden, serve(h, withBody(request(http.MethodPost, "/api/flows", bearer(reader)), `{"name":"x"}`)).Code)

	// An admin who asks only for read gets read.
	code, body = login(t, h, url.Values{"client_id": {"node-red-admin"}, "grant_type": {"password"}, "scope": {"read"}, "username": {"admin"}, "password": {"admin-pw"}})
	require.Equal(t, http.StatusOK, code)
	narrowed := body["access_token"].(string)
	assert.Equal(t, http.StatusForbidden, serve(h, withBody(request(http.MethodPost, "/api/flows", bearer(narrowed)), `{"name":"x"}`)).Code)

	// JSON works as well as a form.
	req := withBody(request(http.MethodPost, "/auth/token", nil), `{"client_id":"node-red-editor","grant_type":"password","username":"reader","password":"reader-pw"}`)
	assert.Equal(t, http.StatusOK, serve(h, req).Code)

	// Revoke.
	req = withBody(request(http.MethodPost, "/auth/revoke", bearer(admin)), url.Values{"token": {admin}}.Encode())
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	assert.Equal(t, http.StatusOK, serve(h, req).Code)
	assert.Equal(t, http.StatusUnauthorized, serve(h, request(http.MethodGet, "/api/flows", bearer(admin))).Code)
	assert.Equal(t, http.StatusUnauthorized, serve(h, request(http.MethodGet, "/api/flows", bearer("forged-token-forged-token"))).Code)
}

func TestAnonymousReadAccess(t *testing.T) {
	h := usersServer(t, adminauth.PermissionRead)
	assert.Equal(t, http.StatusOK, serve(h, request(http.MethodGet, "/api/flows", nil)).Code)
	assert.Equal(t, http.StatusForbidden, serve(h, withBody(request(http.MethodPost, "/api/flows", nil), `{"name":"x"}`)).Code)
	assert.Equal(t, http.StatusUnauthorized, serve(h, request(http.MethodGet, "/api/flows", bearer("expired-or-forged-token"))).Code,
		"a bad token is refused, not taken as anonymous")
	admin := loginAs(t, h, "admin", "admin-pw")
	assert.Equal(t, http.StatusCreated, serve(h, withBody(request(http.MethodPost, "/api/flows", bearer(admin)), `{"name":"x"}`)).Code)
}

func TestStaticTokenBesideUsers(t *testing.T) {
	adminHash, err := testHash("admin-pw")
	require.NoError(t, err)
	users, err := adminauth.NewUsers([]adminauth.User{{Username: "admin", PasswordHash: adminHash, Permission: adminauth.PermissionAll}})
	require.NoError(t, err)
	_, h := newTestServerWith(t, routerOptions{AuthToken: testToken, Users: users})
	assert.Equal(t, http.StatusCreated, serve(h, withBody(request(http.MethodPost, "/api/flows", bearer(testToken)), `{"name":"x"}`)).Code)
	token := loginAs(t, h, "admin", "admin-pw")
	assert.Equal(t, http.StatusOK, serve(h, request(http.MethodGet, "/api/flows", bearer(token))).Code)
}

func TestLoginIsRateLimited(t *testing.T) {
	adminHash, err := testHash("admin-pw")
	require.NoError(t, err)
	users, err := adminauth.NewUsers([]adminauth.User{{Username: "admin", PasswordHash: adminHash, Permission: adminauth.PermissionAll}})
	require.NoError(t, err)
	_, h := newTestServerWith(t, routerOptions{Users: users, RateLimitPerMinute: 12})
	limited := false
	for i := 0; i < 10 && !limited; i++ {
		code, _ := login(t, h, url.Values{"client_id": {"node-red-admin"}, "grant_type": {"password"}, "username": {"admin"}, "password": {"guess"}})
		limited = code == http.StatusTooManyRequests
	}
	assert.True(t, limited, "password guessing runs into the rate limit")
}

func TestOpenAdminAuthAndHashPassword(t *testing.T) {
	hash, err := hashPasswordFromStdin(strings.NewReader("s3cret\n"))
	require.NoError(t, err)
	users, err := adminauth.NewUsers([]adminauth.User{{Username: "u", PasswordHash: hash, Permission: adminauth.PermissionAll}})
	require.NoError(t, err)
	_, ok := users.Authenticate("u", "s3cret")
	assert.True(t, ok)
	_, err = hashPasswordFromStdin(strings.NewReader("\n"))
	assert.Error(t, err)

	dir := t.TempDir()
	file := filepath.Join(dir, "config.yaml")
	require.NoError(t, os.WriteFile(file, []byte("adminAuth:\n  type: credentials\n  sessionExpiryTime: 3600\n  users:\n    - username: u\n      password: \""+hash+"\"\n      permissions: \"*\"\n  default:\n    permissions: read\n"), 0o600))
	cfg, _, err := loadConfig([]string{"-config", file, "-data-dir", dir}, func(string) string { return "" })
	require.NoError(t, err)
	gotUsers, sessions, anonymous, err := openAdminAuth(cfg)
	require.NoError(t, err)
	assert.Equal(t, 1, gotUsers.Len())
	assert.Equal(t, adminauth.PermissionRead, anonymous)
	token, expiry, err := sessions.Create("u", adminauth.PermissionAll)
	require.NoError(t, err)
	assert.Equal(t, 3600.0, expiry.Seconds())
	_, err = os.Stat(filepath.Join(dir, sessionsFile))
	assert.NoError(t, err)

	// Restarted without the user: the session is gone.
	cfg.AdminAuth.Users[0].Username = "v"
	_, sessions, _, err = openAdminAuth(cfg)
	require.NoError(t, err)
	_, ok = sessions.Lookup(token)
	assert.False(t, ok)

	for name, yaml := range map[string]string{
		"plain password": "adminAuth:\n  users:\n    - username: u\n      password: secret\n      permissions: \"*\"\n",
		"finer scope":    "adminAuth:\n  users:\n    - username: u\n      password: \"" + hash + "\"\n      permissions: flows.read\n",
		"no users":       "adminAuth:\n  type: credentials\n",
		"strategy":       "adminAuth:\n  type: strategy\n  users:\n    - username: u\n      password: \"" + hash + "\"\n      permissions: \"*\"\n",
	} {
		require.NoError(t, os.WriteFile(file, []byte(yaml), 0o600))
		_, _, err := loadConfig([]string{"-config", file}, func(string) string { return "" })
		assert.Error(t, err, name)
	}
}
