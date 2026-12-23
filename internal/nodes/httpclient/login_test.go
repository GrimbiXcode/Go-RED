package httpclient

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/GrimbiXcode/Go-RED/internal/hostguard"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/nodetest"
)

func request(t *testing.T, address string) *http.Request {
	t.Helper()
	req, err := http.NewRequest("GET", address, nil)
	require.NoError(t, err)
	return req
}

func TestLogin_APIKey(t *testing.T) {
	ctx := context.Background()
	req := request(t, "http://erp/x?a=1")
	require.NoError(t, (&Login{Method: MethodAPIKey, Header: "X-Key", Secret: "k y"}).Authorize(ctx, req))
	assert.Equal(t, "k y", req.Header.Get("X-Key"))

	l := &Login{Method: MethodAPIKey, Parameter: "key", Secret: "k y"}
	req = request(t, "http://erp/x?a=%2F&key=old&b")
	require.NoError(t, l.Authorize(ctx, req))
	assert.Equal(t, "a=%2F&b&key=k+y", req.URL.RawQuery, "the rest stays as written")

	err := l.Redact(&url.Error{Op: "Get", URL: req.URL.String(), Err: errors.New("refused")})
	assert.NotContains(t, err.Error(), "k+y")
	assert.Contains(t, err.Error(), "refused")
}

func TestLogin_OnlyForItsServers(t *testing.T) {
	l := &Login{Method: MethodBearer, Secret: "s", Hosts: []string{"erp.example", "*.plant.example", "mes.example:8443", "[::1]:80"}}
	require.NoError(t, l.Check())
	for address, want := range map[string]bool{
		"https://ERP.example./x": true, "http://erp.example:99": true, "https://a.plant.example": true, "https://mes.example:8443": true, "http://[::1]/": true,
		"https://plant.example": false, "https://evilplant.example": false, "https://mes.example": false, "https://erp.example.evil": false, "http://[::1]:81/": false,
	} {
		req := request(t, address)
		err := l.Authorize(context.Background(), req)
		assert.Equal(t, want, err == nil, address)
		assert.Equal(t, want, req.Header.Get("Authorization") != "", address)
	}
}

func TestLogin_Check(t *testing.T) {
	for name, l := range map[string]*Login{
		"no user":        {Method: MethodBasic},
		"no token":       {Method: MethodBearer},
		"no key":         {Method: MethodAPIKey, Header: "X"},
		"bad header":     {Method: MethodAPIKey, Header: "X Y", Secret: "s"},
		"unknown":        {Method: "ntlm"},
		"no service":     {Method: MethodOAuth},
		"readable token": {Method: MethodOAuth, Tokens: &TokenSource{URL: "http://login.example/token", ClientID: "i", ClientSecret: "s"}},
		"no secret":      {Method: MethodOAuth, Tokens: &TokenSource{URL: "https://login.example/token", ClientID: "i"}},
		"address":        {Method: MethodBearer, Secret: "s", Hosts: []string{"https://erp.example"}},
	} {
		assert.Error(t, l.Check(), name)
	}
	assert.NoError(t, (&Login{Method: MethodOAuth, Tokens: &TokenSource{URL: "http://127.0.0.1:1/t", ClientID: "i", ClientSecret: "s"}}).Check())
}

func TestSameServer(t *testing.T) {
	for _, c := range []struct {
		from, to string
		want     bool
	}{
		{"https://a/x", "https://A:443/y", true},
		{"http://a/x", "https://a/x", true},
		{"https://a/x", "http://a/x", false},
		{"https://a/x", "https://a:8443/x", false},
		{"https://a/x", "https://b.a/x", false},
	} {
		from, _ := url.Parse(c.from)
		to, _ := url.Parse(c.to)
		assert.Equal(t, c.want, SameServer(from, to), "%s to %s", c.from, c.to)
	}
}

// service is a login service that hands out t1, t2, ...
type service struct {
	*httptest.Server
	asked  atomic.Int32
	answer func(w http.ResponseWriter, r *http.Request, n int32)
}

func newService(t *testing.T, answer func(http.ResponseWriter, *http.Request, int32)) (*service, *Login) {
	s := &service{answer: answer}
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { s.answer(w, r, s.asked.Add(1)) }))
	t.Cleanup(s.Close)
	l := &Login{Method: MethodOAuth, Tokens: &TokenSource{URL: s.URL, ClientID: "id:1", ClientSecret: "s&1", Scope: "a b", Audience: "erp",
		Transport: func() (*http.Transport, error) { return Connection{}.Transport(nil) }}}
	require.NoError(t, l.Check())
	return s, l
}

func hand(life any) func(http.ResponseWriter, *http.Request, int32) {
	return func(w http.ResponseWriter, _ *http.Request, n int32) {
		_ = json.NewEncoder(w).Encode(map[string]any{"access_token": "t" + string(rune('0'+n)), "token_type": "Bearer", "expires_in": life})
	}
}

func authorization(t *testing.T, l *Login) (string, error) {
	req := request(t, "http://erp/")
	err := l.Authorize(context.Background(), req)
	return req.Header.Get("Authorization"), err
}

func TestTokens_AreAskedOnceAndRenewed(t *testing.T) {
	s, l := newService(t, hand(3600))
	var wg sync.WaitGroup
	for range 20 {
		wg.Go(func() {
			got, err := authorization(t, l)
			assert.NoError(t, err)
			assert.Equal(t, "Bearer t1", got)
		})
	}
	wg.Wait()
	assert.EqualValues(t, 1, s.asked.Load())

	l.Tokens.mu.Lock()
	assert.InDelta(t, 3570, time.Until(l.Tokens.ends).Seconds(), 5, "replaced before it ends")
	l.Tokens.ends = time.Now()
	l.Tokens.mu.Unlock()
	got, err := authorization(t, l)
	require.NoError(t, err)
	assert.Equal(t, "Bearer t2", got)
}

func TestTokens_Request(t *testing.T) {
	for _, inBody := range []bool{false, true} {
		var form url.Values
		var user, password string
		_, l := newService(t, func(w http.ResponseWriter, r *http.Request, n int32) {
			user, password, _ = r.BasicAuth()
			_ = r.ParseForm()
			form = r.PostForm
			hand("60")(w, r, n)
		})
		l.Tokens.InBody = inBody
		_, err := authorization(t, l)
		require.NoError(t, err)
		assert.InDelta(t, 30, time.Until(l.Tokens.ends).Seconds(), 5, "a life given as text")
		want := url.Values{"grant_type": {"client_credentials"}, "scope": {"a b"}, "audience": {"erp"}}
		if inBody {
			want["client_id"], want["client_secret"] = []string{"id:1"}, []string{"s&1"}
			assert.Empty(t, user)
		} else {
			assert.Equal(t, []string{"id%3A1", "s%261"}, []string{user, password})
		}
		assert.Equal(t, want, form)
	}
}

func TestTokens_OneRefusedEarlyIsReplacedOnce(t *testing.T) {
	s, l := newService(t, hand(3600))
	req := request(t, "http://erp/")
	require.NoError(t, l.Authorize(context.Background(), req))
	again, err := l.Answer(context.Background(), req, &http.Response{StatusCode: 401})
	require.NoError(t, err)
	assert.Equal(t, "Bearer t2", again.Header.Get("Authorization"))
	// A request that still had the old one does not throw the new one away.
	again, err = l.Answer(context.Background(), req, &http.Response{StatusCode: 401})
	require.NoError(t, err)
	assert.Equal(t, "Bearer t2", again.Header.Get("Authorization"))
	assert.EqualValues(t, 2, s.asked.Load())
}

func TestTokens_Failures(t *testing.T) {
	s, l := newService(t, func(w http.ResponseWriter, _ *http.Request, _ int32) {
		w.WriteHeader(400)
		_, _ = w.Write([]byte(`{"error":"invalid_client","error_description":"unknown client"}`))
	})
	for range 3 {
		_, err := authorization(t, l)
		assert.ErrorContains(t, err, "invalid_client unknown client")
		assert.True(t, Refused(err))
		assert.NotContains(t, err.Error(), "s&1")
	}
	assert.EqualValues(t, 1, s.asked.Load(), "messages share a failure for a moment")

	for name, answer := range map[string]func(http.ResponseWriter, *http.Request, int32){
		"down":     func(w http.ResponseWriter, _ *http.Request, _ int32) { w.WriteHeader(503) },
		"no token": func(w http.ResponseWriter, _ *http.Request, _ int32) { _, _ = w.Write([]byte(`{}`)) },
		"other type": func(w http.ResponseWriter, _ *http.Request, _ int32) {
			_, _ = w.Write([]byte(`{"access_token":"x","token_type":"mac"}`))
		},
		"redirect": func(w http.ResponseWriter, r *http.Request, _ int32) { http.Redirect(w, r, "/elsewhere", 307) },
	} {
		s, l := newService(t, answer)
		_, err := authorization(t, l)
		assert.Error(t, err, name)
		assert.Equal(t, name != "down", Refused(err), name)
		assert.EqualValues(t, 1, s.asked.Load(), name)
	}
}

func TestTokens_OnlyFromReleasedTargets(t *testing.T) {
	s, l := newService(t, hand(60))
	nodetest.Release(t, hostguard.Policy{Network: []string{"10.0.0.0/8"}})
	_, err := authorization(t, l)
	assert.ErrorIs(t, err, hostguard.ErrTargetNotReleased)
	assert.Zero(t, s.asked.Load())
}

// The flow stops while the service is silent, and that failure is nobody
// else's.
func TestTokens_Cancelled(t *testing.T) {
	release := make(chan struct{})
	s, l := newService(t, func(w http.ResponseWriter, r *http.Request, n int32) {
		if n == 1 {
			<-release
		}
		hand(60)(w, r, n)
	})
	defer close(release)
	ctx, cancel := context.WithCancel(context.Background())
	failed := make(chan error, 2)
	for range 2 {
		go func() { failed <- l.Authorize(ctx, request(t, "http://erp/")) }()
	}
	require.Eventually(t, func() bool { return s.asked.Load() == 1 }, 2*time.Second, time.Millisecond)
	cancel()
	for range 2 {
		select {
		case err := <-failed:
			assert.ErrorIs(t, err, context.Canceled)
		case <-time.After(2 * time.Second):
			t.Fatal("still waiting")
		}
	}
	_, err := authorization(t, l)
	assert.NoError(t, err)
}
