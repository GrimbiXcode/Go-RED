package httpauth

import (
	"context"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/rsa"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/go-jose/go-jose/v4"
	"github.com/go-jose/go-jose/v4/jwt"

	"github.com/GrimbiXcode/Go-RED/internal/hostguard"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/httpserver"
)

const (
	// clockLeeway is how far the clocks of the login service and this
	// server may be apart.
	clockLeeway = time.Minute
	// keysMaxAge is when keys are fetched again, keysRetry the least time
	// between two fetches: tokens with made-up key IDs must not turn into
	// requests to the login service.
	keysMaxAge   = time.Hour
	keysRetry    = 30 * time.Second
	fetchTimeout = 10 * time.Second
	maxKeysBytes = 1 << 20
)

// The algorithms are fixed by the kind of key, never by the token: a token
// signed with a public key as if it were a shared secret must fail.
var (
	secretAlgorithms = []jose.SignatureAlgorithm{jose.HS256, jose.HS384, jose.HS512}
	publicAlgorithms = []jose.SignatureAlgorithm{
		jose.RS256, jose.RS384, jose.RS512, jose.PS256, jose.PS384, jose.PS512,
		jose.ES256, jose.ES384, jose.ES512, jose.EdDSA,
	}
)

// tokenChecker checks JSON Web Tokens.
type tokenChecker struct {
	issuer, audience string
	algorithms       []jose.SignatureAlgorithm
	key              any          // for tokens signed with one key kept here
	service          *serviceKeys // otherwise
	now              func() time.Time
}

func newKeyTokens(key, issuer, audience string) (*tokenChecker, error) {
	t := &tokenChecker{issuer: issuer, audience: audience, now: time.Now}
	key = strings.TrimSpace(key)
	switch {
	case key == "":
		return nil, errors.New("the key for the tokens is not set")
	case strings.Contains(key, "-----BEGIN"):
		public, err := parsePublicKey(key)
		if err != nil {
			return nil, err
		}
		t.key, t.algorithms = public, publicAlgorithms
	case len(key) < 2*minKeyLength:
		return nil, fmt.Errorf("the shared secret for the tokens needs at least %d characters", 2*minKeyLength)
	default:
		t.key, t.algorithms = []byte(key), secretAlgorithms
	}
	return t, nil
}

func parsePublicKey(text string) (any, error) {
	block, _ := pem.Decode([]byte(text))
	if block == nil {
		return nil, errors.New("the key for the tokens is not valid PEM")
	}
	var key any
	var err error
	switch block.Type {
	case "PUBLIC KEY":
		key, err = x509.ParsePKIXPublicKey(block.Bytes)
	case "RSA PUBLIC KEY":
		key, err = x509.ParsePKCS1PublicKey(block.Bytes)
	case "CERTIFICATE":
		var cert *x509.Certificate
		if cert, err = x509.ParseCertificate(block.Bytes); err == nil {
			key = cert.PublicKey
		}
	default:
		return nil, fmt.Errorf("the key for the tokens must be a public key or a certificate, not %q", block.Type)
	}
	if err != nil {
		return nil, fmt.Errorf("the key for the tokens: %w", err)
	}
	switch key.(type) {
	case *rsa.PublicKey, *ecdsa.PublicKey, ed25519.PublicKey:
		return key, nil
	}
	return nil, fmt.Errorf("keys of type %T are not supported", key)
}

func newServiceTokens(issuer, jwksURL, audience string) (*tokenChecker, error) {
	if issuer == "" {
		return nil, errors.New("the issuer of the tokens is not set")
	}
	keys := &serviceKeys{url: jwksURL, client: &http.Client{
		Transport:     hostguard.Transport(),
		Timeout:       fetchTimeout,
		CheckRedirect: func(r *http.Request, _ []*http.Request) error { return checkKeysURL(r.URL.String()) },
	}, now: time.Now}
	if jwksURL == "" {
		keys.issuer = issuer
	}
	for _, u := range []string{keys.url, keys.issuer} {
		if u != "" {
			if err := checkKeysURL(u); err != nil {
				return nil, err
			}
		}
	}
	return &tokenChecker{issuer: issuer, audience: audience, algorithms: publicAlgorithms, service: keys, now: time.Now}, nil
}

// checkKeysURL wants https: whoever can change the keys on their way here
// can sign tokens. This host itself is the exception.
func checkKeysURL(raw string) error {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return fmt.Errorf("%q is not a web address", raw)
	}
	ip := net.ParseIP(u.Hostname())
	if u.Scheme == "https" || u.Scheme == "http" && (u.Hostname() == "localhost" || ip != nil && ip.IsLoopback()) {
		return nil
	}
	return fmt.Errorf("%s must start with https://", raw)
}

func (t *tokenChecker) check(ctx context.Context, raw string) (*httpserver.Identity, error) {
	token, err := jwt.ParseSigned(raw, t.algorithms)
	if err != nil {
		return nil, httpserver.Denied("not a token this profile accepts")
	}
	keys := []any{t.key}
	if t.service != nil {
		if keys, err = t.service.find(ctx, token.Headers[0].KeyID); err != nil {
			return nil, err
		}
	}
	var standard jwt.Claims
	claims := map[string]any{}
	verified := false
	for _, key := range keys {
		if token.Claims(key, &standard, &claims) == nil {
			verified = true
			break
		}
	}
	if !verified {
		return nil, httpserver.Denied("the token's signature is wrong or its key unknown")
	}
	if standard.Expiry == nil {
		return nil, httpserver.Denied("the token never expires")
	}
	expected := jwt.Expected{Issuer: t.issuer, Time: t.now()}
	if t.audience != "" {
		expected.AnyAudience = jwt.Audience{t.audience}
	}
	if err := standard.ValidateWithLeeway(expected, clockLeeway); err != nil {
		return nil, httpserver.Denied(err.Error())
	}
	return &httpserver.Identity{Subject: standard.Subject, Scopes: scopesOf(claims), Claims: claims,
		Expires: standard.Expiry.Time().Add(clockLeeway)}, nil
}

// scopesOf collects what the usual login services call scopes, roles and
// groups' rights: "scope" (OAuth 2), "scp" (Microsoft), "roles", and
// "realm_access.roles" (Keycloak).
func scopesOf(claims map[string]any) []string {
	var out []string
	add := func(v any) {
		switch v := v.(type) {
		case string:
			out = append(out, strings.Fields(v)...)
		case []any:
			for _, item := range v {
				if s, ok := item.(string); ok {
					out = append(out, s)
				}
			}
		}
	}
	add(claims["scope"])
	add(claims["scp"])
	add(claims["roles"])
	if realm, ok := claims["realm_access"].(map[string]any); ok {
		add(realm["roles"])
	}
	return out
}

// serviceKeys are the public keys of a login service.
type serviceKeys struct {
	issuer string // finds url by OpenID Connect discovery
	url    string
	client *http.Client
	now    func() time.Time

	mu      sync.Mutex
	keys    []jose.JSONWebKey
	fetched time.Time
	tried   time.Time
	pending chan struct{} // closed when the running fetch ends, else nil
}

var errUnavailable = &httpserver.Refusal{Status: http.StatusServiceUnavailable, Reason: httpserver.ReasonUnavailable, Detail: "the keys of the login service could not be fetched"}

// find returns the keys that may have signed a token with this key ID. Old
// keys stay in use while new ones are fetched, or if that fails. Only
// requests with an unknown key wait for the login service.
func (s *serviceKeys) find(ctx context.Context, id string) ([]any, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	found := s.withID(id)
	stale := s.now().Sub(s.fetched) > keysMaxAge
	if (stale || len(found) == 0) && s.pending == nil && s.now().Sub(s.tried) > keysRetry {
		s.tried = s.now()
		s.pending = make(chan struct{})
		go s.refresh()
	}
	if len(found) == 0 && s.pending != nil {
		pending := s.pending
		s.mu.Unlock()
		select {
		case <-pending:
		case <-ctx.Done():
		}
		s.mu.Lock()
		found = s.withID(id)
	}
	if len(found) == 0 && s.fetched.IsZero() {
		return nil, errUnavailable
	}
	return found, nil
}

func (s *serviceKeys) refresh() {
	keys, err := s.fetch(context.Background())
	s.mu.Lock()
	defer s.mu.Unlock()
	if err != nil {
		slog.Warn("http-auth: the keys of the login service could not be fetched", "err", err)
	} else {
		s.keys, s.fetched = keys, s.now()
	}
	close(s.pending)
	s.pending = nil
}

func (s *serviceKeys) withID(id string) []any {
	var out []any
	for _, k := range s.keys {
		if (id == "" || k.KeyID == id) && k.Use != "enc" && k.IsPublic() {
			out = append(out, k.Key)
		}
	}
	return out
}

func (s *serviceKeys) fetch(ctx context.Context) ([]jose.JSONWebKey, error) {
	ctx, cancel := context.WithTimeout(ctx, fetchTimeout)
	defer cancel()
	from := s.url
	if from == "" {
		var service struct {
			Issuer  string `json:"issuer"`
			JWKSURI string `json:"jwks_uri"`
		}
		if err := s.get(ctx, strings.TrimSuffix(s.issuer, "/")+"/.well-known/openid-configuration", &service); err != nil {
			return nil, err
		}
		if service.Issuer != s.issuer {
			return nil, fmt.Errorf("the login service calls itself %q, the profile %q", service.Issuer, s.issuer)
		}
		if err := checkKeysURL(service.JWKSURI); err != nil {
			return nil, err
		}
		from = service.JWKSURI
	}
	var set struct {
		Keys []json.RawMessage `json:"keys"`
	}
	if err := s.get(ctx, from, &set); err != nil {
		return nil, err
	}
	var keys []jose.JSONWebKey
	for _, raw := range set.Keys {
		var key jose.JSONWebKey
		if json.Unmarshal(raw, &key) == nil { // skip kinds this library does not know
			keys = append(keys, key)
		}
	}
	if len(keys) == 0 {
		return nil, fmt.Errorf("%s has no usable keys", from)
	}
	return keys, nil
}

func (s *serviceKeys) get(ctx context.Context, from string, into any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, from, nil)
	if err != nil {
		return err
	}
	resp, err := s.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("%s answered %s", from, resp.Status)
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, maxKeysBytes)).Decode(into); err != nil {
		return fmt.Errorf("%s: %w", from, err)
	}
	return nil
}
