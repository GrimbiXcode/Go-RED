package httpserver

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

func TestMain(m *testing.M) {
	os.Setenv(portEnvVar, "0")
	os.Exit(m.Run())
}

func withPolicy(t *testing.T, p Policy) {
	t.Helper()
	old := current.Load()
	require.NoError(t, SetPolicy(p))
	t.Cleanup(func() { current.Store(old) })
}

// fakeProfile lets in whoever sends "X-User".
type fakeProfile struct {
	recheck   error
	anonymous bool
	limiter   *Limiter
	refused   *Limiter
	browser   bool
	addresses []netip.Prefix
	scopes    []string
}

func (f *fakeProfile) Method() string                  { return "fake" }
func (f *fakeProfile) Anonymous() bool                 { return f.anonymous }
func (f *fakeProfile) CheckListener(l *Listener) error { return nil }
func (f *fakeProfile) AllowsAddress(a netip.Addr) bool {
	return len(f.addresses) == 0 || f.addresses[0].Contains(a)
}
func (f *fakeProfile) Authenticate(_ context.Context, r *Request) (*Identity, error) {
	user := r.Header.Get("X-User")
	if user == "" {
		return nil, errors.New("nobody")
	}
	return &Identity{Method: "fake", Subject: user, Scopes: f.scopes}, nil
}
func (f *fakeProfile) Recheck(context.Context, *Request) error { return f.recheck }
func (f *fakeProfile) Allow(key string) bool                   { return f.limiter.Allow(key) }
func (f *fakeProfile) Failed(client string)                    { f.refused.Allow(client) }
func (f *fakeProfile) Blocked(client string) bool              { return !f.refused.Has(client) }
func (f *fakeProfile) BrowserCredentials() bool                { return f.browser }
func (f *fakeProfile) Challenge() string                       { return "Fake" }
func (f *fakeProfile) SecretHeaders() []string                 { return []string{"X-User"} }

func freePort(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	defer ln.Close()
	return ln.Addr().(*net.TCPAddr).Port
}

func answer(text string) func(http.ResponseWriter, *Request) {
	return func(w http.ResponseWriter, r *Request) { _, _ = io.WriteString(w, text) }
}

func mount(t *testing.T, ep Endpoint) *Mounted {
	t.Helper()
	if ep.Handler == nil {
		ep.Handler = answer("ok")
	}
	if ep.Method == "" {
		ep.Method = "GET"
	}
	m, err := Mount(ep)
	require.NoError(t, err)
	t.Cleanup(m.Unmount)
	return m
}

func call(t *testing.T, m *Mounted, method, path string, header map[string]string, body string) (*http.Response, string) {
	t.Helper()
	req, err := http.NewRequest(method, "http://"+m.server.addr+path, strings.NewReader(body))
	require.NoError(t, err)
	for k, v := range header {
		req.Header.Set(k, v)
	}
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	defer resp.Body.Close()
	data, _ := io.ReadAll(resp.Body)
	return resp, string(data)
}

func TestPolicyAllowsAnonymous(t *testing.T) {
	tests := []struct {
		allowed, path string
		want          bool
	}{
		{"/health", "/health", true},
		{"/health", "/health/", true},
		{"/health", "/health/deep", false},
		{"/health", "/Health", false},
		{"/health", "/:page", false}, // would open every page of one segment
		{"/health", "/*", false},
		{"/public/*", "/public/a/b", true},
		{"/public/*", "/public/:x", true},
		{"/public/*", "/public/*", true},
		{"/public/*", "/publicity", false},
		{"/public/*", "/:a/:b", false},
		{"/user/:id", "/user/:name", true},
		{"/user/:id", "/user/*", false},
		{"*", "/:a/*", true},
	}
	for _, tt := range tests {
		path, err := parsePattern(tt.path)
		require.NoError(t, err)
		assert.Equal(t, tt.want, Policy{AllowAnonymous: []string{tt.allowed}}.allowsAnonymous(path), "%s allows %s", tt.allowed, tt.path)
	}
	path, _ := parsePattern("/health")
	assert.False(t, Policy{}.allowsAnonymous(path), "nothing is open by default")

	for _, bad := range []Policy{{AllowAnonymous: []string{"health"}}, {AllowAnonymous: []string{"/*/x"}}, {MinTLS: "1.0"}, {MaxBodyBytes: -1}} {
		assert.Error(t, bad.Check(), "%+v", bad)
	}
}

func TestTheMostSpecificEndpointAnswers(t *testing.T) {
	withPolicy(t, Policy{AllowAnonymous: []string{"*"}})
	base := "/specific"
	// The order of deploys must not matter.
	m := mount(t, Endpoint{Path: base + "/*", Handler: func(w http.ResponseWriter, r *Request) { _, _ = io.WriteString(w, "rest "+r.Params["0"]) }})
	mount(t, Endpoint{Path: base + "/:id", Handler: func(w http.ResponseWriter, r *Request) { _, _ = io.WriteString(w, "id "+r.Params["id"]) }})
	mount(t, Endpoint{Path: base + "/admin", Handler: answer("admin")})
	mount(t, Endpoint{Path: base, Handler: answer("root")})

	for path, want := range map[string]string{
		"":          "root",
		"/":         "root",
		"/admin":    "admin",
		"/%61dmin":  "admin", // the same path, written differently
		"/7":        "id 7",
		"/a%2Fb":    "id a/b",
		"/a/b":      "rest a/b",
		"/admin/x/": "rest admin/x",
	} {
		_, got := call(t, m, "GET", base+path, nil, "")
		assert.Equal(t, want, got, path)
	}
	resp, _ := call(t, m, "POST", base+"/admin", nil, "")
	assert.Equal(t, http.StatusNotFound, resp.StatusCode)
	resp, body := call(t, m, "HEAD", base+"/admin", nil, "")
	assert.Equal(t, http.StatusOK, resp.StatusCode)
	assert.Empty(t, body)
}

func TestTheSameEndpointTwiceIsAnError(t *testing.T) {
	withPolicy(t, Policy{AllowAnonymous: []string{"*"}})
	m, err := Mount(Endpoint{FlowID: "f1", NodeID: "n1", Method: "GET", Path: "/twice/:a", Handler: answer("1")})
	require.NoError(t, err)
	_, err = Mount(Endpoint{FlowID: "f2", NodeID: "n2", Method: "GET", Path: "/twice/:b", Handler: answer("2")})
	assert.ErrorContains(t, err, "already served by node n1 in flow f1")
	mount(t, Endpoint{Method: "POST", Path: "/twice/:b"})
	m.Unmount()
	mount(t, Endpoint{Path: "/twice/:b"})
}

func TestWithoutProfileAnEndpointIsClosed(t *testing.T) {
	withPolicy(t, Policy{AllowAnonymous: []string{"/open"}})
	reached := func(http.ResponseWriter, *Request) { t.Error("the request reached the flow") }
	for name, profile := range map[string]Profile{"none": nil, "open": &fakeProfile{anonymous: true}} {
		m := mount(t, Endpoint{FlowID: "closed", NodeID: name, Path: "/shut/" + name, Profile: profile, Handler: reached})
		assert.True(t, m.Closed())
		resp, _ := call(t, m, "GET", "/shut/"+name, map[string]string{"X-User": "me"}, "")
		assert.Equal(t, http.StatusForbidden, resp.StatusCode)
	}
	assert.False(t, mount(t, Endpoint{Path: "/open"}).Closed())
	// The base path is part of the path.
	assert.True(t, mount(t, Endpoint{Path: "/open", Listener: &Listener{Port: freePort(t), BasePath: "/api"}}).Closed())

	count := uint64(0)
	for _, r := range RefusedRequests() {
		if r.FlowID == "closed" && r.Reason == ReasonClosed {
			count += r.Count
		}
	}
	assert.EqualValues(t, 2, count)
}

func TestAReferenceThatLeadsNowhereIsNoOpenDoor(t *testing.T) {
	none := func(string) (registry.Node, bool) { return nil, false }
	_, _, err := Resolve(none, "", "gone")
	assert.ErrorContains(t, err, "gone")
	_, _, err = Resolve(none, "gone", "")
	assert.ErrorContains(t, err, "gone")
	l, p, err := Resolve(none, "", "")
	assert.NoError(t, err)
	assert.Nil(t, l)
	assert.Nil(t, p)
}

func TestChecksBeforeTheFlow(t *testing.T) {
	profile := &fakeProfile{scopes: []string{"read", "write"}, limiter: NewLimiter(0.001, 2)}
	m := mount(t, Endpoint{Path: "/checks/:id", Profile: profile, Roles: []string{"write"}, SubjectParam: "id",
		Handler: func(w http.ResponseWriter, r *Request) {
			assert.Empty(t, r.FlowHeaders().Get("X-User"), "credentials stay out of the flow")
			assert.Empty(t, r.FlowHeaders().Get("Authorization"))
			_, _ = io.WriteString(w, r.Identity.Subject)
		}})
	anna := map[string]string{"X-User": "anna", "Authorization": "Bearer x"}

	resp, _ := call(t, m, "GET", "/checks/anna", nil, "")
	assert.Equal(t, http.StatusUnauthorized, resp.StatusCode)
	assert.Equal(t, "Fake", resp.Header.Get("WWW-Authenticate"))

	resp, _ = call(t, m, "GET", "/checks/bert", anna, "")
	assert.Equal(t, http.StatusForbidden, resp.StatusCode, "someone else's path")

	for range 2 {
		_, body := call(t, m, "GET", "/checks/anna", anna, "")
		assert.Equal(t, "anna", body)
	}
	resp, _ = call(t, m, "GET", "/checks/anna", anna, "")
	assert.Equal(t, http.StatusTooManyRequests, resp.StatusCode)
	resp, _ = call(t, m, "GET", "/checks/carl", map[string]string{"X-User": "carl"}, "")
	assert.Equal(t, http.StatusOK, resp.StatusCode, "the limit is per caller")

	lacking := mount(t, Endpoint{Path: "/role", Profile: &fakeProfile{scopes: []string{"read"}}, Roles: []string{"write"}})
	resp, _ = call(t, lacking, "GET", "/role", anna, "")
	assert.Equal(t, http.StatusForbidden, resp.StatusCode)

	elsewhere := mount(t, Endpoint{Path: "/address", Profile: &fakeProfile{addresses: []netip.Prefix{netip.MustParsePrefix("192.0.2.0/24")}}})
	resp, _ = call(t, elsewhere, "GET", "/address", map[string]string{"X-User": "anna", "X-Forwarded-For": "192.0.2.1"}, "")
	assert.Equal(t, http.StatusForbidden, resp.StatusCode, "a client cannot claim another address")

	_, err := Mount(Endpoint{Method: "GET", Path: "/x", Roles: []string{"write"}})
	assert.Error(t, err, "roles without a profile")
	_, err = Mount(Endpoint{Method: "GET", Path: "/x", Profile: profile, SubjectParam: "id"})
	assert.Error(t, err, "a parameter the path does not have")
}

func TestBodyLimits(t *testing.T) {
	withPolicy(t, Policy{AllowAnonymous: []string{"*"}, MaxBodyBytes: 100})
	port := freePort(t)
	small := mount(t, Endpoint{Method: "POST", Path: "/small", Listener: &Listener{Port: port, MaxBodyBytes: 10}})
	greedy := mount(t, Endpoint{Method: "POST", Path: "/greedy", Listener: &Listener{Port: port, MaxBodyBytes: 1 << 30}})

	for _, tt := range []struct {
		m    *Mounted
		size int
		want int
	}{{small, 10, 200}, {small, 11, 413}, {greedy, 100, 200}, {greedy, 101, 413}} {
		resp, _ := call(t, tt.m, "POST", tt.m.fullPath, nil, strings.Repeat("x", tt.size))
		assert.Equal(t, tt.want, resp.StatusCode, "%s with %d bytes", tt.m.fullPath, tt.size)
	}
}

func TestASlowBodyIsCutOff(t *testing.T) {
	withPolicy(t, Policy{AllowAnonymous: []string{"*"}})
	m := mount(t, Endpoint{Method: "POST", Path: "/slow", Listener: &Listener{Port: freePort(t), ReadTimeout: 50 * time.Millisecond}})
	conn, err := net.Dial("tcp", m.server.addr)
	require.NoError(t, err)
	defer conn.Close()
	_, _ = io.WriteString(conn, "POST /slow HTTP/1.1\r\nHost: x\r\nContent-Length: 5\r\n\r\nab")
	_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	data, _ := io.ReadAll(conn)
	assert.Contains(t, string(data), "408")
}

func TestCORS(t *testing.T) {
	withPolicy(t, Policy{AllowAnonymous: []string{"*"}})
	m := mount(t, Endpoint{Method: "POST", Path: "/cors", Listener: &Listener{Port: freePort(t), AllowedOrigins: []string{"https://app.example"}}})
	ask := map[string]string{"Origin": "https://app.example", "Access-Control-Request-Method": "POST", "Access-Control-Request-Headers": "x-api-key"}
	resp, _ := call(t, m, "OPTIONS", "/cors", ask, "")
	assert.Equal(t, http.StatusNoContent, resp.StatusCode)
	assert.Equal(t, "https://app.example", resp.Header.Get("Access-Control-Allow-Origin"))
	assert.Equal(t, "x-api-key", resp.Header.Get("Access-Control-Allow-Headers"))
	resp, _ = call(t, m, "POST", "/cors", ask, "")
	assert.Equal(t, "https://app.example", resp.Header.Get("Access-Control-Allow-Origin"))

	ask["Origin"] = "https://evil.example"
	resp, _ = call(t, m, "OPTIONS", "/cors", ask, "")
	assert.Equal(t, http.StatusNotFound, resp.StatusCode)
	resp, _ = call(t, m, "POST", "/cors", ask, "")
	assert.Empty(t, resp.Header.Get("Access-Control-Allow-Origin"))
	assert.Equal(t, http.StatusForbidden, resp.StatusCode)
}

func TestAWebSocketChecksTheOrigin(t *testing.T) {
	withPolicy(t, Policy{AllowAnonymous: []string{"*"}})
	m := mount(t, Endpoint{Path: "/upgrade", Upgrade: true, Listener: &Listener{Port: freePort(t), AllowedOrigins: []string{"https://app.example"}}})
	for origin, want := range map[string]int{
		"":                          200,
		"https://app.example":       200,
		"http://" + m.server.addr:   200,
		"https://evil.example":      403,
		"null":                      403,
		"https://app.example.evil/": 403,
	} {
		resp, _ := call(t, m, "GET", "/upgrade", map[string]string{"Origin": origin}, "")
		assert.Equal(t, want, resp.StatusCode, origin)
	}
}

func TestClientAddr(t *testing.T) {
	trusted := []netip.Prefix{netip.MustParsePrefix("10.0.0.0/8")}
	for _, tt := range []struct{ remote, forwarded, want string }{
		{"192.0.2.9:1", "1.1.1.1", "192.0.2.9"}, // not a proxy: its word does not count
		{"10.0.0.1:1", "", "10.0.0.1"},
		{"10.0.0.1:1", "203.0.113.5", "203.0.113.5"},
		{"10.0.0.1:1", "1.1.1.1, 203.0.113.5", "203.0.113.5"}, // the first one is the client's claim
		{"10.0.0.1:1", "203.0.113.5, 10.0.0.2", "203.0.113.5"},
		{"10.0.0.1:1", "203.0.113.5:4711", "203.0.113.5"},
		{"10.0.0.1:1", "nonsense", "10.0.0.1"},
		{"[::ffff:10.0.0.1]:1", "2001:db8::1", "2001:db8::1"},
	} {
		r := httptest.NewRequest("GET", "/", nil)
		r.RemoteAddr = tt.remote
		if tt.forwarded != "" {
			r.Header.Set("X-Forwarded-For", tt.forwarded)
		}
		assert.Equal(t, tt.want, clientAddr(r, trusted).String(), "%+v", tt)
	}
}

func TestAPortIsSharedAndClosedAfterwards(t *testing.T) {
	withPolicy(t, Policy{AllowAnonymous: []string{"*"}})
	port := freePort(t)
	a, err := Mount(Endpoint{Method: "GET", Path: "/a", Listener: &Listener{Port: port}, Handler: answer("a")})
	require.NoError(t, err)
	b, err := Mount(Endpoint{Method: "GET", Path: "/b", Listener: &Listener{Port: port, Address: "0.0.0.0", BasePath: "/x"}, Handler: answer("b")})
	require.NoError(t, err)
	assert.Same(t, a.server, b.server)
	a.Unmount()
	_, body := call(t, b, "GET", "/x/b", nil, "")
	assert.Equal(t, "b", body)

	// A redeploy finds the port still open.
	b.Unmount()
	c, err := Mount(Endpoint{Method: "GET", Path: "/c", Listener: &Listener{Port: port}, Handler: answer("c")})
	require.NoError(t, err)
	assert.Same(t, b.server, c.server)
	c.Unmount()
	assert.Eventually(t, func() bool {
		conn, err := net.Dial("tcp", c.server.addr)
		if err == nil {
			conn.Close()
		}
		return err != nil
	}, lingerTime+3*time.Second, 50*time.Millisecond)
}

func TestLimiter(t *testing.T) {
	now := time.Unix(1000, 0)
	l := NewLimiter(2, 2)
	l.now = func() time.Time { return now }
	assert.True(t, l.Allow("a"))
	assert.True(t, l.Has("a"))
	assert.True(t, l.Allow("a"))
	assert.False(t, l.Has("a"))
	assert.False(t, l.Allow("a"))
	assert.True(t, l.Allow("b"))
	now = now.Add(500 * time.Millisecond)
	assert.True(t, l.Allow("a"))
	assert.False(t, l.Allow("a"))

	for i := range maxBuckets + 100 {
		l.Allow(strings.Repeat("k", i%50) + string(rune(i)))
	}
	assert.LessOrEqual(t, len(l.buckets), maxBuckets)
	assert.True(t, (*Limiter)(nil).Allow("x"))

	assert.Equal(t, ClientKey(netip.MustParseAddr("2001:db8::1")), ClientKey(netip.MustParseAddr("2001:db8::ffff")))
	assert.NotEqual(t, ClientKey(netip.MustParseAddr("192.0.2.1")), ClientKey(netip.MustParseAddr("192.0.2.2")))
}

func TestPagesOfOtherSites(t *testing.T) {
	withPolicy(t, Policy{AllowAnonymous: []string{"*"}})
	l := &Listener{Port: freePort(t), AllowedOrigins: []string{"https://app.example"}}
	browser := &fakeProfile{browser: true}
	form := mount(t, Endpoint{Method: "POST", Path: "/form", Listener: l})
	open := mount(t, Endpoint{Path: "/open", Listener: l})
	closed := mount(t, Endpoint{Path: "/password", Listener: l, Profile: browser})
	key := mount(t, Endpoint{Path: "/key", Listener: l, Profile: &fakeProfile{}})

	const evil, app = "https://evil.example", "https://app.example"
	for _, tt := range []struct {
		m                        *Mounted
		origin, site, mode, dest string
		want                     int
	}{
		{form, "", "", "", "", 200}, // not a browser
		{form, evil, "", "", "", 403},
		{form, evil, "cross-site", "navigate", "document", 403},
		{form, "null", "cross-site", "navigate", "iframe", 403},
		{form, app, "cross-site", "cors", "empty", 200},
		{form, "http://" + form.server.addr, "", "", "", 200},
		{form, "https://behind.a.proxy", "same-origin", "cors", "empty", 200},
		{form, "http://other.port:1", "same-site", "cors", "empty", 403},
		{open, "", "cross-site", "no-cors", "image", 200},
		{closed, "", "cross-site", "no-cors", "image", 403},
		{closed, "", "cross-site", "navigate", "iframe", 403},
		{closed, "", "cross-site", "navigate", "document", 200}, // a link
		{closed, "", "none", "navigate", "document", 200},
		{closed, app, "cross-site", "cors", "empty", 200},
		{key, "", "cross-site", "no-cors", "image", 200},
	} {
		header := map[string]string{"X-User": "anna", "Origin": tt.origin, "Sec-Fetch-Site": tt.site, "Sec-Fetch-Mode": tt.mode, "Sec-Fetch-Dest": tt.dest}
		resp, _ := call(t, tt.m, tt.m.ep.Method, tt.m.fullPath, header, "")
		assert.Equal(t, tt.want, resp.StatusCode, "%s %+v", tt.m.fullPath, header)
	}
}

func TestWrongCredentialsCount(t *testing.T) {
	m := mount(t, Endpoint{Path: "/guess", Profile: &guarded{fakeProfile{refused: NewLimiter(0.001, 2)}}})
	status := func(user string) int {
		resp, _ := call(t, m, "GET", "/guess", map[string]string{"X-User": user}, "")
		return resp.StatusCode
	}
	for range 5 {
		assert.Equal(t, 401, status(""), "no credentials are no guess")
	}
	assert.Equal(t, 401, status("wrong"))
	assert.Equal(t, 200, status("anna"))
	assert.Equal(t, 401, status("wrong"))
	assert.Equal(t, 429, status("wrong"))
	assert.Equal(t, 429, status("anna"), "a lucky guess does not count either")
}

// guarded tells missing from wrong credentials.
type guarded struct{ fakeProfile }

func (g *guarded) Authenticate(ctx context.Context, r *Request) (*Identity, error) {
	switch r.Header.Get("X-User") {
	case "":
		return nil, NoCredentials("nobody")
	case "wrong":
		return nil, Denied("wrong")
	}
	return g.fakeProfile.Authenticate(ctx, r)
}

func TestARefusedBodyDoesNotHoldTheConnection(t *testing.T) {
	m := mount(t, Endpoint{Method: "POST", Path: "/unread", Profile: &fakeProfile{}})
	for _, path := range []string{"/unread", "/nowhere"} {
		t.Run(path, func(t *testing.T) {
			t.Parallel()
			conn, err := net.Dial("tcp", m.server.addr)
			require.NoError(t, err)
			defer conn.Close()
			_, _ = io.WriteString(conn, "POST "+path+" HTTP/1.1\r\nHost: x\r\nContent-Length: 500\r\n\r\nab")
			_ = conn.SetReadDeadline(time.Now().Add(unreadTimeout + 5*time.Second))
			data, err := io.ReadAll(conn)
			assert.NoError(t, err, "the server closes it")
			assert.Contains(t, string(data), "HTTP/1.1 40")
		})
	}
}

func TestLimiterKeepsWhoIsBlocked(t *testing.T) {
	now := time.Unix(1000, 0)
	l := NewLimiter(0.1, 10)
	l.now = func() time.Time { return now }
	for range 10 {
		l.Allow("bob")
	}
	long := strings.Repeat("x", 1<<20)
	for i := range 3 * maxBuckets {
		l.Allow(strconv.Itoa(i))
	}
	l.Allow(long)
	assert.False(t, l.Has("bob"), "other names do not push it out")
	assert.LessOrEqual(t, len(l.buckets), maxBuckets)
	for key := range l.buckets {
		require.LessOrEqual(t, len(key), maxKeyLength)
	}
	assert.True(t, l.Has(long))
}
