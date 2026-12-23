package httpclient

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	tokenTimeout = 30 * time.Second
	maxTokenBody = 1 << 20
	// A token is replaced this long before it ends, or after half its life
	// if that is shorter.
	tokenMargin = 30 * time.Second
	// tokenLife is how long a token is used that does not say.
	tokenLife = time.Hour
	// failurePause is how long messages share a failure, so that many of
	// them do not each ask a login service that is down.
	failurePause = 2 * time.Second
)

// TokenSource gets tokens from a login service with the client credentials
// grant of OAuth 2.0 (RFC 6749, 4.4) and keeps them until they end.
type TokenSource struct {
	URL, ClientID, ClientSecret string
	Scope, Audience             string
	// InBody sends ID and secret as form fields instead of Basic.
	InBody bool
	// Transport makes the transport for one request to the service.
	Transport func() (*http.Transport, error)

	once sync.Once
	turn chan struct{} // held by the one that asks the service

	mu       sync.Mutex
	token    string
	ends     time.Time
	failed   error
	failedAt time.Time
}

// refused is an answer of the login service that asking again will not
// change.
type refused struct{ error }

// Refused reports whether err is a login the service turned down.
func Refused(err error) bool {
	var r refused
	return errors.As(err, &r)
}

func (s *TokenSource) check() error {
	if s == nil || s.ClientID == "" || s.ClientSecret == "" {
		return errors.New("client ID and client secret are needed")
	}
	u, err := url.Parse(s.URL)
	if err != nil || u.Host == "" {
		return fmt.Errorf("the address for tokens %q is not a web address", s.URL)
	}
	// The secret goes there. This computer itself is the exception.
	ip := net.ParseIP(u.Hostname())
	if u.Scheme != "https" && !(u.Scheme == "http" && (u.Hostname() == "localhost" || ip != nil && ip.IsLoopback())) {
		return errors.New("the address for tokens must start with https://")
	}
	return nil
}

// current returns the token in use, or the failure that still counts.
func (s *TokenSource) current() (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.token != "" && time.Now().Before(s.ends) {
		return s.token, nil
	}
	if s.failed != nil && time.Since(s.failedAt) < failurePause {
		return "", s.failed
	}
	return "", nil
}

// drop forgets a token the server refused.
func (s *TokenSource) drop(token string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.token == token {
		s.token = ""
	}
}

// get returns a valid token. One caller at a time asks the service, the
// others wait for its answer.
func (s *TokenSource) get(ctx context.Context) (string, error) {
	if token, err := s.current(); token != "" || err != nil {
		return token, err
	}
	s.once.Do(func() { s.turn = make(chan struct{}, 1) })
	select {
	case s.turn <- struct{}{}:
		defer func() { <-s.turn }()
	case <-ctx.Done():
		return "", ctx.Err()
	}
	if token, err := s.current(); token != "" || err != nil {
		return token, err
	}
	token, life, err := s.ask(ctx)
	if ctx.Err() != nil {
		return "", ctx.Err() // says nothing about the service
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err != nil {
		s.failed, s.failedAt = fmt.Errorf("no token from the login service: %w", err), time.Now()
		return "", s.failed
	}
	s.token, s.failed = token, nil
	s.ends = time.Now().Add(life - min(tokenMargin, life/2))
	return token, nil
}

func (s *TokenSource) ask(ctx context.Context) (token string, life time.Duration, err error) {
	form := url.Values{"grant_type": {"client_credentials"}}
	if s.Scope != "" {
		form.Set("scope", s.Scope)
	}
	if s.Audience != "" {
		form.Set("audience", s.Audience)
	}
	if s.InBody {
		form.Set("client_id", s.ClientID)
		form.Set("client_secret", s.ClientSecret)
	}
	ctx, cancel := context.WithTimeout(ctx, tokenTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.URL, strings.NewReader(form.Encode()))
	if err != nil {
		return "", 0, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	if !s.InBody {
		req.SetBasicAuth(url.QueryEscape(s.ClientID), url.QueryEscape(s.ClientSecret))
	}
	transport, err := s.Transport()
	if err != nil {
		return "", 0, err
	}
	defer transport.CloseIdleConnections()
	// The form holds the secret, so it goes nowhere else.
	client := &http.Client{Transport: transport, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.Do(req)
	if err != nil {
		return "", 0, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxTokenBody))
	if err != nil {
		return "", 0, err
	}
	var answer struct {
		Token       string          `json:"access_token"`
		Type        string          `json:"token_type"`
		Life        json.RawMessage `json:"expires_in"`
		Error       string          `json:"error"`
		Description string          `json:"error_description"`
	}
	badJSON := json.Unmarshal(body, &answer) != nil
	if resp.StatusCode != http.StatusOK {
		err := fmt.Errorf("it answered %s", resp.Status)
		if !badJSON && answer.Error != "" {
			err = fmt.Errorf("%w: %.300s", err, strings.TrimSpace(answer.Error+" "+answer.Description))
		}
		if resp.StatusCode < 500 && resp.StatusCode != http.StatusTooManyRequests && resp.StatusCode != http.StatusRequestTimeout {
			err = refused{err}
		}
		return "", 0, err
	}
	if badJSON || answer.Token == "" {
		return "", 0, refused{errors.New("its answer has no access_token")}
	}
	if answer.Type != "" && !strings.EqualFold(answer.Type, "bearer") {
		return "", 0, refused{fmt.Errorf("tokens of type %q are not supported", answer.Type)}
	}
	life = tokenLife
	if seconds, err := strconv.ParseFloat(strings.Trim(string(answer.Life), `"`), 64); err == nil && seconds > 0 {
		life = time.Duration(min(seconds, 1e8) * float64(time.Second))
	}
	return answer.Token, life, nil
}
