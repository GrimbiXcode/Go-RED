package main

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	"golang.org/x/oauth2"

	"github.com/GrimbiXcode/Go-RED/internal/adminauth"
	"github.com/GrimbiXcode/Go-RED/internal/audit"
)

// Sign-in through an OpenID Connect provider (docs/PROTOCOL.md, "OpenID
// Connect").
//
// GET /auth/oidc/login sends the browser to the provider (authorization code
// flow with PKCE; state and nonce wait in a short-lived signed cookie), GET
// /auth/oidc/callback checks what comes back, works out the permission from
// the configured rules and starts a session. The page then trades a cookie
// that only POST /auth/oidc/token receives for the access token, which is
// used like every other one.
//
// The provider stays in charge: a session is confirmed with its refresh
// token every oidcRecheck, which also renews the permission. Sessions are
// only in memory, because a refresh token does not belong on disk.

const (
	oidcLoginPath    = "/auth/oidc/login"
	oidcCallbackPath = "/auth/oidc/callback"
	oidcTokenPath    = "/auth/oidc/token"

	// oidcSignedIn is the fragment that tells the page to fetch its token.
	oidcSignedIn = "signed-in"

	loginCookieName = "gored_login"
	loginCookieTTL  = 10 * time.Minute
	tokenCookieName = "gored_token"
	tokenCookieTTL  = time.Minute

	// oidcHTTPTimeout bounds each request to the provider while somebody
	// signs in, oidcRecheckTimeout the confirmation of a session, which a
	// request to Go-RED waits for.
	oidcHTTPTimeout    = 15 * time.Second
	oidcRecheckTimeout = 5 * time.Second

	// oidcRecheck is how often a session is confirmed, oidcRetry the pause
	// after the provider did not answer.
	oidcRecheck = 5 * time.Minute
	oidcRetry   = 30 * time.Second
	// oidcUnconfirmed is how long a session lasts without the provider: when
	// it does not answer, or gave no refresh token.
	oidcUnconfirmed = time.Hour

	oidcLogoutProvider = "provider"
	oidcLogoutLocal    = "local"
)

// OIDCConfig is the oidc key of adminAuth.
type OIDCConfig struct {
	// Name is what the button calls the provider; default its host name.
	Name         string `yaml:"name"`
	Issuer       string `yaml:"issuer"`
	ClientID     string `yaml:"clientId"`
	ClientSecret string `yaml:"clientSecret"`
	// RedirectURL is the public address of oidcCallbackPath.
	RedirectURL string `yaml:"redirectUrl"`
	// Scopes are asked for besides openid; default profile and email.
	Scopes []string `yaml:"scopes"`
	// GroupsClaim names the claim with the groups; default groups.
	GroupsClaim string `yaml:"groupsClaim"`
	// Logout says whether signing out ends the session at the provider, too:
	// provider (default) or local.
	Logout string `yaml:"logout"`
	// Permissions are for everybody the provider signs in; default none.
	Permissions any              `yaml:"permissions"`
	Users       []OIDCUserConfig `yaml:"users"`
}

// OIDCUserConfig gives permissions to the users it matches by exactly one of
// Email, Group and Subject. Those of all matching entries add up.
type OIDCUserConfig struct {
	// Email is a verified address, or @domain for all of a domain.
	Email       string `yaml:"email"`
	Group       string `yaml:"group"`
	Subject     string `yaml:"subject"`
	Permissions any    `yaml:"permissions"`
}

type oidcRule struct {
	email, group, subject string
	permission            adminauth.Permission
}

// oidcSettings is a checked OIDCConfig.
type oidcSettings struct {
	OIDCConfig
	everybody adminauth.Permission
	rules     []oidcRule
}

func isLoopback(host string) bool {
	ip := net.ParseIP(host)
	return host == "localhost" || ip != nil && ip.IsLoopback()
}

// settings checks c and fills in the defaults.
func (c OIDCConfig) settings() (oidcSettings, error) {
	fail := func(format string, args ...any) (oidcSettings, error) {
		return oidcSettings{}, fmt.Errorf("adminAuth: oidc: "+format, args...)
	}
	issuer, err := url.Parse(c.Issuer)
	if err != nil || issuer.Host == "" || issuer.Scheme != "https" && !(issuer.Scheme == "http" && isLoopback(issuer.Hostname())) {
		return fail("issuer must be an https:// address")
	}
	if c.ClientID == "" {
		return fail("clientId is missing")
	}
	redirect, err := url.Parse(c.RedirectURL)
	if err != nil || redirect.Host == "" || redirect.Scheme != "https" && redirect.Scheme != "http" || redirect.Path != oidcCallbackPath || redirect.RawQuery != "" || redirect.Fragment != "" {
		return fail("redirectUrl must be the address of this server with the path %s", oidcCallbackPath)
	}
	switch c.Logout {
	case "":
		c.Logout = oidcLogoutProvider
	case oidcLogoutProvider, oidcLogoutLocal:
	default:
		return fail("logout must be %s or %s", oidcLogoutProvider, oidcLogoutLocal)
	}
	if c.Name == "" {
		c.Name = issuer.Hostname()
	}
	if c.Scopes == nil {
		c.Scopes = []string{"profile", "email"}
	}
	if c.GroupsClaim == "" {
		c.GroupsClaim = "groups"
	}
	s := oidcSettings{OIDCConfig: c}
	if s.everybody, err = adminauth.ParsePermission(c.Permissions); err != nil {
		return fail("%w", err)
	}
	for i, u := range c.Users {
		given := 0
		for _, v := range []string{u.Email, u.Group, u.Subject} {
			if v != "" {
				given++
			}
		}
		if given != 1 {
			return fail("entry %d of users needs one of email, group and subject", i+1)
		}
		p, err := adminauth.ParsePermission(u.Permissions)
		if err != nil {
			return fail("entry %d of users: %w", i+1, err)
		}
		if p == adminauth.PermissionNone {
			return fail("entry %d of users has no permissions", i+1)
		}
		s.rules = append(s.rules, oidcRule{email: strings.ToLower(u.Email), group: u.Group, subject: u.Subject, permission: p})
	}
	if s.everybody == adminauth.PermissionNone && len(s.rules) == 0 {
		return fail("nobody may sign in; add users or permissions")
	}
	return s, nil
}

// oidcUser is what the provider says about somebody, and what that means here.
type oidcUser struct {
	subject    string
	name       string
	permission adminauth.Permission
}

// user reads the claims about subject and applies the rules. The name goes
// into logs and picks who gets a notice, so it is never one that users can
// give themselves: the verified address, else the subject.
func (s oidcSettings) user(subject string, claims map[string]any) oidcUser {
	u := oidcUser{subject: subject, name: sanitizeString(subject)}
	email, _ := claims["email"].(string)
	// A missing email_verified does not count as verified.
	if verified, _ := claims["email_verified"].(bool); !verified {
		email = ""
	}
	email = strings.ToLower(sanitizeString(email))
	if email != "" {
		u.name = email
	}
	groups := map[string]bool{}
	switch g := claims[s.GroupsClaim].(type) {
	case string:
		groups[g] = true
	case []any:
		for _, item := range g {
			if name, ok := item.(string); ok {
				groups[name] = true
			}
		}
	}
	granted := []string{string(s.everybody)}
	for _, r := range s.rules {
		switch {
		case r.subject != "" && r.subject == subject,
			r.group != "" && groups[r.group],
			r.email != "" && r.email == email,
			strings.HasPrefix(r.email, "@") && strings.HasSuffix(email, r.email):
			granted = append(granted, string(r.permission))
		}
	}
	u.permission, _ = adminauth.ParsePermission(granted) // each was parsed before
	return u
}

// wantsMore reports whether claims lack something that the rules or the name
// use; some providers only tell it at their userinfo endpoint.
func (s oidcSettings) wantsMore(claims map[string]any) bool {
	if claims["email"] == nil || claims["email_verified"] == nil {
		return true
	}
	for _, r := range s.rules {
		if r.group != "" && claims[s.GroupsClaim] == nil {
			return true
		}
	}
	return false
}

// oidcSession is one sign-in. mu is held while the provider confirms it.
type oidcSession struct {
	mu      sync.Mutex
	user    oidcUser
	refresh string
	idToken string // the hint for signing out at the provider
	expires time.Time
	// confirmed is when the provider last said so, next when to ask again.
	confirmed, next time.Time
	ended           bool
}

// oidcAuth runs the sign-in and keeps its sessions.
type oidcAuth struct {
	// loggedIn is authenticator.loggedIn.
	loggedIn func(r *http.Request, action, user string, result audit.Result, details map[string]any)

	cfg      oidcSettings
	secure   bool   // the redirect URL is https, so cookies are Secure
	root     string // the editor's address, to come back to after signing out
	loginKey []byte // signs the login cookie; a restart ends sign-ins under way
	expiry   time.Duration
	client   *http.Client
	now      func() time.Time

	discovery sync.Mutex
	provider  *oidc.Provider // discovered lazily, kept once it worked

	mu       sync.Mutex
	sessions map[[sha256.Size]byte]*oidcSession
}

// newOIDCAuth prepares sign-in. The provider is discovered on first use (and
// again after a failure), so one that is down does not keep Go-RED from
// starting.
func newOIDCAuth(cfg oidcSettings, expiry time.Duration) *oidcAuth {
	redirect, _ := url.Parse(cfg.RedirectURL) // checked by settings
	return &oidcAuth{
		cfg:      cfg,
		secure:   redirect.Scheme == "https",
		root:     (&url.URL{Scheme: redirect.Scheme, Host: redirect.Host, Path: "/"}).String(),
		loginKey: []byte(randomString()),
		expiry:   expiry,
		client:   &http.Client{Timeout: oidcHTTPTimeout},
		now:      time.Now,
		sessions: map[[sha256.Size]byte]*oidcSession{},
	}
}

// clientContext carries the HTTP client for the provider. It is never
// cancelled: go-oidc keeps the context of NewProvider for later key fetches.
func (a *oidcAuth) clientContext() context.Context {
	return oidc.ClientContext(context.Background(), a.client)
}

// discover returns the provider, running discovery if it has not worked yet.
func (a *oidcAuth) discover() (*oidc.Provider, error) {
	a.discovery.Lock()
	defer a.discovery.Unlock()
	if a.provider != nil {
		return a.provider, nil
	}
	p, err := oidc.NewProvider(a.clientContext(), a.cfg.Issuer)
	if err != nil {
		return nil, err
	}
	a.provider = p
	return p, nil
}

func (a *oidcAuth) oauthConfig(p *oidc.Provider) *oauth2.Config {
	return &oauth2.Config{
		ClientID:     a.cfg.ClientID,
		ClientSecret: a.cfg.ClientSecret,
		RedirectURL:  a.cfg.RedirectURL,
		Endpoint:     p.Endpoint(),
		Scopes:       append([]string{oidc.ScopeOpenID}, a.cfg.Scopes...),
	}
}

func (a *oidcAuth) setCookie(w http.ResponseWriter, name, value, path string, ttl time.Duration, sameSite http.SameSite) {
	maxAge := int(ttl.Seconds())
	if maxAge == 0 {
		maxAge = -1
	}
	http.SetCookie(w, &http.Cookie{Name: name, Value: value, Path: path, MaxAge: maxAge, HttpOnly: true, Secure: a.secure, SameSite: sameSite})
}

// loginState is the content of the login cookie.
type loginState struct {
	State    string `json:"s"`
	Nonce    string `json:"n"`
	Verifier string `json:"v"`
	Next     string `json:"r"`
	Expires  int64  `json:"e"`
}

// handleLogin starts the sign-in: GET /auth/oidc/login[?next=/path].
func (a *oidcAuth) handleLogin(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	p, err := a.discover()
	if err != nil {
		slog.Error("oidc discovery failed", "issuer", a.cfg.Issuer, "err", err)
		authErrorPage(w, http.StatusBadGateway, "The sign-in provider is not reachable. Try again in a moment.")
		return
	}
	st := loginState{
		State:    randomString(),
		Nonce:    randomString(),
		Verifier: oauth2.GenerateVerifier(),
		Next:     safeNext(r.URL.Query().Get("next")),
		Expires:  a.now().Add(loginCookieTTL).Unix(),
	}
	value, err := signCookie(a.loginKey, st)
	if err != nil {
		slog.Error("oidc login cookie", "err", err)
		authErrorPage(w, http.StatusInternalServerError, "Sign-in could not be started.")
		return
	}
	// Lax, because the provider's redirect has to bring it back.
	a.setCookie(w, loginCookieName, value, oidcCallbackPath, loginCookieTTL, http.SameSiteLaxMode)
	http.Redirect(w, r, a.oauthConfig(p).AuthCodeURL(st.State, oidc.Nonce(st.Nonce), oauth2.S256ChallengeOption(st.Verifier)), http.StatusFound)
}

// handleCallback finishes the sign-in: GET /auth/oidc/callback?code=&state=.
func (a *oidcAuth) handleCallback(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	// The login cookie is single use, whatever happens next.
	a.setCookie(w, loginCookieName, "", oidcCallbackPath, 0, http.SameSiteLaxMode)

	var st loginState
	c, err := r.Cookie(loginCookieName)
	if err != nil || !verifyCookie(a.loginKey, c.Value, &st) || a.now().Unix() > st.Expires {
		reason := "expired"
		switch {
		case err != nil:
			reason = "missing (blocked, or sent to another host than the redirect URL)"
		case st.Expires == 0:
			reason = "invalid signature (the server was restarted, or tampered)"
		}
		slog.Info("oidc callback without a usable sign-in cookie", "cookie", reason, "host", r.Host)
		authErrorPage(w, http.StatusBadRequest, "The sign-in expired or was started in another browser. Please sign in again.")
		return
	}
	q := r.URL.Query()
	if subtle.ConstantTimeCompare([]byte(q.Get("state")), []byte(st.State)) != 1 {
		slog.Info("oidc callback does not match the sign-in it answers")
		authErrorPage(w, http.StatusBadRequest, "The sign-in response did not match. Please sign in again.")
		return
	}
	if e := q.Get("error"); e != "" || q.Get("code") == "" {
		slog.Info("oidc provider refused sign-in", "error", sanitizeString(e), "description", sanitizeString(q.Get("error_description")))
		authErrorPage(w, http.StatusForbidden, "The sign-in provider did not sign you in.")
		return
	}
	s, err := a.exchange(r.Context(), q.Get("code"), st)
	if err != nil {
		slog.Error("oidc sign-in failed", "err", err)
		authErrorPage(w, http.StatusBadGateway, "Sign-in failed. Please try again.")
		return
	}
	if s.user.permission == adminauth.PermissionNone {
		slog.Warn("oidc sign-in refused: no permissions", "user", s.user.name, "subject", sanitizeString(s.user.subject))
		a.report(r, s.user.name, audit.Denied)
		authErrorPage(w, http.StatusForbidden, "Your account is not allowed to use this Go-RED server.")
		return
	}
	slog.Info("login", "user", s.user.name, "via", "oidc", "permission", string(s.user.permission))
	a.report(r, s.user.name, audit.OK)
	a.setCookie(w, tokenCookieName, a.keep(s), oidcTokenPath, tokenCookieTTL, http.SameSiteStrictMode)
	http.Redirect(w, r, st.Next, http.StatusFound)
}

// report tells the audit log who signed in.
func (a *oidcAuth) report(r *http.Request, user string, result audit.Result) {
	if a.loggedIn != nil {
		a.loggedIn(r, "login", user, result, map[string]any{"provider": true})
	}
}

// exchange trades the code for a session.
func (a *oidcAuth) exchange(ctx context.Context, code string, st loginState) (*oidcSession, error) {
	p, err := a.discover()
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(oidc.ClientContext(ctx, a.client), oidcHTTPTimeout)
	defer cancel()
	token, err := a.oauthConfig(p).Exchange(ctx, code, oauth2.VerifierOption(st.Verifier))
	if err != nil {
		return nil, fmt.Errorf("code exchange: %w", err)
	}
	raw, idToken, claims, err := a.idToken(ctx, p, token)
	if err != nil {
		return nil, err
	}
	if idToken == nil {
		return nil, errors.New("token response without id_token")
	}
	if subtle.ConstantTimeCompare([]byte(idToken.Nonce), []byte(st.Nonce)) != 1 {
		return nil, errors.New("id token nonce mismatch")
	}
	if err := a.addUserInfo(ctx, p, token, idToken.Subject, claims); err != nil {
		slog.Warn("oidc userinfo failed, going by the id token alone", "err", err)
	}
	now := a.now()
	s := &oidcSession{user: a.cfg.user(idToken.Subject, claims), refresh: token.RefreshToken, idToken: raw, expires: now.Add(a.expiry), confirmed: now, next: now.Add(oidcRecheck)}
	if s.refresh == "" && a.expiry > oidcUnconfirmed {
		s.expires = now.Add(oidcUnconfirmed)
	}
	return s, nil
}

// idToken checks the ID token of a token response; it is nil if there is none.
func (a *oidcAuth) idToken(ctx context.Context, p *oidc.Provider, token *oauth2.Token) (string, *oidc.IDToken, map[string]any, error) {
	claims := map[string]any{}
	raw, _ := token.Extra("id_token").(string)
	if raw == "" {
		return "", nil, claims, nil
	}
	t, err := p.VerifierContext(a.clientContext(), &oidc.Config{ClientID: a.cfg.ClientID, Now: a.now}).Verify(ctx, raw)
	if err != nil {
		return "", nil, nil, fmt.Errorf("id token: %w", err)
	}
	if t.Subject == "" {
		return "", nil, nil, errors.New("id token without a subject")
	}
	return raw, t, claims, t.Claims(&claims)
}

// addUserInfo adds what the userinfo endpoint says to claims, if they lack
// something and the provider has one.
func (a *oidcAuth) addUserInfo(ctx context.Context, p *oidc.Provider, token *oauth2.Token, subject string, claims map[string]any) error {
	if p.UserInfoEndpoint() == "" || !a.cfg.wantsMore(claims) {
		return nil
	}
	info, err := p.UserInfo(ctx, oauth2.StaticTokenSource(token))
	if err != nil {
		return err
	}
	if info.Subject != subject {
		return errors.New("userinfo is about somebody else")
	}
	var more map[string]any
	if err := info.Claims(&more); err != nil {
		return err
	}
	// Whether an address is verified belongs to the address.
	if claims["email"] != nil {
		delete(more, "email_verified")
		if claims["email"] == info.Email && claims["email_verified"] == nil {
			claims["email_verified"] = info.EmailVerified
		}
	}
	for k, v := range more {
		if _, ok := claims[k]; !ok {
			claims[k] = v
		}
	}
	return nil
}

// keep stores a session and returns its access token.
func (a *oidcAuth) keep(s *oidcSession) string {
	token := randomString()
	a.mu.Lock()
	defer a.mu.Unlock()
	now := a.now()
	for h, old := range a.sessions {
		if !now.Before(old.expires) {
			delete(a.sessions, h)
		}
	}
	a.sessions[sha256.Sum256([]byte(token))] = s
	return token
}

// handleToken hands the page that comes back from the provider its access
// token: POST /auth/oidc/token. The cookie is SameSite=Strict, so no other
// site can ask for it.
func (a *oidcAuth) handleToken(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	c, err := r.Cookie(tokenCookieName)
	if err != nil || crossOrigin(r) {
		writeError(w, http.StatusUnauthorized, "authentication required")
		return
	}
	a.setCookie(w, tokenCookieName, "", oidcTokenPath, 0, http.SameSiteStrictMode)
	user, expires, ok := a.lookup(c.Value)
	if !ok {
		writeError(w, http.StatusUnauthorized, "authentication required")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"access_token": c.Value,
		"expires_in":   int(expires.Sub(a.now()).Seconds()),
		"token_type":   "Bearer",
		"user":         user.name,
	})
}

// lookup returns who a token stands for. When the provider has to confirm
// the session again, it waits for that.
func (a *oidcAuth) lookup(token string) (oidcUser, time.Time, bool) {
	h := sha256.Sum256([]byte(token))
	a.mu.Lock()
	s := a.sessions[h]
	a.mu.Unlock()
	if s == nil {
		return oidcUser{}, time.Time{}, false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	now := a.now()
	if !s.ended && now.Before(s.expires) && s.refresh != "" && !now.Before(s.next) {
		a.confirm(s, now)
	}
	if s.ended || !now.Before(s.expires) {
		a.mu.Lock()
		delete(a.sessions, h)
		a.mu.Unlock()
		return oidcUser{}, time.Time{}, false
	}
	return s.user, s.expires, true
}

// confirm asks the provider whether the session still holds, and for what;
// the caller holds s.mu.
func (a *oidcAuth) confirm(s *oidcSession, now time.Time) {
	user, err := a.renew(s)
	var refused *oauth2.RetrieveError
	switch {
	case err == nil && user.permission == adminauth.PermissionNone:
		slog.Info("oidc session ended: no permissions any more", "user", s.user.name)
		s.ended = true
	case err == nil:
		s.user, s.confirmed, s.next = user, now, now.Add(oidcRecheck)
	case errors.As(err, &refused) && refused.ErrorCode == "invalid_grant":
		slog.Info("oidc session ended by the provider", "user", s.user.name)
		s.ended = true
	case now.Sub(s.confirmed) >= oidcUnconfirmed:
		slog.Warn("oidc session ended: the provider does not confirm it", "user", s.user.name, "err", err)
		s.ended = true
	default:
		slog.Warn("oidc session not confirmed, trying again", "user", s.user.name, "err", err)
		s.next = now.Add(oidcRetry)
	}
}

// renew uses the refresh token and returns the user as the provider now
// describes them.
func (a *oidcAuth) renew(s *oidcSession) (oidcUser, error) {
	p, err := a.discover()
	if err != nil {
		return oidcUser{}, err
	}
	// Not the context of the request: a refresh token may work only once, so
	// a browser that goes away must not lose the next one.
	ctx, cancel := context.WithTimeout(a.clientContext(), oidcRecheckTimeout)
	defer cancel()
	token, err := a.oauthConfig(p).TokenSource(ctx, &oauth2.Token{RefreshToken: s.refresh}).Token()
	if err != nil {
		return oidcUser{}, err
	}
	s.refresh = token.RefreshToken
	raw, idToken, claims, err := a.idToken(ctx, p, token)
	if err != nil {
		return oidcUser{}, err
	}
	if idToken != nil {
		if idToken.Subject != s.user.subject {
			return oidcUser{}, errors.New("the refreshed id token is about somebody else")
		}
		s.idToken = raw
	}
	if err := a.addUserInfo(ctx, p, token, s.user.subject, claims); err != nil {
		return oidcUser{}, fmt.Errorf("userinfo: %w", err)
	}
	if len(claims) == 0 {
		return s.user, nil // the provider confirms, but says nothing new
	}
	return a.cfg.user(s.user.subject, claims), nil
}

// end ends the session of token and returns where the browser has to go to
// sign out at the provider, too (RP-initiated logout); empty if nowhere.
func (a *oidcAuth) end(token string) string {
	h := sha256.Sum256([]byte(token))
	a.mu.Lock()
	s := a.sessions[h]
	delete(a.sessions, h)
	a.mu.Unlock()
	if s == nil {
		return ""
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.ended = true
	if a.cfg.Logout != oidcLogoutProvider {
		return ""
	}
	p, err := a.discover()
	if err != nil {
		return ""
	}
	var meta struct {
		EndSession string `json:"end_session_endpoint"`
	}
	if err := p.Claims(&meta); err != nil || meta.EndSession == "" {
		return ""
	}
	u, err := url.Parse(meta.EndSession)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") {
		return ""
	}
	q := u.Query()
	q.Set("id_token_hint", s.idToken)
	q.Set("client_id", a.cfg.ClientID)
	q.Set("post_logout_redirect_uri", a.root)
	u.RawQuery = q.Encode()
	return u.String()
}

// safeNext keeps the way back on this server: a local absolute path, never
// "//host" or "/\host", which browsers treat as another site. The fragment
// tells the page to fetch its token.
func safeNext(next string) string {
	u, err := url.Parse(next)
	if err != nil || u.Host != "" || u.Scheme != "" || !strings.HasPrefix(next, "/") || strings.HasPrefix(next, "//") ||
		strings.Contains(next, `\`) || strings.HasPrefix(next, "/auth/") {
		u = &url.URL{Path: "/"}
	}
	u.Fragment, u.RawFragment = oidcSignedIn, ""
	return u.String()
}

// randomString is 32 random bytes, base64url encoded.
func randomString() string {
	b := make([]byte, 32)
	_, _ = rand.Read(b) // never fails; the program would crash
	return base64.RawURLEncoding.EncodeToString(b)
}

// signCookie encodes v as base64url(JSON) + "." + base64url(HMAC-SHA256).
func signCookie(key []byte, v any) (string, error) {
	payload, err := json.Marshal(v)
	if err != nil {
		return "", err
	}
	body := base64.RawURLEncoding.EncodeToString(payload)
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte(body))
	return body + "." + base64.RawURLEncoding.EncodeToString(mac.Sum(nil)), nil
}

// verifyCookie checks the signature of a signCookie value and decodes it.
func verifyCookie(key []byte, value string, v any) bool {
	body, sig, ok := strings.Cut(value, ".")
	if !ok {
		return false
	}
	got, err := base64.RawURLEncoding.DecodeString(sig)
	if err != nil {
		return false
	}
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte(body))
	if !hmac.Equal(got, mac.Sum(nil)) {
		return false
	}
	payload, err := base64.RawURLEncoding.DecodeString(body)
	if err != nil {
		return false
	}
	return json.Unmarshal(payload, v) == nil
}

// authErrorPage is the small HTML page a failed sign-in ends on. The message
// is one of the fixed texts above; details only go to the log.
func authErrorPage(w http.ResponseWriter, status int, message string) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	fmt.Fprintf(w, `<!doctype html>
<html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1"><title>Go-RED sign-in</title>
<style>body{font-family:system-ui,sans-serif;max-width:32rem;margin:15vh auto;padding:0 1rem;line-height:1.5}a{color:inherit}</style></head>
<body><h1>Sign-in failed</h1><p>%s</p><p><a href="%s">Try again</a> &middot; <a href="/">Back to the editor</a></p></body></html>
`, html.EscapeString(message), oidcLoginPath)
}
