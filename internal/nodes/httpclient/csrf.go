package httpclient

import (
	"context"
	"net/http"
	"net/url"
	"strings"
)

// csrfHeader is the header SAP servers use to protect services from requests
// that a foreign page makes with the login of a user: who wants to change
// something has to fetch a token first and send it along with the cookies that
// came with it.
const csrfHeader = "X-Csrf-Token"

// Session is a token with its cookies.
type Session struct {
	token   string
	cookies []*http.Cookie
}

// NewSession takes the token from the answer to a request prepared with
// AskForToken. It returns nil if there is none.
func NewSession(answer http.Header) *Session {
	token := answer.Get(csrfHeader)
	if token == "" || strings.EqualFold(token, "required") {
		return nil
	}
	s := &Session{token: token}
	for _, cookie := range (&http.Response{Header: answer}).Cookies() {
		if cookie.MaxAge >= 0 {
			s.cookies = append(s.cookies, cookie)
		}
	}
	return s
}

// AskForToken makes req ask for a token.
func AskForToken(req *http.Request) { req.Header.Set(csrfHeader, "Fetch") }

// Use adds the token and the cookies to req.
func (s *Session) Use(req *http.Request) {
	req.Header.Set(csrfHeader, s.token)
	for _, cookie := range s.cookies {
		req.AddCookie(&http.Cookie{Name: cookie.Name, Value: cookie.Value})
	}
}

// TokenRefused reports whether a server refused a request because of its
// token. It did not carry the request out.
func TokenRefused(status int, answer http.Header) bool {
	return status == http.StatusForbidden && strings.EqualFold(answer.Get(csrfHeader), "required")
}

// NeedsToken reports whether requests with this method need a Session.
func (s *Shared) NeedsToken(method string) bool {
	return s.CSRF && method != http.MethodGet && method != http.MethodHead
}

// TokenAddress is where to ask for a token.
func (s *Shared) TokenAddress() (*url.URL, error) { return s.Address(s.CSRFPath) }

// Session returns the session all requests share, and calls fetch for a new one
// if there is none or if it is still refused, one that the server no longer
// takes. A nil session without an error is what fetch returned.
func (s *Shared) Session(ctx context.Context, refused *Session, fetch func() (*Session, error)) (*Session, error) {
	select {
	case s.fetching <- struct{}{}:
		defer func() { <-s.fetching }()
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	if s.session != nil && s.session != refused {
		return s.session, nil
	}
	session, err := fetch()
	s.session = session
	return session, err
}
