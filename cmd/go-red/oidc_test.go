package main

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	"github.com/coreos/go-oidc/v3/oidc/oidctest"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/GrimbiXcode/Go-RED/internal/adminauth"
	"github.com/GrimbiXcode/Go-RED/internal/dto"
)

const testCode = "the-authorization-code"

// fakeProvider is an OIDC provider: discovery and keys come from oidctest,
// the token endpoint checks code, PKCE verifier and refresh token, which
// works only once. Tests change the fields through set.
type fakeProvider struct {
	t   *testing.T
	srv *httptest.Server
	key *rsa.PrivateKey

	mu       sync.Mutex
	claims   map[string]any // of the ID token; iss, aud, exp and nonce are filled in
	userinfo map[string]any // nil: that endpoint fails
	nonce    string         // instead of the one asked for
	refresh  string         // the refresh token that works; empty: none is given
	revoked  bool           // refresh tokens are refused
	down     bool           // the token endpoint answers 503
	renewed  int
	// challenge and lastNonce are from the last login.
	challenge, lastNonce string
}

func newFakeProvider(t *testing.T) *fakeProvider {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)
	p := &fakeProvider{t: t, key: key, claims: ada(), refresh: "r0"}
	discovery := &oidctest.Server{PublicKeys: []oidctest.PublicKey{{PublicKey: key.Public(), KeyID: "k1", Algorithm: oidc.RS256}}}
	mux := http.NewServeMux()
	mux.Handle("/", discovery)
	mux.HandleFunc("GET /.well-known/openid-configuration", func(w http.ResponseWriter, r *http.Request) {
		rec := httptest.NewRecorder()
		discovery.ServeHTTP(rec, r)
		var doc map[string]any
		_ = json.Unmarshal(rec.Body.Bytes(), &doc)
		doc["end_session_endpoint"] = p.srv.URL + "/end-session"
		doc["userinfo_endpoint"] = p.srv.URL + "/userinfo"
		writeJSON(w, http.StatusOK, doc)
	})
	mux.HandleFunc("POST /token", p.token)
	mux.HandleFunc("GET /userinfo", func(w http.ResponseWriter, _ *http.Request) {
		p.mu.Lock()
		defer p.mu.Unlock()
		if p.userinfo == nil {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		writeJSON(w, http.StatusOK, p.userinfo)
	})
	p.srv = httptest.NewServer(mux)
	t.Cleanup(p.srv.Close)
	discovery.SetIssuer(p.srv.URL)
	return p
}

func ada() map[string]any {
	return map[string]any{"sub": "user-1", "email": "Ada@example.com", "email_verified": true, "groups": []string{"staff"}}
}

func (p *fakeProvider) set(change func()) {
	p.mu.Lock()
	defer p.mu.Unlock()
	change()
}

func (p *fakeProvider) token(w http.ResponseWriter, r *http.Request) {
	_ = r.ParseForm()
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.down {
		w.WriteHeader(http.StatusServiceUnavailable)
		return
	}
	claims := maps.Clone(p.claims)
	switch r.PostForm.Get("grant_type") {
	case "authorization_code":
		sum := sha256.Sum256([]byte(r.PostForm.Get("code_verifier")))
		if r.PostForm.Get("code") != testCode || base64.RawURLEncoding.EncodeToString(sum[:]) != p.challenge {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_grant"})
			return
		}
		claims["nonce"] = p.lastNonce
		if p.nonce != "" {
			claims["nonce"] = p.nonce
		}
	case "refresh_token":
		if p.revoked || r.PostForm.Get("refresh_token") != p.refresh {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_grant"})
			return
		}
		p.renewed++
		p.refresh += "+"
	}
	claims["iss"], claims["aud"], claims["exp"] = p.srv.URL, "go-red", time.Now().Add(24*time.Hour).Unix()
	raw, _ := json.Marshal(claims)
	out := map[string]any{"access_token": "at", "token_type": "Bearer", "expires_in": 3600, "id_token": oidctest.SignIDToken(p.key, "k1", oidc.RS256, string(raw))}
	if p.refresh != "" {
		out["refresh_token"] = p.refresh
	}
	writeJSON(w, http.StatusOK, out)
}

func (p *fakeProvider) config() OIDCConfig {
	return OIDCConfig{
		Name: "Test", Issuer: p.srv.URL, ClientID: "go-red", RedirectURL: "http://localhost:8080" + oidcCallbackPath,
		Users: []OIDCUserConfig{
			{Email: "ada@example.com", Permissions: "read"},
			{Group: "admins", Permissions: "*"},
			{Email: "@team.example", Permissions: "dashboard:home"},
			{Subject: "svc", Permissions: []any{"dashboard:home:operate"}},
		},
	}
}

// oidcServer is a server that only p signs in to; the clock is moved with
// the returned function.
func oidcServer(t *testing.T, p *fakeProvider, edit func(*OIDCConfig)) (http.Handler, *oidcAuth, func(time.Duration)) {
	t.Helper()
	config := p.config()
	if edit != nil {
		edit(&config)
	}
	settings, err := config.settings()
	require.NoError(t, err)
	a := newOIDCAuth(settings, 7*24*time.Hour)
	var mu sync.Mutex
	now := time.Now()
	a.now = func() time.Time {
		mu.Lock()
		defer mu.Unlock()
		return now
	}
	users, err := adminauth.NewUsers(nil)
	require.NoError(t, err)
	_, h := newTestServerWith(t, routerOptions{Users: users, OIDC: a})
	return h, a, func(d time.Duration) {
		mu.Lock()
		defer mu.Unlock()
		now = now.Add(d)
	}
}

func cookieNamed(w *httptest.ResponseRecorder, name string) *http.Cookie {
	for _, c := range w.Result().Cookies() {
		if c.Name == name && c.MaxAge > 0 {
			return c
		}
	}
	return nil
}

// startLogin is GET /auth/oidc/login; it notes what the provider would see.
func startLogin(t *testing.T, h http.Handler, p *fakeProvider, next string) (string, *http.Cookie) {
	t.Helper()
	w := serve(h, request("GET", oidcLoginPath+"?next="+url.QueryEscape(next), nil))
	require.Equal(t, http.StatusFound, w.Code, w.Body.String())
	to, err := url.Parse(w.Header().Get("Location"))
	require.NoError(t, err)
	q := to.Query()
	assert.Equal(t, "S256", q.Get("code_challenge_method"))
	assert.Equal(t, "openid profile email", q.Get("scope"))
	p.set(func() { p.challenge, p.lastNonce = q.Get("code_challenge"), q.Get("nonce") })
	c := cookieNamed(w, loginCookieName)
	require.NotNil(t, c)
	assert.True(t, c.HttpOnly)
	return q.Get("state"), c
}

func callback(h http.Handler, state string, c *http.Cookie) *httptest.ResponseRecorder {
	r := request("GET", oidcCallbackPath+"?code="+testCode+"&state="+url.QueryEscape(state), nil)
	if c != nil {
		r.AddCookie(c)
	}
	return serve(h, r)
}

// signIn runs the whole flow and returns the answer with the token.
func signIn(t *testing.T, h http.Handler, p *fakeProvider) map[string]any {
	t.Helper()
	w := callback(h, "", nil)
	assert.Equal(t, http.StatusBadRequest, w.Code)
	state, c := startLogin(t, h, p, "/flow/a?x=1")
	w = callback(h, state, c)
	require.Equal(t, http.StatusFound, w.Code, w.Body.String())
	assert.Equal(t, "/flow/a?x=1#signed-in", w.Header().Get("Location"))
	kept := cookieNamed(w, tokenCookieName)
	require.NotNil(t, kept)
	assert.True(t, kept.HttpOnly)
	assert.Equal(t, http.SameSiteStrictMode, kept.SameSite)
	r := request("POST", oidcTokenPath, map[string]string{"Origin": "http://localhost:8080"})
	r.AddCookie(kept)
	w = serve(h, r)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var out map[string]any
	decodeBody(t, w, &out)
	return out
}

func statusWith(h http.Handler, method, target string, token any) int {
	return serve(h, request(method, target, bearer(token.(string)))).Code
}

func TestOIDCSignIn(t *testing.T) {
	p := newFakeProvider(t)
	h, _, _ := oidcServer(t, p, nil)

	w := serve(h, request("GET", "/auth/login", nil))
	assert.JSONEq(t, `{"type":"strategy","prompts":[{"type":"button","label":"Test","url":"/auth/oidc/login"}],"oidc":{"name":"Test","url":"/auth/oidc/login"}}`, w.Body.String())
	code, _ := login(t, h, url.Values{"client_id": {"node-red-admin"}, "grant_type": {"password"}, "username": {"a"}, "password": {"b"}})
	assert.Equal(t, http.StatusNotFound, code)

	got := signIn(t, h, p)
	assert.Equal(t, "ada@example.com", got["user"])
	token := got["access_token"]
	assert.Equal(t, http.StatusOK, statusWith(h, "GET", "/api/flows", token))
	assert.Equal(t, http.StatusForbidden, statusWith(h, "POST", "/api/flows", token), "only what the rule gives")
	var me dto.Access
	decodeBody(t, serve(h, request("GET", "/api/me", bearer(token.(string)))), &me)
	assert.Equal(t, "ada@example.com", me.User)
	assert.True(t, me.Editor)
	assert.False(t, me.Edit)

	w = serve(h, withBody(request("POST", "/auth/revoke", bearer(token.(string))), "{}"))
	var out struct {
		LogoutURL string `json:"logoutUrl"`
	}
	assert.Equal(t, http.StatusUnauthorized, statusWith(h, "GET", "/api/flows", token))
	_ = json.Unmarshal(w.Body.Bytes(), &out)
	to, err := url.Parse(out.LogoutURL)
	require.NoError(t, err)
	assert.Equal(t, "/end-session", to.Path)
	assert.Equal(t, "http://localhost:8080/", to.Query().Get("post_logout_redirect_uri"))
	assert.NotEmpty(t, to.Query().Get("id_token_hint"))

	h, _, _ = oidcServer(t, p, func(c *OIDCConfig) { c.Logout = "local" })
	w = serve(h, withBody(request("POST", "/auth/revoke", bearer(signIn(t, h, p)["access_token"].(string))), "{}"))
	assert.JSONEq(t, `{}`, w.Body.String())
}

func TestOIDCRefusesWhatDoesNotFit(t *testing.T) {
	p := newFakeProvider(t)
	h, a, wait := oidcServer(t, p, nil)

	state, c := startLogin(t, h, p, "/")
	assert.Equal(t, http.StatusBadRequest, callback(h, state, nil).Code, "another browser")
	assert.Equal(t, http.StatusBadRequest, callback(h, "other", c).Code, "another state")
	forged := *c
	forged.Value = "x" + c.Value
	assert.Equal(t, http.StatusBadRequest, callback(h, state, &forged).Code)
	p.set(func() { p.nonce = "other" })
	assert.Equal(t, http.StatusBadGateway, callback(h, state, c).Code, "a replayed id token")
	p.set(func() { p.nonce = "" })
	wait(loginCookieTTL + time.Minute)
	assert.Equal(t, http.StatusBadRequest, callback(h, state, c).Code, "too late")

	for name, claims := range map[string]map[string]any{
		"stranger":           {"sub": "x", "email": "eve@example.org", "email_verified": true},
		"address unverified": {"sub": "x", "email": "ada@example.com", "email_verified": false},
		"address unchecked":  {"sub": "x", "email": "ada@example.com"},
		"other domain":       {"sub": "x", "email": "a@evilteam.example", "email_verified": true},
	} {
		p.set(func() { p.claims = claims })
		state, c = startLogin(t, h, p, "/")
		w := callback(h, state, c)
		assert.Equal(t, http.StatusForbidden, w.Code, name)
		assert.Nil(t, cookieNamed(w, tokenCookieName), name)
	}
	assert.Empty(t, a.sessions)

	assert.Equal(t, http.StatusUnauthorized, serve(h, request("POST", oidcTokenPath, nil)).Code)
	_, without := newTestServerWith(t, routerOptions{})
	assert.Equal(t, http.StatusNotFound, serve(without, request("GET", oidcLoginPath, nil)).Code)
}

func TestOIDCTokenIsOnlyForThisSite(t *testing.T) {
	p := newFakeProvider(t)
	h, a, _ := oidcServer(t, p, nil)
	r := request("POST", oidcTokenPath, map[string]string{"Origin": "http://evil.example"})
	r.AddCookie(&http.Cookie{Name: tokenCookieName, Value: a.keep(&oidcSession{expires: a.now().Add(time.Hour)})})
	assert.Equal(t, http.StatusForbidden, serve(h, r).Code)
}

func TestOIDCSessionFollowsTheProvider(t *testing.T) {
	p := newFakeProvider(t)
	h, _, wait := oidcServer(t, p, nil)
	token := signIn(t, h, p)["access_token"]
	read := func() int { return statusWith(h, "GET", "/api/flows", token) }

	assert.Equal(t, http.StatusOK, read())
	assert.Zero(t, p.renewed, "not asked before it is time")

	// Rights change with the groups, and refresh tokens that work once do.
	p.set(func() { p.claims["groups"] = []string{"admins"} })
	assert.Equal(t, http.StatusForbidden, statusWith(h, "DELETE", "/api/points/none", token))
	wait(oidcRecheck)
	assert.Equal(t, http.StatusOK, read())
	var me dto.Access
	decodeBody(t, serve(h, request("GET", "/api/me", bearer(token.(string)))), &me)
	assert.True(t, me.Edit)
	wait(oidcRecheck)
	assert.Equal(t, http.StatusOK, read())
	assert.Equal(t, 2, p.renewed)

	// A provider that is away for a moment throws nobody out, but not for ever.
	p.set(func() { p.down = true })
	wait(oidcUnconfirmed / 2)
	assert.Equal(t, http.StatusOK, read())
	p.set(func() { p.down = false })
	wait(oidcRetry)
	assert.Equal(t, http.StatusOK, read())
	assert.Equal(t, 3, p.renewed)

	p.set(func() { p.revoked = true })
	wait(oidcRecheck)
	assert.Equal(t, http.StatusUnauthorized, read(), "blocked at the provider")
	p.set(func() { p.revoked = false })
	assert.Equal(t, http.StatusUnauthorized, read())

	token = signIn(t, h, p)["access_token"]
	p.set(func() { p.down = true })
	wait(oidcUnconfirmed)
	assert.Equal(t, http.StatusUnauthorized, read())
	p.set(func() { p.down = false })

	token = signIn(t, h, p)["access_token"]
	p.set(func() {
		p.claims = map[string]any{"sub": "user-1", "email": "gone@example.org", "email_verified": true, "groups": []string{}}
	})
	wait(oidcRecheck)
	assert.Equal(t, http.StatusUnauthorized, read(), "no rule gives anything any more")

	// Without a refresh token the provider cannot be asked.
	p.set(func() { p.claims, p.refresh = ada(), "" })
	token = signIn(t, h, p)["access_token"]
	wait(oidcUnconfirmed - time.Second)
	assert.Equal(t, http.StatusOK, read())
	wait(time.Second)
	assert.Equal(t, http.StatusUnauthorized, read())
}

func TestOIDCAsksUserInfoForWhatIsMissing(t *testing.T) {
	p := newFakeProvider(t)
	h, _, wait := oidcServer(t, p, nil)
	p.set(func() {
		p.claims = map[string]any{"sub": "u"}
		p.userinfo = map[string]any{"sub": "u", "email": "b@team.example", "email_verified": true, "groups": []string{"admins"}}
	})
	got := signIn(t, h, p)
	assert.Equal(t, "b@team.example", got["user"])
	read := func() int { return statusWith(h, "GET", "/api/flows", got["access_token"]) }
	assert.Equal(t, http.StatusOK, read())
	p.set(func() { p.userinfo = nil })
	wait(oidcRecheck)
	assert.Equal(t, http.StatusOK, read(), "no answer is not a no")

	p.set(func() { p.userinfo = map[string]any{"sub": "other", "groups": []string{"admins"}} })
	state, c := startLogin(t, h, p, "/")
	assert.Equal(t, http.StatusForbidden, callback(h, state, c).Code, "about somebody else")
}

func TestOIDCRules(t *testing.T) {
	c := (&fakeProvider{srv: &httptest.Server{URL: "https://id.example"}}).config()
	c.Permissions = "dashboard:garden"
	s, err := c.settings()
	require.NoError(t, err)
	for want, claims := range map[adminauth.Permission]map[string]any{
		"dashboard:garden":                {},
		"read":                            {"email": "ADA@example.com", "email_verified": true},
		"*":                               {"groups": "admins"},
		"dashboard:garden,dashboard:home": {"email": "x@team.example", "email_verified": true},
	} {
		assert.Equal(t, want, s.user("x", claims).permission)
	}
	assert.Equal(t, adminauth.Permission("dashboard:garden,dashboard:home:operate"), s.user("svc", nil).permission)
	u := s.user("x", map[string]any{"name": "admin", "preferred_username": "admin", "email": "admin@example.org"})
	assert.Equal(t, "x", u.name, "nobody picks their own name")
}

func TestOIDCConfig(t *testing.T) {
	file := filepath.Join(t.TempDir(), "go-red.yaml")
	write := func(extra string) {
		require.NoError(t, os.WriteFile(file, []byte("adminAuth:\n  oidc:\n    issuer: https://id.example\n    clientId: go-red\n    redirectUrl: https://red.example/auth/oidc/callback\n"+extra), 0o600))
	}
	env := map[string]string{"GORED_OIDC_CLIENT_SECRET": "very-secret"}
	getenv := func(k string) string { return env[k] }
	write("    users:\n      - group: admins\n        permissions: \"*\"\n")
	cfg, _, err := loadConfig([]string{"-config", file}, getenv)
	require.NoError(t, err)
	a, err := openOIDC(cfg)
	require.NoError(t, err)
	assert.Equal(t, "very-secret", a.cfg.ClientSecret)
	assert.Equal(t, "id.example", a.cfg.Name)
	assert.True(t, a.secure)
	users, _, _, err := openAdminAuth(cfg)
	require.NoError(t, err)
	assert.Zero(t, users.Len())

	_, _, err = loadConfig(nil, getenv)
	assert.ErrorContains(t, err, "GORED_OIDC_CLIENT_SECRET")
	for extra, message := range map[string]string{
		"": "nobody may sign in",
		"    users: [{group: a, email: b, permissions: read}]\n": "one of email, group and subject",
		"    users: [{group: a}]\n":                              "no permissions",
		"    users: [{group: a, permissions: flows.write}]\n":    "unsupported permission",
		"    permissions: read\n    logout: never\n":             "logout",
	} {
		write(extra)
		_, _, err := loadConfig([]string{"-config", file}, getenv)
		assert.ErrorContains(t, err, message)
	}
	for _, change := range []func(*OIDCConfig){
		func(c *OIDCConfig) { c.Issuer = "http://id.example" },
		func(c *OIDCConfig) { c.ClientID = "" },
		func(c *OIDCConfig) { c.RedirectURL = "https://red.example/" },
	} {
		c := OIDCConfig{Issuer: "https://id.example", ClientID: "x", RedirectURL: "https://red.example/auth/oidc/callback", Permissions: "read"}
		_, err := c.settings()
		require.NoError(t, err)
		change(&c)
		_, err = c.settings()
		assert.Error(t, err)
	}
}

func TestSafeNext(t *testing.T) {
	for next, want := range map[string]string{
		"/flow/a?x=1#y":  "/flow/a?x=1#signed-in",
		"":               "/#signed-in",
		"//evil.example": "/#signed-in", `/\evil.example`: "/#signed-in", "https://evil.example/": "/#signed-in",
		"/\t/evil.example": "/#signed-in", "/auth/oidc/login": "/#signed-in", "flow": "/#signed-in",
	} {
		assert.Equal(t, want, safeNext(next), strings.TrimSpace(next))
	}
}
