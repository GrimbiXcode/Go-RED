package httprequest

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/GrimbiXcode/Go-RED/internal/hostguard"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/httplogin"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/nodetest"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

func configured(t *testing.T, address string, config map[string]any) *Node {
	t.Helper()
	config["url"] = map[string]any{"type": "str", "value": address}
	n := &Node{}
	require.NoError(t, n.SetConfig(config))
	return n
}

// withNodes gives a node the config nodes it refers to.
func withNodes(nodes map[string]registry.Node) context.Context {
	return registry.WithRuntime(context.Background(), registry.NewNodeRuntime(registry.RuntimeOptions{NodeID: "n",
		GetNode: func(id string) (registry.Node, bool) { n, ok := nodes[id]; return n, ok }}))
}

func TestRetry(t *testing.T) {
	for name, c := range map[string]struct {
		method string
		all    bool
		status int // of the first two answers; 0: the connection breaks
		want   int32
	}{
		"overloaded":               {"GET", false, 503, 3},
		"broken":                   {"GET", false, 0, 3},
		"PUT":                      {"PUT", false, 502, 3},
		"POST may have worked":     {"POST", false, 503, 1},
		"POST broken":              {"POST", false, 0, 1},
		"POST allowed":             {"POST", true, 503, 3},
		"POST broken but allowed":  {"POST", true, 0, 3},
		"POST turned down by rate": {"POST", false, 429, 3},
		"no use":                   {"GET", false, 404, 1},
		"a fault of the server":    {"GET", false, 500, 1},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			var asked atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				body, _ := io.ReadAll(r.Body)
				if r.Method != "GET" {
					assert.Equal(t, "data", string(body), "the body comes every time")
				}
				if asked.Add(1) < 3 {
					if c.status == 0 {
						conn, _, _ := w.(http.Hijacker).Hijack()
						conn.Close()
						return
					}
					w.WriteHeader(c.status)
				}
			}))
			defer srv.Close()
			n := configured(t, srv.URL, map[string]any{"method": c.method, "retries": 4.0, "retryDelayMs": 1.0, "retryAll": c.all})
			out, err := nodetest.Single(t, context.Background(), n, registry.Msg{"payload": "data"})
			assert.Equal(t, c.want, asked.Load())
			if c.want == 3 {
				require.NoError(t, err)
				assert.Equal(t, 200.0, out["statusCode"])
			} else if c.status == 0 {
				assert.Error(t, err)
			} else {
				require.NoError(t, err)
				assert.Equal(t, float64(c.status), out["statusCode"], "the flow sees the answer")
			}
		})
	}
}

func TestRetry_GivesTheLastAnswer(t *testing.T) {
	var asked atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { asked.Add(1); w.WriteHeader(503) }))
	defer srv.Close()
	out, err := nodetest.Single(t, context.Background(), configured(t, srv.URL, map[string]any{"retries": 2.0, "retryDelayMs": 1.0}), registry.Msg{})
	require.NoError(t, err)
	assert.Equal(t, 503.0, out["statusCode"])
	assert.EqualValues(t, 3, asked.Load())
}

func TestRetry_NobodyThere(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	address := srv.URL
	srv.Close()
	n := configured(t, address, map[string]any{"method": "POST", "retries": 2.0, "retryDelayMs": 40.0})
	start := time.Now()
	_, err := nodetest.Single(t, context.Background(), n, registry.Msg{})
	assert.Error(t, err)
	assert.GreaterOrEqual(t, time.Since(start), 90*time.Millisecond, "a POST that never left is repeated, after 40 and 80 ms (less a quarter)")
}

func TestRetry_EveryTryHasItsTime(t *testing.T) {
	var asked atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		if asked.Add(1) == 1 {
			select {
			case <-r.Context().Done():
			case <-time.After(2 * time.Second):
			}
		}
	}))
	defer srv.Close()
	n := configured(t, srv.URL, map[string]any{"retries": 1.0, "retryDelayMs": 1.0, "timeoutMs": 200.0})
	out, err := nodetest.Single(t, context.Background(), n, registry.Msg{})
	require.NoError(t, err)
	assert.Equal(t, 200.0, out["statusCode"])
}

func TestRetry_AsLongAsTheServerAsks(t *testing.T) {
	for header, want := range map[string]int32{"1": 2, "3600": 1} {
		t.Run(header, func(t *testing.T) {
			t.Parallel()
			var asked atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				if asked.Add(1) == 1 {
					w.Header().Set("Retry-After", header)
					w.WriteHeader(429)
				}
			}))
			defer srv.Close()
			start := time.Now()
			out, err := nodetest.Single(t, context.Background(), configured(t, srv.URL, map[string]any{"retries": 3.0, "retryDelayMs": 1.0}), registry.Msg{})
			require.NoError(t, err)
			assert.Equal(t, want, asked.Load())
			if want == 2 {
				assert.GreaterOrEqual(t, time.Since(start), time.Second)
			} else {
				assert.Equal(t, 429.0, out["statusCode"], "nobody waits for an hour")
			}
		})
	}
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	assert.Equal(t, 5*time.Second, retryAfter(http.Header{"Retry-After": {"Thu, 01 Jan 2026 00:00:05 GMT"}}, now))
	assert.Zero(t, retryAfter(http.Header{"Retry-After": {"soon"}}, now))
}

func TestRetry_NotForWhatStaysWrong(t *testing.T) {
	srv := httptest.NewTLSServer(http.NotFoundHandler())
	defer srv.Close()
	slow := map[string]any{"retries": 5.0, "retryDelayMs": 5000.0}
	start := time.Now()
	_, err := nodetest.Single(t, context.Background(), configured(t, srv.URL, slow), registry.Msg{})
	assert.ErrorContains(t, err, "certificate")

	loop := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, "/", 302) }))
	defer loop.Close()
	_, err = nodetest.Single(t, context.Background(), configured(t, loop.URL, slow), registry.Msg{})
	assert.ErrorContains(t, err, "stopped after 5 redirects")

	nodetest.Release(t, hostguard.Policy{Network: []string{"10.0.0.0/8"}})
	_, err = nodetest.Single(t, context.Background(), configured(t, srv.URL, slow), registry.Msg{})
	assert.ErrorIs(t, err, hostguard.ErrTargetNotReleased)
	assert.Less(t, time.Since(start), 3*time.Second)
}

func TestReceiveTimeoutCoversTheTries(t *testing.T) {
	n := configured(t, "http://x", map[string]any{"timeoutMs": 60000.0})
	assert.Equal(t, 61*time.Second, n.ReceiveTimeout())
	n = configured(t, "http://x", map[string]any{"retries": 2.0})
	assert.Equal(t, 90*time.Second+2*maxRetryDelay+time.Second, n.ReceiveTimeout())
	n = configured(t, "http://x", map[string]any{"paging": "link"})
	assert.Equal(t, maxPagesTime, n.ReceiveTimeout())
	assert.Error(t, (&Node{}).SetConfig(map[string]any{"url": "http://x", "retries": 11.0}))
	n = configured(t, "http://x", map[string]any{})
	for try := range 20 {
		assert.LessOrEqual(t, n.pause(try), maxRetryDelay)
		assert.Greater(t, n.pause(try), defaultRetryDelay/2)
	}
}

func profile(t *testing.T, config map[string]any) registry.Node {
	t.Helper()
	p := &httplogin.Node{}
	require.NoError(t, p.SetConfig(config))
	require.NoError(t, p.Open(nil))
	return p
}

func TestLoginProfile(t *testing.T) {
	var tokens atomic.Int32
	service := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"access_token":"t` + string('0'+rune(tokens.Add(1))) + `","expires_in":3600}`))
	}))
	defer service.Close()
	erp := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer t2" { // t1 was revoked
			w.WriteHeader(401)
			return
		}
		body, _ := io.ReadAll(r.Body)
		_, _ = w.Write(body)
	}))
	defer erp.Close()
	ctx := withNodes(map[string]registry.Node{
		"erp": profile(t, map[string]any{"method": "oauth2", "tokenUrl": service.URL, "clientId": "i", "clientSecret": "s"}),
	})
	for range 3 {
		out, err := nodetest.Single(t, ctx, configured(t, erp.URL, map[string]any{"method": "POST", "authType": "profile", "login": "erp"}), registry.Msg{"payload": "order"})
		require.NoError(t, err)
		assert.Equal(t, 200.0, out["statusCode"])
		assert.Equal(t, "order", out["payload"])
	}
	assert.EqualValues(t, 2, tokens.Load())

	_, err := nodetest.Single(t, ctx, configured(t, erp.URL, map[string]any{"authType": "profile", "login": "gone"}), registry.Msg{})
	assert.ErrorContains(t, err, "gone")
	assert.Error(t, (&Node{}).SetConfig(map[string]any{"url": "http://x", "authType": "profile"}))
}

// Neither a redirect nor an error message may tell others the login.
func TestLoginStaysWithItsServer(t *testing.T) {
	var seen []string
	other := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		seen = append(seen, r.Header.Get("Authorization")+r.Header.Get("X-API-Key")+r.Header.Get("Referer"))
	}))
	defer other.Close()
	erp := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, other.URL, 302) }))
	defer erp.Close()
	ctx := withNodes(map[string]registry.Node{
		"header": profile(t, map[string]any{"method": "apikey", "key": "geheim"}),
		"query":  profile(t, map[string]any{"method": "apikey", "key": "geheim", "keyIn": "query", "keyName": "k"}),
		"bearer": profile(t, map[string]any{"method": "bearer", "token": "geheim"}),
	})
	for _, id := range []string{"header", "query", "bearer"} {
		_, err := nodetest.Single(t, ctx, configured(t, erp.URL, map[string]any{"authType": "profile", "login": id}), registry.Msg{})
		require.NoError(t, err)
	}
	_, err := nodetest.Single(t, ctx, configured(t, erp.URL, map[string]any{"authType": "bearer", "password": "geheim"}), registry.Msg{})
	require.NoError(t, err)
	require.Len(t, seen, 4)
	assert.NotContains(t, strings.Join(seen, " "), "geheim")

	erp.Close()
	_, err = nodetest.Single(t, ctx, configured(t, erp.URL, map[string]any{"authType": "profile", "login": "query"}), registry.Msg{})
	require.Error(t, err)
	assert.False(t, strings.Contains(err.Error(), "geheim"), err)
}

func TestBuffer_TellsWhichAnswersAreWorthAnotherTry(t *testing.T) {
	ask := func(status int, config map[string]any, msg registry.Msg) (registry.Msg, error) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(status) }))
		defer srv.Close()
		config["buffer"] = true
		return nodetest.Single(t, context.Background(), configured(t, srv.URL, config), msg)
	}
	for _, status := range []int{401, 403, 408, 429, 500, 503} {
		_, err := ask(status, map[string]any{}, registry.Msg{})
		require.Error(t, err, status)
		assert.False(t, registry.IsPermanent(err), status)
	}
	for _, status := range []int{200, 400, 404, 422} {
		out, err := ask(status, map[string]any{}, registry.Msg{})
		require.NoError(t, err)
		assert.Equal(t, float64(status), out["statusCode"])
	}
	_, err := ask(422, map[string]any{"senderr": true}, registry.Msg{})
	assert.True(t, registry.IsPermanent(err))
	_, err = ask(200, map[string]any{"method": "POST"}, registry.Msg{"payload": func() {}})
	assert.True(t, registry.IsPermanent(err))
}

func TestBuffer_ABadAddressIsTheFaultOfWhoeverSetIt(t *testing.T) {
	for _, address := range []any{nil, "", "plant/api", "ftp://plant/x", "http://", "http://a b"} {
		n := &Node{}
		require.NoError(t, n.SetConfig(map[string]any{"url": map[string]any{"type": "msg", "path": "url", "value": "url"}, "buffer": true}))
		_, err := nodetest.Single(t, context.Background(), n, registry.Msg{"url": address})
		require.Error(t, err)
		assert.True(t, registry.IsPermanent(err), "%v: %v", address, err)
	}
	_, err := nodetest.Single(t, context.Background(), configured(t, "plant/api", map[string]any{"buffer": true}), registry.Msg{})
	require.Error(t, err)
	assert.False(t, registry.IsPermanent(err), "the messages wait until the node is repaired")
}

func TestSend_ContentTypeOfJSON(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(r.Header.Get("Content-Type") + ";"))
	}))
	defer srv.Close()
	for want, c := range map[string]struct {
		payload any
		headers map[string]any
	}{
		"application/json;": {payload: map[string]any{"a": 1.0}},
		"application/scim;": {payload: []any{1.0}, headers: map[string]any{"content-type": "application/scim"}},
		";":                 {payload: `{"a":1}`}, // text is what the flow says it is
	} {
		n := configured(t, srv.URL, map[string]any{"method": "POST", "headers": c.headers})
		out, err := nodetest.Single(t, context.Background(), n, registry.Msg{"payload": c.payload})
		require.NoError(t, err)
		assert.Equal(t, want, out["payload"])
	}
}
