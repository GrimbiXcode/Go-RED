package httpclient

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strings"

	"github.com/GrimbiXcode/Go-RED/internal/registry"
	"golang.org/x/net/http/httpguts"
)

// The ways a request can log in.
const (
	MethodNone   = "none"
	MethodBasic  = "basic"
	MethodDigest = "digest"
	MethodBearer = "bearer"
	MethodAPIKey = "apikey"
	MethodOAuth  = "oauth2" // client credentials
)

// Login is who sends a request. Everything but the token of OAuth is fixed
// once it is in use; it serves many requests at once.
type Login struct {
	Method string
	User   string
	// Secret is the password, the bearer token or the API key.
	Secret string
	// The API key goes into this header or, if set, this query parameter.
	Header, Parameter string
	// Hosts are the servers that may get the login: host, host:port or
	// *.name. Empty means every one the request goes to.
	Hosts []string
	// Tokens are where OAuth gets its tokens from.
	Tokens *TokenSource
}

// Provider is implemented by the "http-login" config node.
type Provider interface{ Login() *Login }

// FindLogin returns the login of the "http-login" node id.
func FindLogin(rt *registry.NodeRuntime, id string) (*Login, error) {
	if id == "" {
		return nil, errors.New("no login profile is chosen")
	}
	p, err := lookup[Provider](rt, id, "http-login")
	if err != nil {
		return nil, err
	}
	return p.Login(), nil
}

// Check reports settings that cannot work.
func (l *Login) Check() error {
	for _, host := range l.Hosts {
		if strings.ContainsAny(strings.TrimPrefix(host, "*."), "*/ @") || host == "" {
			return fmt.Errorf("server %q must look like host, host:port or *.example.com", host)
		}
	}
	switch l.Method {
	case "", MethodNone:
	case MethodBasic, MethodDigest:
		if l.User == "" {
			return errors.New("the user is missing")
		}
	case MethodBearer:
		if l.Secret == "" {
			return errors.New("the token is missing")
		}
	case MethodAPIKey:
		if l.Secret == "" {
			return errors.New("the API key is missing")
		}
		if l.Parameter == "" && !httpguts.ValidHeaderFieldName(l.Header) {
			return fmt.Errorf("%q is not the name of a header", l.Header)
		}
	case MethodOAuth:
		return l.Tokens.check()
	default:
		return fmt.Errorf("unknown method %q", l.Method)
	}
	return nil
}

// Authorize adds what req needs to log in. A Digest needs the server's
// challenge first, see Answer.
func (l *Login) Authorize(ctx context.Context, req *http.Request) error {
	if l.Method == "" || l.Method == MethodNone {
		return nil
	}
	if !l.sendsTo(req.URL) {
		return fmt.Errorf("the login profile is not meant for %s", req.URL.Host)
	}
	switch l.Method {
	case MethodBasic:
		req.SetBasicAuth(l.User, l.Secret)
	case MethodBearer:
		req.Header.Set("Authorization", "Bearer "+l.Secret)
	case MethodAPIKey:
		if l.Parameter != "" {
			SetQuery(req.URL, l.Parameter, l.Secret)
		} else {
			req.Header.Set(l.Header, l.Secret)
		}
	case MethodOAuth:
		token, err := l.Tokens.get(ctx)
		if err != nil {
			return err
		}
		req.Header.Set("Authorization", "Bearer "+token)
	}
	return nil
}

// Answer returns the request to send again after the server refused req with
// a 401: with the answer to a Digest challenge, or with a new token in place
// of one that ended early. It is nil if that would not help.
func (l *Login) Answer(ctx context.Context, req *http.Request, resp *http.Response) (*http.Request, error) {
	if resp.StatusCode != http.StatusUnauthorized {
		return nil, nil
	}
	var authorization string
	switch l.Method {
	case MethodDigest:
		var err error
		if authorization, err = l.answerDigest(req, resp); authorization == "" || err != nil {
			return nil, err
		}
	case MethodOAuth:
		old := strings.TrimPrefix(req.Header.Get("Authorization"), "Bearer ")
		l.Tokens.drop(old)
		token, err := l.Tokens.get(ctx)
		if err != nil {
			return nil, err
		}
		if token == old {
			return nil, nil
		}
		authorization = "Bearer " + token
	default:
		return nil, nil
	}
	again := req.Clone(ctx)
	if req.GetBody != nil {
		body, err := req.GetBody()
		if err != nil {
			return nil, err
		}
		again.Body = body
	}
	again.Header.Set("Authorization", authorization)
	return again, nil
}

// Redirect prepares req, which follows a redirect of first: another server
// gets no login, and none learns the key in a query from the Referer.
func (l *Login) Redirect(first, req *http.Request) {
	if l.Method == MethodAPIKey && l.Parameter != "" {
		req.Header.Del("Referer")
	}
	if SameServer(first.URL, req.URL) {
		return
	}
	req.Header.Del("Authorization")
	if l.Method == MethodAPIKey && l.Parameter == "" {
		req.Header.Del(l.Header)
	}
}

// Redact takes the key in a query out of an error, which names the address.
func (l *Login) Redact(err error) error {
	var failed *url.Error
	if l.Method == MethodAPIKey && l.Parameter != "" && errors.As(err, &failed) {
		failed.URL = strings.ReplaceAll(failed.URL, url.QueryEscape(l.Secret), "***")
	}
	return err
}

// sendsTo reports whether the server of u may get the login.
func (l *Login) sendsTo(u *url.URL) bool {
	if len(l.Hosts) == 0 {
		return true
	}
	name := strings.ToLower(strings.TrimSuffix(u.Hostname(), "."))
	for _, entry := range l.Hosts {
		entry = strings.ToLower(entry)
		host, port := entry, ""
		if h, p, err := net.SplitHostPort(entry); err == nil {
			host, port = h, p
		}
		if port != "" && port != portOf(u) {
			continue
		}
		if below, ok := strings.CutPrefix(host, "*"); ok && strings.HasSuffix(name, below) || strings.Trim(host, "[]") == name {
			return true
		}
	}
	return false
}

func portOf(u *url.URL) string {
	if p := u.Port(); p != "" {
		return p
	}
	if u.Scheme == "https" {
		return "443"
	}
	return "80"
}

// SameServer reports whether what was meant for from may go to to: the same
// name, port and protocol, or the encrypted one of the same computer.
func SameServer(from, to *url.URL) bool {
	if !strings.EqualFold(from.Hostname(), to.Hostname()) {
		return false
	}
	return from.Scheme == to.Scheme && portOf(from) == portOf(to) || from.Scheme == "http" && to.Scheme == "https"
}

// SetQuery sets one parameter of a query and leaves the rest as written.
func SetQuery(u *url.URL, name, value string) {
	var kept []string
	for _, pair := range strings.Split(u.RawQuery, "&") {
		key, _, _ := strings.Cut(pair, "=")
		if decoded, err := url.QueryUnescape(key); pair != "" && (err != nil || decoded != name) {
			kept = append(kept, pair)
		}
	}
	u.RawQuery = strings.Join(append(kept, url.QueryEscape(name)+"="+url.QueryEscape(value)), "&")
}
