package httprequest

import (
	"bytes"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/GrimbiXcode/Go-RED/internal/hostguard"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/httpclient"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

const (
	maxRetries        = 10
	defaultRetryDelay = time.Second
	// maxRetryDelay bounds one wait. A server that asks for a longer one
	// gets no further request, its answer goes on.
	maxRetryDelay = time.Minute
)

// call is the request of one message, sent once or several times and, page by
// page, to several addresses of one server.
type call struct {
	node    *Node
	client  *http.Client
	shared  *httpclient.Shared // nil without an http-client node
	login   *httpclient.Login
	method  string
	body    []byte // nil: none
	json    bool   // body was made JSON here
	timeout time.Duration
	trace   string // traceparent for the server, if any
}

// answer is a response that was read.
type answer struct {
	status  int
	header  http.Header
	body    []byte
	cut     bool // longer than maxResponseBytes
	address *url.URL
}

// loginError is a failure before anything was sent to the server.
type loginError struct{ error }

func (e loginError) Unwrap() error { return e.error }

// unsentError is a failure on the way to a token (httpclient.Session): the
// request itself never left.
type unsentError struct{ error }

func (e unsentError) Unwrap() error { return e.error }

// send sends the request to address and, if the node is set to, repeats it
// when that may help.
func (c *call) send(ctx context.Context, address *url.URL) (*answer, error) {
	for try := 0; ; try++ {
		got, err := c.permitted(ctx, address)
		if ctx.Err() != nil && err != nil {
			return nil, err
		}
		if try >= c.node.Retries || !c.again(got, err) {
			return got, err
		}
		wait := c.node.pause(try)
		if got != nil {
			if asked := retryAfter(got.header, time.Now()); asked > maxRetryDelay {
				return got, nil
			} else if asked > wait {
				wait = asked
			}
		}
		if deadline, ok := ctx.Deadline(); ok && time.Until(deadline) < wait {
			return got, err
		}
		timer := time.NewTimer(wait)
		select {
		case <-timer.C:
		case <-ctx.Done():
			timer.Stop()
			return nil, ctx.Err()
		}
	}
}

// permitted sends the request once, when the server it shares with other nodes
// allows it.
func (c *call) permitted(ctx context.Context, address *url.URL) (*answer, error) {
	if c.shared == nil {
		got, err := c.once(ctx, address)
		return got, c.login.Redact(err)
	}
	leave, err := c.shared.Enter(ctx)
	if err != nil {
		return nil, err
	}
	outcome, reason := httpclient.Unknown, ""
	defer func() { leave(outcome, reason) }()
	got, err := c.once(ctx, address)
	err = c.login.Redact(err)
	c.shared.Seen(err)
	switch {
	case err == nil:
		outcome = httpclient.Answered
		switch got.status {
		case http.StatusBadGateway, http.StatusServiceUnavailable, http.StatusGatewayTimeout:
			outcome, reason = httpclient.Down, fmt.Sprintf("%d %s", got.status, http.StatusText(got.status))
		}
	case ctx.Err() == nil && !errors.As(err, new(loginError)) && !errors.Is(err, hostguard.ErrTargetNotReleased):
		outcome, reason = httpclient.Down, cause(err)
	}
	return got, err
}

// cause is err without the address, for a status.
func cause(err error) string {
	if errors.Is(err, context.DeadlineExceeded) {
		return "no answer in time"
	}
	var failed *url.Error
	if errors.As(err, &failed) {
		err = failed.Err
	}
	return err.Error()
}

// once sends the request, with a token if the server wants one, and reads the
// answer.
func (c *call) once(ctx context.Context, address *url.URL) (*answer, error) {
	ctx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()
	if c.shared == nil || !c.shared.NeedsToken(c.method) {
		return c.exchange(ctx, c.method, address, c.body, nil)
	}
	var refused *httpclient.Session
	for {
		var instead *answer // of a server that gives no token now
		session, err := c.shared.Session(ctx, refused, func() (session *httpclient.Session, err error) {
			session, instead, err = c.fetchToken(ctx)
			return session, err
		})
		if err != nil {
			return nil, err
		}
		if instead != nil {
			return instead, nil
		}
		got, err := c.exchange(ctx, c.method, address, c.body, session.Use)
		if err != nil || refused != nil || !httpclient.TokenRefused(got.status, got.header) {
			return got, err
		}
		refused = session // it is too old; try once with a new one
	}
}

// fetchToken asks for a token. An answer that says that the server or the login
// does not work at the moment is the answer to the whole request.
func (c *call) fetchToken(ctx context.Context) (*httpclient.Session, *answer, error) {
	address, err := c.shared.TokenAddress()
	if err != nil {
		return nil, nil, loginError{err}
	}
	got, err := c.exchange(ctx, http.MethodGet, address, nil, httpclient.AskForToken)
	if err != nil {
		return nil, nil, unsentError{err}
	}
	if session := httpclient.NewSession(got.header); session != nil {
		return session, nil, nil
	}
	if mayWorkLater(got.status) {
		return nil, got, nil
	}
	return nil, nil, loginError{fmt.Errorf("the server gave no CSRF token at %s (%d %s)", address, got.status, http.StatusText(got.status))}
}

// exchange sends one request; prepare may add to its headers.
func (c *call) exchange(ctx context.Context, method string, address *url.URL, content []byte, prepare func(*http.Request)) (*answer, error) {
	var body io.Reader
	if content != nil {
		body = bytes.NewReader(content)
	}
	req, err := http.NewRequestWithContext(ctx, method, address.String(), body)
	if err != nil {
		return nil, err
	}
	if c.json && content != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if c.trace != "" {
		req.Header.Set("traceparent", c.trace)
	}
	if c.shared != nil {
		for k, v := range c.shared.Headers {
			req.Header.Set(k, v)
		}
	}
	for k, v := range c.node.Headers {
		req.Header.Set(k, v)
	}
	if prepare != nil {
		prepare(req)
	}
	if err := c.login.Authorize(ctx, req); err != nil {
		return nil, loginError{err}
	}
	resp, err := c.client.Do(req)
	if err != nil {
		return nil, err
	}
	next, err := c.login.Answer(ctx, req, resp)
	if err != nil {
		resp.Body.Close()
		return nil, loginError{err}
	}
	if next != nil {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, maxResponseBytes))
		resp.Body.Close()
		if resp, err = c.client.Do(next); err != nil {
			return nil, err
		}
	}
	defer resp.Body.Close()
	got := &answer{status: resp.StatusCode, header: resp.Header, address: address}
	if resp.Request != nil && resp.Request.URL != nil {
		got.address = resp.Request.URL // after redirects
	}
	if got.body, err = io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes+1)); err != nil {
		return nil, fmt.Errorf("reading response: %w", err)
	}
	registry.SpanOf(ctx).Set("http.response.status_code", got.status)
	if len(got.body) > maxResponseBytes {
		got.body, got.cut = got.body[:maxResponseBytes], true
	}
	return got, nil
}

// again reports whether the same request may have more success later, and
// cannot do harm if the server already carried it out.
func (c *call) again(got *answer, err error) bool {
	harmless := c.node.RetryAll
	switch c.method {
	case http.MethodGet, http.MethodHead, http.MethodPut, http.MethodDelete:
		harmless = true
	}
	if err == nil {
		switch got.status {
		case http.StatusTooManyRequests: // not carried out
			return true
		case http.StatusRequestTimeout, http.StatusBadGateway, http.StatusServiceUnavailable, http.StatusGatewayTimeout:
			return harmless
		}
		return false
	}
	var badCertificate *tls.CertificateVerificationError
	if httpclient.Refused(err) || errors.Is(err, hostguard.ErrTargetNotReleased) || errors.As(err, &badCertificate) {
		return false
	}
	var network net.Error
	inner := err
	if failed := (*url.Error)(nil); errors.As(err, &failed) {
		inner = failed.Err // url.Error calls itself a net.Error whatever it holds
	}
	if !errors.As(inner, &network) && !errors.Is(inner, io.EOF) && !errors.Is(inner, io.ErrUnexpectedEOF) && !errors.Is(inner, context.DeadlineExceeded) {
		return false
	}
	var login loginError
	var op *net.OpError
	unsent := errors.As(err, &login) || errors.As(err, new(unsentError)) || errors.As(err, &op) && (op.Op == "dial" || op.Op == "proxyconnect")
	return harmless || unsent
}

// mayWorkLater reports whether an answer has to do with the state of the
// server or with the login, not with the request: a buffer sends it again.
func mayWorkLater(status int) bool {
	switch status {
	case http.StatusUnauthorized, http.StatusForbidden, http.StatusProxyAuthRequired, http.StatusRequestTimeout,
		http.StatusMisdirectedRequest, http.StatusLocked, http.StatusTooEarly, http.StatusTooManyRequests:
		return true
	}
	return status >= 500
}

// pause is the wait before the next try: twice as long each time, and spread
// so that many nodes do not all come back at once.
func (n *Node) pause(try int) time.Duration {
	delay := time.Duration(n.RetryDelayMs) * time.Millisecond
	if delay <= 0 {
		delay = defaultRetryDelay
	}
	delay = min(delay, maxRetryDelay)
	for range try {
		delay = min(2*delay, maxRetryDelay)
	}
	return delay - time.Duration(rand.Int64N(int64(delay)/4+1))
}

// retryAfter reads how long the server asks to wait, 0 if it does not.
func retryAfter(h http.Header, now time.Time) time.Duration {
	v := strings.TrimSpace(h.Get("Retry-After"))
	if seconds, err := strconv.ParseInt(v, 10, 32); err == nil {
		return time.Duration(seconds) * time.Second
	}
	if at, err := http.ParseTime(v); err == nil {
		return at.Sub(now)
	}
	return 0
}
