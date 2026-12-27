// Package httpauth provides the "http-auth" config node: an access profile
// for endpoints ("http in", "websocket-listener"). It knows who may call
// (password, API key, token, signature, client certificate), from which
// addresses, and how often. The checks run in internal/nodes/httpserver
// before a request reaches the flow.
package httpauth

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"errors"
	"fmt"
	"net/http"
	"net/netip"
	"slices"
	"strings"

	"github.com/GrimbiXcode/Go-RED/internal/nodes/base"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/httpserver"
)

// The methods a profile can use.
const (
	MethodNone   = "none"
	MethodBasic  = "basic"
	MethodAPIKey = "apikey"
	MethodBearer = "bearer"
	MethodJWT    = "jwt"    // keys from a login service
	MethodJWTKey = "jwtkey" // one key kept here
	MethodHMAC   = "hmac"
	MethodCert   = "cert"
)

// minKeyLength is the shortest API key or secret for signatures; secrets for
// tokens need twice as much. They
// must resist guessing: nothing slows an attacker down but the network.
const minKeyLength = 16

// Wrong passwords per client and user: ten at once, then one in ten
// seconds. Everything else is too long to guess.
const (
	failureBurst = 10
	failureRate  = 0.1
)

// caller is one line of the users or keys.
type caller struct {
	name   string
	secret [sha256.Size]byte
}

// Node holds a profile. Everything but the limiters and the key cache is
// fixed after SetConfig.
type Node struct {
	method    string
	header    string // API key
	callers   []caller
	roles     map[string][]string
	names     []string // certificates; empty: every one of the CA
	addresses []netip.Prefix
	limit     *httpserver.Limiter
	refused   *httpserver.Limiter // wrong credentials per client, with a rate limit
	failures  *httpserver.Limiter // wrong passwords per client and user

	tokens    *tokenChecker
	signature *signatureChecker
}

// Method implements httpserver.Profile.
func (n *Node) Method() string { return n.method }

// Anonymous implements httpserver.Profile.
func (n *Node) Anonymous() bool { return n.method == MethodNone }

// CheckListener implements httpserver.Profile.
func (n *Node) CheckListener(l *httpserver.Listener) error {
	if n.method == MethodCert && (l.TLS == nil || l.TLS.ClientCerts == httpserver.ClientCertsOff) {
		return errors.New("the access profile asks for a client certificate, but the listener does not: choose an http-listener with TLS and client certificates")
	}
	return nil
}

// AllowsAddress implements httpserver.Profile.
func (n *Node) AllowsAddress(addr netip.Addr) bool {
	return len(n.addresses) == 0 || slices.ContainsFunc(n.addresses, func(p netip.Prefix) bool { return p.Contains(addr) })
}

// Allow implements httpserver.Profile.
func (n *Node) Allow(key string) bool { return n.limit.Allow(key) }

// Failed implements httpserver.Profile.
func (n *Node) Failed(client string) { n.refused.Allow(client) }

// Blocked implements httpserver.Profile.
func (n *Node) Blocked(client string) bool { return !n.refused.Has(client) }

// BrowserCredentials implements httpserver.Profile.
func (n *Node) BrowserCredentials() bool {
	return n.method == MethodBasic || n.method == MethodCert
}

// Challenge implements httpserver.Profile.
func (n *Node) Challenge() string {
	switch n.method {
	case MethodBasic:
		return `Basic realm="Go-RED", charset="UTF-8"`
	case MethodBearer, MethodJWT, MethodJWTKey:
		return "Bearer"
	}
	return ""
}

// SecretHeaders implements httpserver.Profile.
func (n *Node) SecretHeaders() []string {
	if n.method == MethodAPIKey {
		return []string{n.header}
	}
	return nil // Authorization never reaches a flow
}

// Authenticate implements httpserver.Profile.
func (n *Node) Authenticate(ctx context.Context, r *httpserver.Request) (*httpserver.Identity, error) {
	switch n.method {
	case MethodBasic:
		return n.password(r)
	case MethodAPIKey:
		return n.key(r.Header.Get(n.header))
	case MethodBearer:
		return n.key(bearer(r.Request))
	case MethodJWT, MethodJWTKey:
		token := bearer(r.Request)
		if token == "" {
			return nil, httpserver.NoCredentials("no token")
		}
		id, err := n.tokens.check(ctx, token)
		if err != nil {
			return nil, err
		}
		id.Method = n.method
		return id, nil
	case MethodHMAC:
		// Nobody gets a large body read without a signature.
		signed, err := n.signature.begin(r.Request)
		if err != nil {
			return nil, err
		}
		body, err := r.Body()
		if err != nil {
			return nil, err
		}
		if err := signed.check(body); err != nil {
			return nil, httpserver.Denied(err.Error())
		}
		return &httpserver.Identity{Method: n.method}, nil
	case MethodCert:
		return n.certificate(r.Request)
	}
	return nil, httpserver.Denied("unknown method")
}

// Recheck implements httpserver.Profile. Only a token can lose its worth
// while the profile stays as it is, when the login service takes its key
// back; Identity.Expires covers the rest.
func (n *Node) Recheck(ctx context.Context, r *httpserver.Request) error {
	if n.method != MethodJWT {
		return nil
	}
	_, err := n.Authenticate(ctx, r)
	return err
}

func bearer(r *http.Request) string {
	scheme, token, _ := strings.Cut(r.Header.Get("Authorization"), " ")
	if !strings.EqualFold(scheme, "Bearer") {
		return ""
	}
	return strings.TrimSpace(token)
}

func (n *Node) password(r *httpserver.Request) (*httpserver.Identity, error) {
	name, password, ok := r.BasicAuth()
	if !ok {
		return nil, httpserver.NoCredentials("no user name and password")
	}
	guesser := httpserver.ClientKey(r.Client) + " " + name
	if !n.failures.Has(guesser) {
		return nil, &httpserver.Refusal{Status: http.StatusTooManyRequests, Reason: httpserver.ReasonRate, Detail: fmt.Sprintf("too many wrong passwords for %q", name)}
	}
	// Every caller is compared, so the time does not tell which names exist.
	given, found := sha256.Sum256([]byte(password)), false
	for _, c := range n.callers {
		if hmac.Equal(given[:], c.secret[:]) && c.name == name {
			found = true
		}
	}
	if !found {
		n.failures.Allow(guesser)
		return nil, httpserver.Denied(fmt.Sprintf("wrong password or unknown user %q", name))
	}
	return n.identity(name), nil
}

func (n *Node) key(given string) (*httpserver.Identity, error) {
	if given == "" {
		return nil, httpserver.NoCredentials("no key")
	}
	sum, name, found := sha256.Sum256([]byte(given)), "", false
	for _, c := range n.callers {
		if hmac.Equal(sum[:], c.secret[:]) {
			name, found = c.name, true
		}
	}
	if !found {
		return nil, httpserver.Denied("unknown key")
	}
	return n.identity(name), nil
}

func (n *Node) identity(name string) *httpserver.Identity {
	return &httpserver.Identity{Method: n.method, Subject: name, Scopes: n.roles[name]}
}

func (n *Node) certificate(r *http.Request) (*httpserver.Identity, error) {
	if r.TLS == nil || len(r.TLS.VerifiedChains) == 0 || len(r.TLS.PeerCertificates) == 0 {
		return nil, httpserver.NoCredentials("no client certificate")
	}
	cert := r.TLS.PeerCertificates[0]
	var names []string
	if cert.Subject.CommonName != "" {
		names = append(names, cert.Subject.CommonName)
	}
	names = append(names, cert.DNSNames...)
	for _, u := range cert.URIs {
		names = append(names, u.String())
	}
	if len(names) == 0 {
		return nil, httpserver.Denied("the client certificate has no name")
	}
	subject := names[0]
	if len(n.names) > 0 {
		i := slices.IndexFunc(names, func(name string) bool { return slices.Contains(n.names, name) })
		if i < 0 {
			return nil, &httpserver.Refusal{Status: http.StatusForbidden, Reason: httpserver.ReasonRole, Detail: fmt.Sprintf("certificate %q is not on the list", subject)}
		}
		subject = names[i]
	}
	id := n.identity(subject)
	id.Expires = cert.NotAfter
	all := make([]interface{}, len(names))
	for i, name := range names {
		all[i] = name
	}
	id.Claims = map[string]any{
		"names":       all,
		"issuer":      cert.Issuer.String(),
		"serial":      cert.SerialNumber.Text(16),
		"fingerprint": fmt.Sprintf("%x", sha256.Sum256(cert.Raw)),
		"notAfter":    cert.NotAfter.UTC().Format("2006-01-02T15:04:05Z"),
	}
	return id, nil
}

type settings struct {
	Method        string   `json:"method"`
	Users         string   `json:"users"`
	Keys          string   `json:"keys"`
	Header        string   `json:"header"`
	Issuer        string   `json:"issuer"`
	JWKSURL       string   `json:"jwksUrl"`
	Audience      string   `json:"audience"`
	JWTKey        string   `json:"jwtKey"`
	Secret        string   `json:"secret"`
	SigHeader     string   `json:"signatureHeader"`
	Signed        string   `json:"signedContent"`
	Algorithm     string   `json:"algorithm"`
	TimeHeader    string   `json:"timestampHeader"`
	ToleranceSec  float64  `json:"tolerance"`
	Names         []string `json:"names"`
	Addresses     []string `json:"addresses"`
	RatePerSecond float64  `json:"rateLimit"`
	Roles         []struct {
		Name  string `json:"name"`
		Roles string `json:"roles"`
	} `json:"roles"`
}

// SetConfig implements registry.Node. Errors never contain a secret.
func (n *Node) SetConfig(config map[string]interface{}) error {
	var c settings
	if err := base.Decode(config, &c); err != nil {
		return fmt.Errorf("http-auth: %w", err)
	}
	if err := n.configure(c); err != nil {
		return fmt.Errorf("http-auth: %w", err)
	}
	return nil
}

func (n *Node) configure(c settings) error {
	*n = Node{method: c.Method, roles: map[string][]string{}, names: base.TrimmedList(c.Names)}
	var err error
	if n.addresses, err = base.Prefixes(c.Addresses); err != nil {
		return fmt.Errorf("allowed address: %w", err)
	}
	if c.RatePerSecond < 0 {
		return errors.New("the rate limit must not be negative")
	}
	if c.RatePerSecond > 0 {
		n.limit = httpserver.NewLimiter(c.RatePerSecond, c.RatePerSecond)
		n.refused = httpserver.NewLimiter(c.RatePerSecond, max(c.RatePerSecond, failureBurst))
	}
	for _, r := range c.Roles {
		if name := strings.TrimSpace(r.Name); name != "" {
			n.roles[name] = append(n.roles[name], strings.FieldsFunc(r.Roles, func(r rune) bool { return r == ',' || r == ' ' })...)
		}
	}

	switch c.Method {
	case MethodNone, MethodCert:
	case MethodBasic:
		n.failures = httpserver.NewLimiter(failureRate, failureBurst)
		n.callers, err = parseCallers(c.Users, "user", 1)
	case MethodAPIKey:
		n.header = strings.TrimSpace(c.Header)
		if n.header == "" {
			n.header = "X-API-Key"
		}
		n.callers, err = parseCallers(c.Keys, "key", minKeyLength)
	case MethodBearer:
		n.callers, err = parseCallers(c.Keys, "key", minKeyLength)
	case MethodJWT:
		n.tokens, err = newServiceTokens(strings.TrimSpace(c.Issuer), strings.TrimSpace(c.JWKSURL), strings.TrimSpace(c.Audience))
	case MethodJWTKey:
		n.tokens, err = newKeyTokens(c.JWTKey, strings.TrimSpace(c.Issuer), strings.TrimSpace(c.Audience))
	case MethodHMAC:
		n.signature, err = newSignatureChecker(c)
	default:
		return fmt.Errorf("unknown method %q", c.Method)
	}
	return err
}

// parseCallers reads lines of "name:secret". The errors name the line, not
// what it says.
func parseCallers(text, what string, minLength int) ([]caller, error) {
	var out []caller
	secrets := map[[sha256.Size]byte]bool{}
	for i, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		name, secret, ok := strings.Cut(line, ":")
		name, secret = strings.TrimSpace(name), strings.TrimSpace(secret)
		switch {
		case !ok || name == "":
			return nil, fmt.Errorf("line %d of the %ss must look like name:secret", i+1, what)
		case len(secret) < minLength:
			return nil, fmt.Errorf("line %d of the %ss: the secret needs at least %d characters", i+1, what, minLength)
		}
		sum := sha256.Sum256([]byte(secret))
		if what == "key" && secrets[sum] {
			return nil, fmt.Errorf("line %d of the keys repeats another key", i+1)
		}
		secrets[sum] = true
		out = append(out, caller{name: name, secret: sum})
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("no %ss are set", what)
	}
	return out, nil
}

// KeyHeader is the header with the key or the signature.
func (n *Node) KeyHeader() string {
	if n.method == MethodHMAC {
		return n.signature.header
	}
	return n.header
}
