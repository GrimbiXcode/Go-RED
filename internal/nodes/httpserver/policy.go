// Package httpserver serves the HTTP endpoints that flows offer: it opens
// the ports, finds the endpoint of a request and lets only those requests
// through that its access profile and the server's policy allow. "http in"
// and "websocket-listener" mount their endpoints here; "http-listener" says
// where they listen, "http-auth" who may call them.
//
// # Who decides what
//
// The policy belongs to whoever runs the server (httpNodes in the config
// file). A flow can be stricter than the policy, never laxer: an endpoint
// without an access profile stays closed unless the policy allows its path,
// and the limits for the body and the TLS version only go one way. Mount is
// the only way to an open port, so a new kind of endpoint cannot forget it.
package httpserver

import (
	"crypto/tls"
	"fmt"
	"strings"
	"sync/atomic"
)

// DefaultMaxBodyBytes caps a request body unless the policy says otherwise.
const DefaultMaxBodyBytes = 10 << 20

// Policy is what the server demands of every endpoint.
type Policy struct {
	// AllowAnonymous lists the paths that may do without an access profile:
	// "/health" exactly, "/public/*" everything below, "*" every path. The
	// path is the one of the endpoint, with the listener's base path.
	AllowAnonymous []string
	// MinTLS is the lowest TLS version, "1.2" (default) or "1.3".
	MinTLS string
	// MaxBodyBytes caps every request body; 0 means DefaultMaxBodyBytes.
	MaxBodyBytes int64
}

var current atomic.Pointer[Policy]

// SetPolicy sets the server's policy. The server calls it before any flow
// runs; without it no path is anonymous.
func SetPolicy(p Policy) error {
	if err := p.Check(); err != nil {
		return err
	}
	current.Store(&p)
	return nil
}

func policy() Policy {
	if p := current.Load(); p != nil {
		return *p
	}
	return Policy{}
}

// Check reports the first value the server cannot work with.
func (p Policy) Check() error {
	for _, path := range p.AllowAnonymous {
		if path == "*" {
			continue
		}
		if !strings.HasPrefix(path, "/") {
			return fmt.Errorf("allowAnonymous: %q must start with /, or be *", path)
		}
		if _, err := parsePattern(path); err != nil {
			return fmt.Errorf("allowAnonymous: %w", err)
		}
	}
	switch p.MinTLS {
	case "", "1.2", "1.3":
	default:
		return fmt.Errorf("minTLS must be \"1.2\" or \"1.3\", got %q", p.MinTLS)
	}
	if p.MaxBodyBytes < 0 {
		return fmt.Errorf("maxBodyBytes must not be negative")
	}
	return nil
}

func (p Policy) minTLS() uint16 {
	if p.MinTLS == "1.3" {
		return tls.VersionTLS13
	}
	return tls.VersionTLS12
}

// maxBody returns the limit for a listener that wants want bytes (0: no
// wish).
func (p Policy) maxBody(want int64) int64 {
	limit := p.MaxBodyBytes
	if limit == 0 {
		limit = DefaultMaxBodyBytes
	}
	if want > 0 && want < limit {
		return want
	}
	return limit
}

// allowsAnonymous reports whether every request the pattern can match is on
// an allowed path. A parameter of the endpoint is therefore only covered by
// a wildcard: allowing /health does not allow /:page.
func (p Policy) allowsAnonymous(path pattern) bool {
	for _, allowed := range p.AllowAnonymous {
		if allowed == "*" {
			return true
		}
		rule, err := parsePattern(allowed)
		if err == nil && rule.covers(path) {
			return true
		}
	}
	return false
}
