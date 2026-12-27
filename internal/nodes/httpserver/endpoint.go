package httpserver

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

// Identity is who made a request, msg.auth of "http in".
type Identity struct {
	Method  string // of the access profile: "basic", "jwt", ...
	Subject string // user, key name, certificate name; may be empty
	Scopes  []string
	Claims  map[string]any
	// Expires is when the credentials end; zero if they do not.
	Expires time.Time
}

// Msg is the identity as the flow gets it, msg.auth. claims is there for
// tokens and certificates only.
func (id *Identity) Msg() map[string]interface{} {
	scopes := make([]interface{}, len(id.Scopes))
	for i, s := range id.Scopes {
		scopes[i] = s
	}
	out := map[string]interface{}{"method": id.Method, "subject": id.Subject, "scopes": scopes}
	if id.Claims != nil {
		out["claims"] = registry.CloneValue(id.Claims)
	}
	return out
}

// Request is a request on its way through the checks to the endpoint.
type Request struct {
	*http.Request
	Params   map[string]string
	Client   netip.Addr
	Identity *Identity // nil for an endpoint that is open to everyone

	m    *Mounted
	w    http.ResponseWriter
	body []byte
	read bool
}

// Refusal is an error of a Profile with the answer the client gets.
type Refusal struct {
	Status int
	Reason Reason
	// Detail is for the log only.
	Detail string
	// Missing says that the request came without credentials. That is how
	// browsers begin, not an attempt to guess some.
	Missing bool
}

func (r *Refusal) Error() string { return r.Detail }

// NoCredentials refuses a request that brings none.
func NoCredentials(detail string) *Refusal {
	r := Denied(detail)
	r.Missing = true
	return r
}

// Denied refuses a request for wrong credentials.
func Denied(detail string) *Refusal {
	return &Refusal{Status: http.StatusUnauthorized, Reason: ReasonCredentials, Detail: detail}
}

// Profile decides who may call an endpoint; "http-auth" implements it.
type Profile interface {
	// Method names the way of authentication.
	Method() string
	// Anonymous reports that the profile asks for no credentials, so the
	// policy must allow the endpoint's path.
	Anonymous() bool
	// CheckListener reports why the profile cannot work on l.
	CheckListener(l *Listener) error
	// AllowsAddress reports whether the client's address is allowed.
	AllowsAddress(netip.Addr) bool
	// Authenticate finds out who made the request. A *Refusal says what to
	// answer, any other error reads as Denied.
	Authenticate(ctx context.Context, r *Request) (*Identity, error)
	// Recheck looks again at the credentials of a request that Authenticate
	// accepted and whose connection is still open. What cannot change
	// without a deploy needs no look.
	Recheck(ctx context.Context, r *Request) error
	// Allow counts the request against the profile's rate limit.
	Allow(key string) bool
	// Failed counts wrong credentials of a client against the rate limit,
	// Blocked reports whether it sent too many of them.
	Failed(client string)
	Blocked(client string) bool
	// BrowserCredentials reports that browsers send the credentials by
	// themselves, also for requests that pages of other sites make.
	BrowserCredentials() bool
	// Challenge is the WWW-Authenticate header of a 401, or empty.
	Challenge() string
	// SecretHeaders must not reach the flow.
	SecretHeaders() []string
}

// ListenerProvider is a config node that describes a listener.
type ListenerProvider interface {
	HTTPListener(getNode func(id string) (registry.Node, bool)) (*Listener, error)
}

// Endpoint is what a node wants to serve.
type Endpoint struct {
	FlowID, NodeID, NodeType string

	Method string
	Path   string
	// Listener and Profile come from Resolve; a nil Listener is the default
	// port.
	Listener *Listener
	Profile  Profile
	// Roles must all be among the caller's scopes.
	Roles []string
	// SubjectParam names a path parameter that must equal the caller's name.
	SubjectParam string
	// Upgrade is set for WebSockets: no body is read, and pages of other
	// sites are always refused unless the listener allows them. Browsers do
	// not apply CORS to them.
	Upgrade bool
	// Doc describes the endpoint for people and programs that use it.
	Doc Doc
	// Handler gets the requests that passed.
	Handler func(w http.ResponseWriter, r *Request)
}

// Doc is what the flow says about an endpoint. Body and Answer are JSON
// schemas.
type Doc struct {
	Hidden           bool
	Summary, Details string
	Body, Answer     string
	Upload           bool
}

// Described is an endpoint as callers see it.
type Described struct {
	Doc
	FlowID, Method, Path string
	Profile              Profile // nil: open to all
	Roles                []string
}

// Endpoints returns the endpoints on the port of l (nil: the default one)
// that can be called and are not hidden.
func Endpoints(l *Listener) ([]Described, error) {
	if l == nil {
		var err error
		if l, err = defaultListener(); err != nil {
			return nil, err
		}
	}
	serversMu.Lock()
	s := servers[l.key()]
	serversMu.Unlock()
	if s == nil {
		return nil, nil
	}
	s.routes.mu.RLock()
	defer s.routes.mu.RUnlock()
	var out []Described
	for _, m := range s.routes.list {
		if m.closed || m.ep.Upgrade || m.ep.Doc.Hidden {
			continue
		}
		d := Described{Doc: m.ep.Doc, FlowID: m.ep.FlowID, Method: m.ep.Method, Path: m.fullPath, Roles: m.ep.Roles}
		if p := m.ep.Profile; p != nil && !p.Anonymous() {
			d.Profile = p
		}
		out = append(out, d)
	}
	return out, nil
}

// Mounted is an endpoint that is being served.
type Mounted struct {
	ep       Endpoint
	path     pattern
	fullPath string
	listener *Listener
	server   *server
	maxBody  int64
	closed   bool
}

// Resolve finds the config nodes of an endpoint. A reference that leads
// nowhere is an error, never "no profile".
func Resolve(getNode func(id string) (registry.Node, bool), listenerID, authID string) (*Listener, Profile, error) {
	var l *Listener
	if listenerID != "" {
		node, _ := getNode(listenerID)
		provider, ok := node.(ListenerProvider)
		if !ok {
			return nil, nil, fmt.Errorf("the listener %q does not exist or is disabled", listenerID)
		}
		var err error
		if l, err = provider.HTTPListener(getNode); err != nil {
			return nil, nil, err
		}
	}
	if authID == "" {
		return l, nil, nil
	}
	node, _ := getNode(authID)
	profile, ok := node.(Profile)
	if !ok {
		return nil, nil, fmt.Errorf("the access profile %q does not exist or is disabled", authID)
	}
	return l, profile, nil
}

// CheckPath reports whether an endpoint can have this path.
func CheckPath(path string) error {
	if path == "" {
		return errors.New("path is required")
	}
	if !strings.HasPrefix(path, "/") {
		return errors.New("path must start with /")
	}
	_, err := parsePattern(path)
	return err
}

// Mount serves the endpoint until Unmount. If the policy does not allow it,
// it is mounted closed: every request is refused, and Closed says so.
func Mount(ep Endpoint) (*Mounted, error) {
	l, isDefault := ep.Listener, ep.Listener == nil
	if isDefault {
		var err error
		if l, err = defaultListener(); err != nil {
			return nil, err
		}
	}
	m := &Mounted{ep: ep, listener: l, maxBody: policy().maxBody(l.MaxBodyBytes)}
	m.fullPath = strings.TrimSuffix(l.BasePath, "/") + ep.Path
	var err error
	if m.path, err = parsePattern(m.fullPath); err != nil {
		return nil, err
	}
	anonymous := ep.Profile == nil || ep.Profile.Anonymous()
	if ep.Profile != nil {
		if err := ep.Profile.CheckListener(l); err != nil {
			return nil, err
		}
	}
	if anonymous && (len(ep.Roles) > 0 || ep.SubjectParam != "") {
		return nil, errors.New("roles and a matching caller need an access profile that asks for credentials")
	}
	if ep.SubjectParam != "" && !m.path.hasParameter(ep.SubjectParam) {
		return nil, fmt.Errorf("the path has no parameter :%s", ep.SubjectParam)
	}
	m.closed = anonymous && !policy().allowsAnonymous(m.path)

	if m.server, err = acquire(l, isDefault); err != nil {
		return nil, err
	}
	if err := m.server.routes.add(m); err != nil {
		m.server.release()
		return nil, err
	}
	return m, nil
}

// Unmount ends the endpoint.
func (m *Mounted) Unmount() {
	m.server.routes.remove(m)
	m.server.release()
}

// Closed reports that the policy keeps the endpoint shut.
func (m *Mounted) Closed() bool { return m.closed }

// ClosedText explains Closed to whoever edits the flow.
func (m *Mounted) ClosedText() string {
	return fmt.Sprintf("%s is closed: choose an access profile (http-auth), or have it allowed in the server's httpNodes.allowAnonymous", m.fullPath)
}

// String describes the endpoint for its node's status.
func (m *Mounted) String() string {
	access := "open"
	if p := m.ep.Profile; p != nil && !p.Anonymous() {
		access = p.Method()
	}
	return fmt.Sprintf("%s %s on %s, %s", m.ep.Method, m.fullPath, m.server.addr, access)
}

// serve checks the request and hands it to the endpoint.
func (m *Mounted) serve(w http.ResponseWriter, r *http.Request, params map[string]string) {
	req := &Request{Request: r, Params: params, Client: clientAddr(r, m.listener.TrustedProxies), m: m, w: w}
	m.allowOrigin(w, r)
	if refusal := m.check(req); refusal != nil {
		m.refuse(req, refusal)
		return
	}
	m.ep.Handler(w, req)
}

func (m *Mounted) check(r *Request) *Refusal {
	if m.closed {
		return &Refusal{Status: http.StatusForbidden, Reason: ReasonClosed, Detail: "no access profile"}
	}
	if !m.siteAllowed(r.Request) {
		return &Refusal{Status: http.StatusForbidden, Reason: ReasonOrigin, Detail: "a page of another website, origin " + strconv.Quote(r.Header.Get("Origin"))}
	}
	client := ClientKey(r.Client)
	key := "client " + client
	if p := m.ep.Profile; p != nil {
		if !p.AllowsAddress(r.Client) {
			return &Refusal{Status: http.StatusForbidden, Reason: ReasonAddress, Detail: "address not allowed"}
		}
		if !p.Anonymous() {
			if p.Blocked(client) {
				return &Refusal{Status: http.StatusTooManyRequests, Reason: ReasonRate, Detail: "too many wrong credentials"}
			}
			id, err := p.Authenticate(r.Context(), r)
			if err != nil {
				var refusal *Refusal
				if !errors.As(err, &refusal) {
					refusal = Denied(err.Error())
				}
				if refusal.Reason == ReasonCredentials && !refusal.Missing {
					p.Failed(client)
				}
				return refusal
			}
			r.Identity = id
			if id.Subject != "" {
				key = "subject " + id.Subject
			}
			for _, role := range m.ep.Roles {
				if !slices.Contains(id.Scopes, role) {
					return &Refusal{Status: http.StatusForbidden, Reason: ReasonRole, Detail: fmt.Sprintf("%q lacks the role %q", id.Subject, role)}
				}
			}
			if name := m.ep.SubjectParam; name != "" && (id.Subject == "" || r.Params[name] != id.Subject) {
				return &Refusal{Status: http.StatusForbidden, Reason: ReasonRole, Detail: fmt.Sprintf("%q called the path of %q", id.Subject, r.Params[name])}
			}
		}
		if !p.Allow(key) {
			return &Refusal{Status: http.StatusTooManyRequests, Reason: ReasonRate, Detail: key}
		}
	}
	if !m.ep.Upgrade {
		if _, err := r.Body(); err != nil {
			var refusal *Refusal
			errors.As(err, &refusal)
			return refusal
		}
	}
	return nil
}

// Recheck reports whether a connection that stays open may go on: nil, or
// why not. It does not count against the rate limit. A login service that
// cannot be reached just now ends nothing, but expired credentials do.
func (r *Request) Recheck(ctx context.Context) *Refusal {
	if r.Identity == nil {
		return nil
	}
	if end := r.Identity.Expires; !end.IsZero() && !time.Now().Before(end) {
		return Denied(fmt.Sprintf("the credentials of %q have expired", r.Identity.Subject))
	}
	err := r.m.ep.Profile.Recheck(ctx, r)
	if err == nil {
		return nil
	}
	var refusal *Refusal
	if !errors.As(err, &refusal) {
		refusal = Denied(err.Error())
	}
	if refusal.Reason == ReasonUnavailable {
		return nil
	}
	return refusal
}

// Body returns the whole body. The error is always a *Refusal.
func (r *Request) Body() ([]byte, error) {
	if r.read || r.Request.Body == nil || r.Request.Body == http.NoBody {
		return r.body, nil
	}
	timeout := r.m.listener.ReadTimeout
	if timeout <= 0 {
		timeout = DefaultReadTimeout
	}
	control := http.NewResponseController(r.w)
	_ = control.SetReadDeadline(time.Now().Add(timeout))
	body, err := io.ReadAll(http.MaxBytesReader(r.w, r.Request.Body, r.m.maxBody))
	if err != nil {
		refusal := &Refusal{Status: http.StatusBadRequest, Reason: ReasonBody, Detail: "body could not be read"}
		var tooLarge *http.MaxBytesError
		switch {
		case errors.As(err, &tooLarge):
			refusal.Status, refusal.Detail = http.StatusRequestEntityTooLarge, fmt.Sprintf("body over %d bytes", r.m.maxBody)
		case errors.Is(err, os.ErrDeadlineExceeded):
			refusal.Status, refusal.Detail = http.StatusRequestTimeout, "body took too long"
		}
		return nil, refusal
	}
	_ = control.SetReadDeadline(time.Time{})
	r.body, r.read = body, true
	return body, nil
}

// MaxBody is the most bytes a client may send at once: the body, or one
// message of a WebSocket.
func (r *Request) MaxBody() int64 { return r.m.maxBody }

// FlowHeaders returns the request's headers without its credentials.
func (r *Request) FlowHeaders() http.Header {
	p := r.m.ep.Profile
	if p == nil || p.Anonymous() {
		return r.Header
	}
	h := r.Header.Clone()
	h.Del("Authorization")
	h.Del("Proxy-Authorization")
	for _, name := range p.SecretHeaders() {
		h.Del(name)
	}
	return h
}

// CountRefusal records that the endpoint itself refused the body or a
// message.
func (r *Request) CountRefusal(detail string) { r.m.refused(ReasonBody, r.Client, detail) }

// CountEnd records that the endpoint ended an open connection.
func (r *Request) CountEnd(refusal *Refusal) { r.m.refused(refusal.Reason, r.Client, refusal.Detail) }

// RefuseBody answers a request whose body the endpoint does not take.
func (r *Request) RefuseBody(status int, detail string) {
	r.CountRefusal(detail)
	http.Error(r.w, http.StatusText(status)+": "+detail, status)
}

func (m *Mounted) refuse(r *Request, refusal *Refusal) {
	m.refused(refusal.Reason, r.Client, refusal.Detail)
	text := http.StatusText(refusal.Status)
	switch {
	case refusal.Status == http.StatusUnauthorized && m.ep.Profile.Challenge() != "":
		r.w.Header().Set("WWW-Authenticate", m.ep.Profile.Challenge())
	case refusal.Status == http.StatusTooManyRequests, refusal.Status == http.StatusServiceUnavailable:
		r.w.Header().Set("Retry-After", "1")
	case refusal.Reason == ReasonClosed:
		text += ": this endpoint has no access profile"
	}
	http.Error(r.w, text, refusal.Status)
}

// clientAddr is the address of the client: that of the connection, or, if
// it is a trusted proxy, the last one in X-Forwarded-For that is not. What
// stands further left is the client's own claim.
func clientAddr(r *http.Request, trusted []netip.Prefix) netip.Addr {
	conn, _ := netip.ParseAddrPort(r.RemoteAddr)
	addr := conn.Addr().Unmap().WithZone("")
	isTrusted := func(a netip.Addr) bool {
		return slices.ContainsFunc(trusted, func(p netip.Prefix) bool { return p.Contains(a) })
	}
	hops := strings.Split(strings.Join(r.Header.Values("X-Forwarded-For"), ","), ",")
	for i := len(hops) - 1; i >= 0 && isTrusted(addr); i-- {
		hop := strings.TrimSpace(hops[i])
		if host, _, err := net.SplitHostPort(hop); err == nil {
			hop = host
		}
		next, err := netip.ParseAddr(strings.Trim(hop, "[]"))
		if err != nil {
			break
		}
		addr = next.Unmap().WithZone("")
	}
	return addr
}

func (l *Listener) allowsOrigin(origin string) bool {
	return slices.Contains(l.AllowedOrigins, "*") || slices.ContainsFunc(l.AllowedOrigins, func(o string) bool { return strings.EqualFold(o, origin) })
}

// originAllowed reports whether the page that opens a WebSocket may: one of
// this host, one the listener allows, or no page at all.
func (m *Mounted) originAllowed(r *http.Request) bool {
	origin := r.Header.Get("Origin")
	if origin == "" || m.listener.allowsOrigin(origin) {
		return true
	}
	u, err := url.Parse(origin)
	return err == nil && strings.EqualFold(u.Host, r.Host)
}

// siteAllowed refuses what a page of another site makes a browser send,
// unless the listener allows that site. A page needs no permission to send
// a form or to load an image, and the browser adds passwords and client
// certificates it knows. Clients that are no browsers name no site.
func (m *Mounted) siteAllowed(r *http.Request) bool {
	if m.ep.Upgrade {
		return m.originAllowed(r)
	}
	site := r.Header.Get("Sec-Fetch-Site")
	if site == "same-origin" || site == "none" {
		return true
	}
	switch r.Method {
	case http.MethodGet, http.MethodHead, http.MethodOptions:
		// Links from elsewhere work. What a page loads by itself does not
		// if it would come with the user's credentials.
		p := m.ep.Profile
		if site == "" || r.Header.Get("Sec-Fetch-Mode") == "navigate" && r.Header.Get("Sec-Fetch-Dest") == "document" || p == nil || !p.BrowserCredentials() {
			return true
		}
		if r.Header.Get("Origin") == "" { // images and the like do not say who loads them
			return m.listener.allowsOrigin("*")
		}
	}
	return m.originAllowed(r)
}

// allowOrigin lets a page of an allowed site read the answer.
func (m *Mounted) allowOrigin(w http.ResponseWriter, r *http.Request) bool {
	if len(m.listener.AllowedOrigins) == 0 {
		return false
	}
	w.Header().Add("Vary", "Origin")
	origin := r.Header.Get("Origin")
	if origin == "" || !m.listener.allowsOrigin(origin) {
		return false
	}
	w.Header().Set("Access-Control-Allow-Origin", origin)
	return true
}

// preflight answers the browser's question whether a page may send a
// request; the request itself is checked when it comes.
func (m *Mounted) preflight(w http.ResponseWriter, r *http.Request) bool {
	if !m.allowOrigin(w, r) {
		return false
	}
	h := w.Header()
	h.Set("Access-Control-Allow-Methods", m.ep.Method)
	if asked := r.Header.Get("Access-Control-Request-Headers"); asked != "" {
		h.Set("Access-Control-Allow-Headers", asked)
	}
	h.Set("Access-Control-Max-Age", "600")
	w.WriteHeader(http.StatusNoContent)
	return true
}
