package main

import (
	"context"
	"crypto/subtle"
	"errors"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/GrimbiXcode/Go-RED/internal/adminauth"
	"github.com/GrimbiXcode/Go-RED/internal/audit"
	"github.com/GrimbiXcode/Go-RED/internal/fleet"
)

// The security baseline (docs/NEXT_LEVEL_PLAN.md, Phase 6):
//
//   - an optional bearer token guards /api/*, /ws and /metrics;
//   - browser requests from another origin are rejected unless the origin
//     is allowed, and allowed origins get CORS headers;
//   - import and deploy are rate limited per client address.

// tokenPattern is what an auth token may look like: long enough to be
// worth having, and only characters that are valid in an HTTP header, a
// WebSocket subprotocol and a URL, so the same token works on every path.
var tokenPattern = regexp.MustCompile(`^[A-Za-z0-9._~-]{16,}$`)

// validateToken reports whether token is usable (empty means no auth).
func validateToken(token string) error {
	if token == "" {
		return nil
	}
	if !tokenPattern.MatchString(token) {
		return errors.New("auth token must be at least 16 characters, using only A-Z a-z 0-9 . _ ~ -")
	}
	return nil
}

const (
	// websocketSubprotocol is the subprotocol the editor offers; the server
	// selects it so browsers accept the handshake.
	websocketSubprotocol = "gored"
	// tokenSubprotocolPrefix carries the bearer token in the WebSocket
	// handshake, where browsers cannot set an Authorization header.
	tokenSubprotocolPrefix = "gored.token."
)

// tokenFromRequest extracts the presented token: the Authorization bearer
// header, or for a WebSocket handshake a "gored.token.<token>"
// subprotocol or the access_token query parameter.
func tokenFromRequest(r *http.Request) string {
	if auth := r.Header.Get("Authorization"); auth != "" {
		scheme, rest, ok := strings.Cut(auth, " ")
		if ok && strings.EqualFold(scheme, "Bearer") {
			return strings.TrimSpace(rest)
		}
		return ""
	}
	if r.URL.Path != "/ws" && !isLivePath(r.URL.Path) {
		return ""
	}
	for _, proto := range strings.Split(r.Header.Get("Sec-WebSocket-Protocol"), ",") {
		if proto = strings.TrimSpace(proto); strings.HasPrefix(proto, tokenSubprotocolPrefix) {
			return strings.TrimPrefix(proto, tokenSubprotocolPrefix)
		}
	}
	return r.URL.Query().Get("access_token")
}

// isPublicPath lists the endpoints anyone may call: health, ready, active and version
// for probes, the endpoints to log in or pair a device, and those for servers
// of the fleet.
func isPublicPath(p string) bool {
	switch p {
	case "/api/health", "/api/ready", "/api/active", "/api/version", "/auth/login", "/auth/setup", "/auth/token", "/auth/revoke", "/auth/device", "/auth/device/token",
		oidcLoginPath, oidcCallbackPath, oidcTokenPath,
		fleet.JoinPath, fleet.ConnectPath, fleet.ContentPath: // with a code or the secret of a server
		return true
	}
	return false
}

// isProtectedPath says which paths the token guards. Health and version
// stay public for probes, and the editor itself is static content.
func isProtectedPath(p string) bool {
	switch {
	case isPublicPath(p):
		return false
	case strings.HasPrefix(p, "/api/"), p == "/ws", p == "/metrics", isAdminAPIPath(p):
		return true
	}
	return false
}

// isProtectedRequest is isProtectedPath for a request: a browser loading
// the editor at /flow/:id (also an admin API path) gets the page, which is
// static content.
func isProtectedRequest(r *http.Request) bool {
	if strings.HasPrefix(r.URL.Path, "/flow/") && wantsEditorPage(r) {
		return false
	}
	return isProtectedPath(r.URL.Path)
}

// identity is who a request comes from and what it may do.
type identity struct {
	// Username is the logged-in user or, with Device set, the name of the
	// device; empty for the static token and for requests without a login.
	Username string
	// Device is the ID of a paired device.
	Device string
	// Anonymous says that the request has no login.
	Anonymous  bool
	Permission adminauth.Permission
}

type identityKey struct{}

// identityOf returns the identity the middleware attached to r.
func identityOf(r *http.Request) (identity, bool) {
	id, ok := r.Context().Value(identityKey{}).(identity)
	return id, ok
}

// authenticator guards the protected paths. A request is let through with
// the static token (-auth-token, full permission), with the token of a
// user session (adminAuth, or signed in through its OIDC provider), with the
// token of a paired device or, without
// any token, with the anonymous permission (adminAuth default). What the
// permission does not allow (allowed) is 403.
type authenticator struct {
	static []byte
	// users is empty until the first one is created (setup).
	users     atomic.Pointer[adminauth.Users]
	setup     *setup // nil unless the server started without protection
	sessions  *adminauth.Sessions
	oidc      *oidcAuth
	devices   *adminauth.Devices
	anonymous adminauth.Permission
	// usersFile is where changed users are written, under usersMu; empty if
	// they come from the configuration.
	usersFile string
	usersMu   sync.Mutex
	audit     *audit.Log // nil: no log
	// refusals limits the entries about what was refused.
	refusals *rateLimiter
}

// newAuthenticator returns nil when neither a token nor users are set and
// none can be created.
func newAuthenticator(opts routerOptions) *authenticator {
	if opts.AuthToken == "" && opts.Users == nil && opts.Setup == nil {
		return nil
	}
	a := &authenticator{setup: opts.Setup, sessions: opts.Sessions, oidc: opts.OIDC, devices: opts.Devices, anonymous: opts.AnonymousPermission, usersFile: opts.UsersFile,
		audit: opts.Audit, refusals: newRateLimiter(refusedPerMinute)}
	a.users.Store(opts.Users)
	if opts.AuthToken != "" {
		a.static = []byte(opts.AuthToken)
	}
	if (opts.Users != nil || opts.Setup != nil) && a.sessions == nil {
		a.sessions, _ = adminauth.OpenSessions("", 0)
	}
	if a.oidc != nil {
		a.oidc.loggedIn = a.loggedIn
	}
	if a.devices == nil {
		a.devices, _ = adminauth.OpenDevices("")
	}
	return a
}

// identify works out who r comes from; ok is false for a token that is
// not valid, or no token where a login is needed.
func (a *authenticator) identify(r *http.Request) (identity, bool) {
	token := tokenFromRequest(r)
	if token == "" {
		if a.anonymous != adminauth.PermissionNone {
			return identity{Permission: a.anonymous, Anonymous: true}, true
		}
		return identity{}, false
	}
	if a.static != nil && subtle.ConstantTimeCompare([]byte(token), a.static) == 1 {
		return identity{Permission: adminauth.PermissionAll}, true
	}
	if a.sessions != nil {
		if sess, ok := a.sessions.Lookup(token); ok {
			return identity{Username: sess.Username, Permission: sess.Permission}, true
		}
	}
	if a.oidc != nil {
		if user, _, ok := a.oidc.lookup(token); ok {
			return identity{Username: user.name, Permission: user.permission}, true
		}
	}
	if d, ok := a.devices.Lookup(token); ok {
		return identity{Username: d.Name, Device: d.ID, Permission: d.Permission}, true
	}
	return identity{}, false
}

// mayRead reports whether a request to a public path may also see what
// belongs to the flows: with a login that can read them, or on a server
// without protection.
func (a *authenticator) mayRead(r *http.Request) bool {
	if a == nil {
		return true
	}
	if !a.guarded() {
		return isLocalRequest(r)
	}
	id, ok := a.identify(r)
	return ok && id.Permission.CanRead()
}

// readOnlyMethod reports whether a request with this method changes nothing.
func readOnlyMethod(method string) bool {
	return method == http.MethodGet || method == http.MethodHead || method == http.MethodOptions
}

// allowed reports whether p allows r. Rights for single dashboards open only
// what is listed here, so a new endpoint is closed to them until somebody
// decides otherwise. What rights to develop and to deploy open depends on the
// route (rules in rights.go).
func allowed(p adminauth.Permission, r *http.Request) bool {
	reading := readOnlyMethod(r.Method)
	if r.URL.Path == "/api/audit" || r.URL.Path == "/api/audit/export" || r.URL.Path == "/api/users" && reading {
		return reading && p.CanWrite() // names people
	}
	if p.CanWrite() || reading && p.CanRead() {
		return true
	}
	if !p.Develop().None() || !p.Deploy().None() {
		return true // the route decides (rights.go)
	}
	if r.URL.Path == "/api/me/password" {
		return r.Method == http.MethodPost
	}
	// IDs of dashboards need no escaping; without this check the path here
	// and the one the router matches could differ.
	if r.URL.RawPath != "" {
		return false
	}
	switch r.URL.Path {
	case "/api/me", "/api/dashboards": // lists only what p may see
		return reading
	}
	rest, ok := strings.CutPrefix(r.URL.Path, "/api/dashboards/")
	if !ok {
		return false
	}
	id, part, _ := strings.Cut(rest, "/")
	switch part {
	case "":
		return reading && rest == id && p.CanView(id)
	case "live", "history", "image":
		return reading && p.CanView(id)
	case "answers":
		return r.Method == http.MethodPost && p.CanOperate(id)
	case "commands":
		return reading && p.CanView(id) || r.Method == http.MethodPost && p.CanOperate(id)
	}
	return false
}

// middleware answers protected requests without a valid login with 401,
// and what the login does not allow with 403.
func (a *authenticator) middleware(next http.Handler) http.Handler {
	if a == nil {
		return next
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !a.guarded() || !isProtectedRequest(r) {
			next.ServeHTTP(w, r)
			return
		}
		id, ok := a.identify(r)
		if !ok {
			w.Header().Set("WWW-Authenticate", `Bearer realm="go-red"`)
			writeError(w, http.StatusUnauthorized, "authentication required")
			return
		}
		if !allowed(id.Permission, r) {
			if id.Anonymous && !id.Permission.CanRead() {
				// Somebody who logs in may be allowed to.
				w.Header().Set("WWW-Authenticate", `Bearer realm="go-red"`)
				writeError(w, http.StatusUnauthorized, "authentication required")
				return
			}
			a.refused(r, id)
			writeError(w, http.StatusForbidden, "permission denied")
			return
		}
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), identityKey{}, id)))
	})
}

// originAllowed reports whether a request may be served for the browser
// origin it came from: requests without an Origin header (non-browser
// clients, same-origin GETs), the server's own origin, and every entry of
// allowed ("*" allows all).
func originAllowed(r *http.Request, allowed []string) bool {
	origin := r.Header.Get("Origin")
	if origin == "" {
		return true
	}
	u, err := url.Parse(origin)
	if err != nil || u.Host == "" {
		return false
	}
	if strings.EqualFold(u.Host, r.Host) {
		return true
	}
	for _, a := range allowed {
		if a == "*" || strings.EqualFold(strings.TrimRight(a, "/"), origin) {
			return true
		}
	}
	return false
}

// crossOrigin reports whether r carries an Origin that is not the server's.
func crossOrigin(r *http.Request) bool {
	origin := r.Header.Get("Origin")
	if origin == "" {
		return false
	}
	u, err := url.Parse(origin)
	return err != nil || !strings.EqualFold(u.Host, r.Host)
}

// corsMiddleware is the browser origin policy for the API: a cross-origin
// request from an origin that is not allowed is refused (403, so a page on
// another site cannot deploy or import anything with a simple request), an
// allowed one gets CORS headers and its preflight answered.
func corsMiddleware(allowed []string, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		public := isPublicPath(r.URL.Path)
		if !crossOrigin(r) || (!isProtectedRequest(r) && !public) {
			// Same-origin requests and the editor's own static files need
			// no policy; the API (public endpoints included) does.
			next.ServeHTTP(w, r)
			return
		}
		if !originAllowed(r, allowed) {
			writeError(w, http.StatusForbidden, "origin not allowed")
			return
		}
		h := w.Header()
		h.Set("Access-Control-Allow-Origin", r.Header.Get("Origin"))
		h.Add("Vary", "Origin")
		h.Set("Access-Control-Allow-Methods", "GET, POST, PUT, DELETE, OPTIONS")
		h.Set("Access-Control-Allow-Headers", "Authorization, Content-Type, Node-RED-API-Version, Node-RED-Deployment-Type")
		h.Set("Access-Control-Max-Age", "600")
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// rateLimiter is a token bucket per client address.
type rateLimiter struct {
	mu      sync.Mutex
	rate    float64 // tokens per second
	burst   float64
	buckets map[string]*bucket
	now     func() time.Time
}

type bucket struct {
	tokens float64
	last   time.Time
}

// newRateLimiter allows perMinute requests per client in steady state and a
// burst of a quarter of that (at least 3). nil means unlimited.
func newRateLimiter(perMinute int) *rateLimiter {
	if perMinute <= 0 {
		return nil
	}
	burst := perMinute / 4
	if burst < 3 {
		burst = 3
	}
	return &rateLimiter{rate: float64(perMinute) / 60, burst: float64(burst), buckets: make(map[string]*bucket), now: time.Now}
}

// allow takes one token for key and reports whether one was available.
func (l *rateLimiter) allow(key string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	b, ok := l.buckets[key]
	if !ok {
		if len(l.buckets) >= 10000 {
			l.pruneLocked(now)
		}
		b = &bucket{tokens: l.burst, last: now}
		l.buckets[key] = b
	}
	b.tokens += now.Sub(b.last).Seconds() * l.rate
	if b.tokens > l.burst {
		b.tokens = l.burst
	}
	b.last = now
	if b.tokens < 1 {
		return false
	}
	b.tokens--
	return true
}

// pruneLocked forgets clients that have been quiet for ten minutes.
func (l *rateLimiter) pruneLocked(now time.Time) {
	for key, b := range l.buckets {
		if now.Sub(b.last) > 10*time.Minute {
			delete(l.buckets, key)
		}
	}
}

// limit wraps a handler so each client address gets at most the configured
// rate; over the limit the request is answered with 429.
func (l *rateLimiter) limit(next http.HandlerFunc) http.HandlerFunc {
	if l == nil {
		return next
	}
	return func(w http.ResponseWriter, r *http.Request) {
		if !l.allow(clientKey(r)) {
			w.Header().Set("Retry-After", "1")
			writeError(w, http.StatusTooManyRequests, "too many requests, try again in a moment")
			return
		}
		next(w, r)
	}
}

// clientKey identifies the client of a request by its address.
func clientKey(r *http.Request) string {
	if host, _, err := net.SplitHostPort(r.RemoteAddr); err == nil {
		return host
	}
	return r.RemoteAddr
}
