package httpclient

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/GrimbiXcode/Go-RED/internal/nodes/tlsconfig"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

// idleTimeout is how long a connection nobody uses stays open. Many servers
// close them after a minute or more themselves.
const idleTimeout = 55 * time.Second

// Shared is one server that many nodes send requests to, over the same
// connections.
type Shared struct {
	// Base is where the addresses of the nodes start, and no request leaves
	// it.
	Base       *url.URL
	Headers    map[string]string
	Connection Connection
	// LoginID is an "http-login" node, or "".
	LoginID string
	// Parallel is how many requests are under way at a time; 0: any number.
	Parallel int
	// After Failures failed requests in a row there are none for Pause; then
	// a single one tries whether the server is back. 0: never pause.
	Failures int
	Pause    time.Duration
	// CSRF fetches a token from CSRFPath, an address as for Address, before a
	// request that changes something.
	CSRF     bool
	CSRFPath string
	// Changed is called when a pause begins (a *PausedError) and when the
	// server answers again (nil).
	Changed func(paused *PausedError)

	rt    *registry.NodeRuntime
	slots chan struct{}

	fetching chan struct{} // held by who reads or changes session
	session  *Session

	mu        sync.Mutex
	transport *http.Transport // nil until it is needed
	closed    bool
	failed    int // in a row
	paused    *PausedError
	trying    bool // one request is out to see whether the pause can end
}

// SharedProvider is implemented by the "http-client" config node.
type SharedProvider interface{ HTTPClient() *Shared }

// FindShared returns the client of the "http-client" node id.
func FindShared(rt *registry.NodeRuntime, id string) (*Shared, error) {
	p, err := lookup[SharedProvider](rt, id, "http-client")
	if err != nil {
		return nil, err
	}
	return p.HTTPClient(), nil
}

// PausedError is why a request was not sent.
type PausedError struct {
	Until  time.Time
	Failed int    // requests in a row
	Reason string // of the last one
}

func (e *PausedError) Error() string {
	return fmt.Sprintf("not sent: %d requests in a row have failed, the next try is at %s (%s)", e.Failed, e.Until.Format(time.TimeOnly), e.Reason)
}

// Open makes the client ready for use.
func (s *Shared) Open(rt *registry.NodeRuntime) {
	s.rt = rt
	s.fetching = make(chan struct{}, 1)
	if s.Parallel > 0 {
		s.slots = make(chan struct{}, s.Parallel)
	}
}

// Close closes the connections.
func (s *Shared) Close() {
	s.mu.Lock()
	s.closed = true
	s.mu.Unlock()
	s.forget()
}

func (s *Shared) forget() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.transport != nil {
		s.transport.CloseIdleConnections()
		s.transport = nil
	}
}

// Transport returns the transport all requests share.
func (s *Shared) Transport() (*http.Transport, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return nil, errors.New("the http-client has stopped")
	}
	if s.transport == nil {
		transport, err := s.Connection.Transport(s.rt)
		if err != nil {
			return nil, err
		}
		transport.IdleConnTimeout = idleTimeout
		transport.MaxIdleConnsPerHost = 10
		if s.Parallel > 0 {
			transport.MaxIdleConnsPerHost = s.Parallel
		}
		s.transport = transport
	}
	return s.transport, nil
}

// Login is how the requests log in.
func (s *Shared) Login() (*Login, error) {
	if s.LoginID == "" {
		return &Login{}, nil
	}
	return FindLogin(s.rt, s.LoginID)
}

// Enter asks for permission to send a request and waits for its turn. The
// caller must call leave with what became of it.
func (s *Shared) Enter(ctx context.Context) (leave func(Outcome, string), err error) {
	if s.slots != nil {
		select {
		case s.slots <- struct{}{}:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	free := func() {
		if s.slots != nil {
			<-s.slots
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	try := false
	if s.paused != nil {
		if s.trying || time.Now().Before(s.paused.Until) {
			free()
			return nil, s.paused
		}
		s.trying, try = true, true
	}
	return func(outcome Outcome, reason string) {
		free()
		s.settle(outcome, reason, try)
	}, nil
}

// Outcome is what a request says about the server.
type Outcome int

const (
	// Unknown is a request that was given up for a reason of our own.
	Unknown Outcome = iota
	Answered
	// Down is no answer, or one that the server is not available.
	Down
)

func (s *Shared) settle(outcome Outcome, reason string, try bool) {
	s.mu.Lock()
	if try {
		s.trying = false
	}
	var news bool
	switch outcome {
	case Answered:
		news = s.paused != nil
		s.failed, s.paused = 0, nil
	case Down:
		s.failed++
		// Requests that were under way when the pause began do not extend it.
		if s.Failures > 0 && s.failed >= s.Failures && (s.paused == nil || try) {
			news = s.paused == nil
			s.paused = &PausedError{Until: time.Now().Add(s.Pause), Failed: s.failed, Reason: reason}
		}
	}
	paused := s.paused
	s.mu.Unlock()
	if news && s.Changed != nil {
		s.Changed(paused)
	}
}

// Seen looks at the error of a request. After one about certificates the
// next request reads them again: somebody may have renewed them.
func (s *Shared) Seen(err error) {
	if tlsconfig.Failed(err) {
		s.forget()
	}
}

// CheckBase reports why u cannot be the Base of a Shared.
func CheckBase(u *url.URL) error {
	switch {
	case u.Scheme != "http" && u.Scheme != "https" || u.Hostname() == "":
		return errors.New("the address must start with http:// or https://")
	case u.User != nil:
		return errors.New("the address must be without a login, use a login profile")
	case u.RawQuery != "" || u.Fragment != "":
		return errors.New("the address must be without parameters")
	}
	return nil
}

// Address is what text stands for: a path below Base, or a whole address,
// which must be there too.
func (s *Shared) Address(text string) (*url.URL, error) {
	base := strings.TrimRight(s.Base.String(), "/")
	whole := text
	if lower := strings.ToLower(text); !strings.HasPrefix(lower, "http://") && !strings.HasPrefix(lower, "https://") {
		switch {
		case text == "":
			whole = s.Base.String()
		case text[0] == '?':
			whole = s.Base.String() + text
		default:
			whole = base + "/" + strings.TrimLeft(text, "/")
		}
	}
	u, err := url.Parse(whole)
	if err != nil {
		return nil, err
	}
	u.Fragment, u.RawFragment = "", ""
	for _, part := range strings.FieldsFunc(u.Path, func(r rune) bool { return r == '/' || r == '\\' }) {
		if part == ".." {
			return nil, fmt.Errorf("the address %q leads out of %s", text, base)
		}
	}
	root := strings.TrimRight(s.Base.Path, "/")
	if u.User != nil || u.Scheme != s.Base.Scheme || !SameServer(s.Base, u) || u.Path != root && !strings.HasPrefix(u.Path, root+"/") {
		return nil, fmt.Errorf("the address %q is not below %s", text, base)
	}
	return u, nil
}
