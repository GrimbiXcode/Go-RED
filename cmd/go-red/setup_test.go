package main

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/GrimbiXcode/Go-RED/internal/adminauth"
	"github.com/GrimbiXcode/Go-RED/internal/dto"
)

const goodPassword = "a long password"

// setupServer is a server started with config in a fresh data directory.
func setupServer(t *testing.T, config Config) (http.Handler, logins, Config) {
	t.Helper()
	if config.DataDir == "" {
		config.DataDir = t.TempDir()
	}
	l, err := openLogins(config)
	require.NoError(t, err)
	_, h := newTestServerWith(t, routerOptions{
		AuthToken: config.AuthToken, Users: l.Users, Sessions: l.Sessions, AnonymousPermission: l.Anonymous,
		Setup: l.Setup, LocalOnly: l.LocalOnly,
	})
	return h, l, config
}

func setupInfo(t *testing.T, h http.Handler) dto.SetupInfo {
	t.Helper()
	w := serve(h, request(http.MethodGet, "/auth/setup", nil))
	require.Equal(t, http.StatusOK, w.Code)
	var info dto.SetupInfo
	decodeBody(t, w, &info)
	return info
}

func TestWhereTheServerListens(t *testing.T) {
	users := &AdminAuthConfig{Type: "credentials", Users: []AdminUserConfig{{Username: "a", Password: "$2a$08$zZWtXTja0fB1pzD4sHCMyOCMYz2Z6dNbM6tl8sJogENOMcxWV9DN.", Permissions: "*"}}}
	for name, tc := range map[string]struct {
		config           Config
		host             string
		localOnly, setup bool
		locked           bool
	}{
		"nothing configured":        {Config{}, "localhost", true, true, false},
		"loopback by name":          {Config{Host: "localhost"}, "localhost", true, true, false},
		"loopback by address":       {Config{Host: "127.0.0.2"}, "127.0.0.2", true, true, false},
		"network without a login":   {Config{Host: "0.0.0.0"}, "0.0.0.0", false, true, true},
		"token":                     {Config{AuthToken: testToken}, "", false, false, false},
		"token, one address":        {Config{AuthToken: testToken, Host: "10.0.0.5"}, "10.0.0.5", false, false, false},
		"users in the config file":  {Config{AdminAuth: users}, "", false, false, false},
		"deliberately without":      {Config{NoAuth: true}, "", false, false, false},
		"deliberately, behind here": {Config{NoAuth: true, Host: "localhost"}, "localhost", false, false, false},
	} {
		t.Run(name, func(t *testing.T) {
			tc.config.DataDir = t.TempDir()
			l, err := openLogins(tc.config)
			require.NoError(t, err)
			assert.Equal(t, tc.host, l.Host)
			assert.Equal(t, tc.localOnly, l.LocalOnly)
			require.Equal(t, tc.setup, l.Setup != nil)
			if tc.setup {
				assert.Equal(t, tc.locked, l.Setup.code != "")
			}
		})
	}
}

func TestLockedServerOpensWithTheCode(t *testing.T) {
	h, l, config := setupServer(t, Config{Host: "0.0.0.0"})
	assert.Equal(t, dto.SetupInfo{State: dto.SetupRequired, MinPassword: 12}, setupInfo(t, h))
	for _, path := range []string{"/api/flows", "/api/me", "/metrics", "/flows"} {
		assert.Equal(t, http.StatusUnauthorized, serve(h, request(http.MethodGet, path, nil)).Code, path)
	}
	assert.Equal(t, http.StatusOK, serve(h, request(http.MethodGet, "/api/health", nil)).Code)
	assert.JSONEq(t, `{"status":"ready"}`, serve(h, request(http.MethodGet, "/api/ready", nil)).Body.String())

	create := func(code, name, password string) (int, map[string]any) {
		w := do(t, h, http.MethodPost, "/auth/setup", dto.SetupRequest{Code: code, Username: name, Password: password})
		body := map[string]any{}
		decodeBody(t, w, &body)
		return w.Code, body
	}
	code, _ := create("", "ada", goodPassword)
	assert.Equal(t, http.StatusForbidden, code)
	code, _ = create(l.Setup.code[:10]+"0", "ada", goodPassword) // never in a code
	assert.Equal(t, http.StatusForbidden, code)
	assert.NoFileExists(t, filepath.Join(config.DataDir, usersFile))

	disconnected := 0
	l.Setup.done = func() { disconnected++ }
	code, body := create(strings.ToLower(strings.ReplaceAll(l.Setup.code, "-", " ")), " ada ", goodPassword)
	require.Equal(t, http.StatusOK, code, body)
	assert.Equal(t, 1, disconnected)
	token := body["access_token"].(string)
	assert.Equal(t, http.StatusOK, serve(h, request(http.MethodGet, "/api/flows", bearer(token))).Code)
	assert.Equal(t, http.StatusUnauthorized, serve(h, request(http.MethodGet, "/api/flows", nil)).Code)
	assert.Equal(t, dto.SetupNone, setupInfo(t, h).State)
	assert.Contains(t, serve(h, request(http.MethodGet, "/auth/login", nil)).Body.String(), "credentials")

	w := do(t, h, http.MethodPost, "/auth/setup", dto.SetupRequest{Code: l.Setup.code, Username: "eve", Password: goodPassword})
	assert.NotEqual(t, http.StatusOK, w.Code, "only the first user")

	info, err := os.Stat(filepath.Join(config.DataDir, usersFile))
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o600), info.Mode().Perm())

	// After a restart the user is still there, and so is the login.
	h, l, _ = setupServer(t, Config{DataDir: config.DataDir})
	assert.Nil(t, l.Setup)
	assert.Empty(t, l.Host, "protected, so it listens everywhere")
	assert.Equal(t, http.StatusOK, serve(h, request(http.MethodGet, "/api/flows", bearer(token))).Code)
	loginAs(t, h, "ada", goodPassword)
}

func TestLoginsOfRemovedUsersEnd(t *testing.T) {
	h, _, config := setupServer(t, Config{DataDir: t.TempDir()})
	w := serve(h, withBody(request(http.MethodPost, "/auth/setup", nil), `{"username":"ada","password":"a long password"}`))
	require.Equal(t, http.StatusOK, w.Code)
	var body map[string]any
	decodeBody(t, w, &body)
	require.NoError(t, os.Remove(filepath.Join(config.DataDir, usersFile)))

	h, _, _ = setupServer(t, Config{DataDir: config.DataDir, Host: "0.0.0.0"})
	assert.Equal(t, http.StatusUnauthorized, serve(h, request(http.MethodGet, "/api/flows", bearer(body["access_token"].(string)))).Code)
}

func TestSetupIsRateLimitedAndRefusesOtherSites(t *testing.T) {
	h, _, _ := setupServer(t, Config{Host: "0.0.0.0"})
	req := request(http.MethodPost, "/auth/setup", map[string]string{"Origin": "https://evil.example"})
	assert.Equal(t, http.StatusForbidden, serve(h, withBody(req, `{}`)).Code)
	last := 0
	for range 5 {
		last = do(t, h, http.MethodPost, "/auth/setup", dto.SetupRequest{Code: "x"}).Code
	}
	assert.Equal(t, http.StatusTooManyRequests, last)
}

func TestOpenServerOnlyAnswersThisComputer(t *testing.T) {
	h, _, config := setupServer(t, Config{})
	assert.Equal(t, dto.SetupInfo{State: dto.SetupOpen, MinPassword: 12, OpensNetwork: true}, setupInfo(t, h))

	get := func(host string, headers map[string]string) int {
		req := request(http.MethodGet, "/api/flows", headers)
		req.Host = host
		return serve(h, req).Code
	}
	for _, host := range []string{"localhost:8080", "LOCALHOST", "127.0.0.1:8080", "[::1]:8080", "gored.localhost:8080"} {
		assert.Equal(t, http.StatusOK, get(host, nil), host)
	}
	// A page of another site whose name points here (DNS rebinding) has a
	// matching Origin, so only the name gives it away.
	assert.Equal(t, http.StatusForbidden, get("evil.example:8080", map[string]string{"Origin": "http://evil.example:8080"}))
	assert.Equal(t, http.StatusForbidden, get("localhost.evil.example", nil))
	assert.Equal(t, http.StatusForbidden, get("192.168.1.5:8080", nil))
	assert.Equal(t, http.StatusForbidden, get("localhost:8080", map[string]string{"X-Forwarded-For": "192.168.1.9"}), "a proxy on this computer")

	w := serve(h, withBody(func() *http.Request {
		req := request(http.MethodPost, "/auth/setup", nil)
		req.Host = "evil.example"
		return req
	}(), `{"username":"eve","password":"a long password"}`))
	assert.Equal(t, http.StatusForbidden, w.Code)
	assert.NoFileExists(t, filepath.Join(config.DataDir, usersFile))

	req := withBody(request(http.MethodPost, "/auth/setup", nil), `{"username":"ada","password":"short"}`)
	assert.Equal(t, http.StatusUnprocessableEntity, serve(h, req).Code)
	req = withBody(request(http.MethodPost, "/auth/setup", nil), `{"username":"ada","password":"a long password"}`)
	require.Equal(t, http.StatusOK, serve(h, req).Code)
	// Protected now: a login is needed, whatever name the server has.
	assert.Equal(t, http.StatusUnauthorized, get("localhost:8080", nil))
	assert.Equal(t, http.StatusUnauthorized, get("gored.example", nil))
}

func TestDamagedUsersFileDoesNotOpenTheServer(t *testing.T) {
	for _, content := range []string{"{", "{}", `{"schemaVersion":1,"users":[]}`, `{"schemaVersion":9,"users":[{"username":"a"}]}`} {
		dir := t.TempDir()
		require.NoError(t, os.WriteFile(filepath.Join(dir, usersFile), []byte(content), 0o600))
		_, err := openLogins(Config{DataDir: dir})
		assert.Error(t, err, content)
	}
}

func TestSetAdmin(t *testing.T) {
	config := Config{DataDir: filepath.Join(t.TempDir(), "new"), SetAdmin: "ada"}
	require.ErrorIs(t, setAdmin(config, strings.NewReader("short\n")), adminauth.ErrPassword)
	require.NoError(t, setAdmin(config, strings.NewReader(goodPassword+"\r\n")))

	h, _, _ := setupServer(t, Config{DataDir: config.DataDir})
	token := loginAs(t, h, "ada", goodPassword)

	// A new password ends the old logins.
	require.NoError(t, setAdmin(config, strings.NewReader("another password")))
	h, _, _ = setupServer(t, Config{DataDir: config.DataDir})
	assert.Equal(t, http.StatusUnauthorized, serve(h, request(http.MethodGet, "/api/flows", bearer(token))).Code)
	loginAs(t, h, "ada", "another password")

	config.SetAdmin = "bob"
	require.NoError(t, setAdmin(config, strings.NewReader(goodPassword)))
	h, _, _ = setupServer(t, Config{DataDir: config.DataDir})
	loginAs(t, h, "ada", "another password")
	loginAs(t, h, "bob", goodPassword)

	config.AdminAuth = &AdminAuthConfig{}
	assert.ErrorContains(t, setAdmin(config, strings.NewReader(goodPassword)), "config file")
}
