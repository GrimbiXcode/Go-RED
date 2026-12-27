package hostguard

import (
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// release puts a policy for the network in force for one test.
func release(t *testing.T, network, deny []string) {
	t.Helper()
	before, err := SetPolicy(Policy{Network: network, DenyNetwork: deny})
	require.NoError(t, err)
	t.Cleanup(func() { _, _ = SetPolicy(before) })
}

func protectPort(t *testing.T, port int) {
	t.Helper()
	ProtectPort(port)
	t.Cleanup(func() {
		ownPortsMu.Lock()
		defer ownPortsMu.Unlock()
		delete(ownPorts, uint16(port))
	})
}

func TestTargets(t *testing.T) {
	protectPort(t, 8080)
	for _, tt := range []struct {
		name          string
		network, deny []string
		allowed       []string
		refused       []string
	}{
		{"nothing", nil, nil, nil, []string{"10.0.0.1:80", "example.com:80", "localhost:80"}},
		{"everything", []string{"*"}, nil,
			[]string{"10.0.0.1:80", "example.com:80", "127.0.0.1:1883", "[::1]:1883", "169.254.3.4:102", "10.0.0.1:8080"},
			[]string{"169.254.169.254:80", "[::ffff:169.254.169.254]:80", "[fd00:ec2::254]:80",
				"127.0.0.1:8080", "[::1]:8080", "0.0.0.0:8080", "[::]:8080", ":8080", "127.0.0.2:8080", "[::ffff:127.0.0.1]:8080"}},
		{"what needs an entry of its own", []string{"*", "169.254.169.254", "127.0.0.1:8080"}, nil,
			[]string{"169.254.169.254:80", "127.0.0.1:8080"}, []string{"169.254.170.2:80", "[::1]:8080"}},
		{"a range is no entry of its own", []string{"0.0.0.0/0", "127.0.0.0/8"}, nil,
			[]string{"127.0.0.1:80"}, []string{"169.254.169.254:80", "127.0.0.1:8080"}},
		{"ranges and ports", []string{"10.1.0.0/16:502", "[fd00:1::/32]:4840-4850", "192.168.1.5"}, nil,
			[]string{"10.1.2.3:502", "[::ffff:10.1.2.3]:502", "[fd00:1::2]:4840", "[fd00:1::2]:4850", "192.168.1.5:9", "plc.example.com:502"},
			[]string{"10.1.2.3:503", "10.2.0.1:502", "[fd00:1::2]:4851", "[fd00:2::2]:4840", "192.168.1.6:9"}},
		{"names", []string{"Broker.example.com.:8883", "*.plant.example"}, nil,
			[]string{"broker.example.com:8883", "BROKER.example.com.:8883", "a.plant.example:1", "a.b.plant.example:1"},
			[]string{"broker.example.com:1883", "plant.example:1", "evilplant.example:1", "10.0.0.1:8883"}},
		{"denied", []string{"*"}, []string{"10.0.0.0/8", "*.example.com", "*:25", "fd00::/8"},
			[]string{"11.0.0.1:80", "example.com:80"},
			[]string{"10.9.9.9:80", "www.example.com:80", "11.0.0.1:25", "example.org:25", "[fd00::1]:80"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			release(t, tt.network, tt.deny)
			for _, a := range tt.allowed {
				assert.NoError(t, CheckTarget(a), a)
			}
			for _, a := range tt.refused {
				assert.ErrorIs(t, CheckTarget(a), ErrTargetNotReleased, a)
			}
		})
	}
}

func TestTargetNotation(t *testing.T) {
	for _, bad := range []string{
		"", "10.0.0.0/33", "10.0.0.1:0", "10.0.0.1:70000", "10.0.0.1:5-4", "10.0.0.1:", "host:http", "[::1", "[::1]x", "[::1]:",
		"http://example.com", "example.com/path", "a.*.com", "*x", "*.", "300.1.1.1", "10.0.0", "::ffff:10.0.0.0/104", "a b",
	} {
		assert.Error(t, Policy{Network: []string{bad}}.Check(), bad)
		assert.Error(t, Policy{DenyNetwork: []string{bad}}.Check(), bad)
	}
}

// A name is only as good as the address it has when it is used.
func TestDialChecksTheAddressOfAName(t *testing.T) {
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	require.NoError(t, err)
	defer ln.Close()
	port := ln.Addr().(*net.TCPAddr).Port
	address := net.JoinHostPort("localhost", strconv.Itoa(port))
	dial := func() error {
		conn, err := Dial(context.Background(), net.Dialer{}, "tcp4", address)
		if err == nil {
			_ = conn.Close()
		}
		return err
	}

	release(t, []string{"*"}, nil)
	require.NoError(t, dial())
	release(t, []string{"127.0.0.0/8"}, nil)
	assert.NoError(t, dial(), "the address is released, the name need not be")
	release(t, []string{"localhost"}, nil)
	assert.NoError(t, dial(), "the name is released, the address need not be")
	release(t, []string{"10.0.0.0/8"}, nil)
	assert.NoError(t, CheckTarget(address), "not known before it is resolved")
	assert.ErrorIs(t, dial(), ErrTargetNotReleased)
	release(t, []string{"localhost"}, []string{"127.0.0.1"})
	assert.ErrorIs(t, dial(), ErrTargetNotReleased, "denied wins")

	release(t, []string{"*", "localhost"}, nil)
	protectPort(t, port)
	assert.ErrorIs(t, dial(), ErrTargetNotReleased, "the server itself")
	release(t, []string{address}, nil)
	assert.NoError(t, dial(), "named with its port")

	_, err = Dial(context.Background(), net.Dialer{}, "unix", "/x")
	assert.ErrorIs(t, err, ErrTargetNotReleased)
}

// A released name that leads to a metadata service does not release it.
func TestNamesDoNotReleaseMetadata(t *testing.T) {
	release(t, []string{"*", "rebind.example.com"}, nil)
	assert.ErrorIs(t, active.Load().checkAddr("rebind.example.com", netip.MustParseAddr("169.254.169.254"), 80), ErrTargetNotReleased)
}

func TestTheServerIsKnownByAllItsAddresses(t *testing.T) {
	protectPort(t, 8080)
	release(t, []string{"*"}, nil)
	found, err := net.InterfaceAddrs()
	require.NoError(t, err)
	for _, a := range found {
		ip := a.(*net.IPNet).IP.String()
		assert.ErrorIs(t, CheckTarget(net.JoinHostPort(ip, "8080")), ErrTargetNotReleased, ip)
		assert.NoError(t, CheckTarget(net.JoinHostPort(ip, "8081")), ip)
	}
}

func TestTransportChecksRedirects(t *testing.T) {
	inside := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, "secret") }))
	defer inside.Close()
	outside := httptest.NewServer(http.RedirectHandler(inside.URL, http.StatusFound))
	defer outside.Close()
	client := &http.Client{Transport: Transport()}
	host := func(s *httptest.Server) string { return strings.TrimPrefix(s.URL, "http://") }

	release(t, []string{host(outside)}, nil)
	_, err := client.Get(outside.URL)
	assert.ErrorIs(t, err, ErrTargetNotReleased)
	release(t, []string{host(outside), host(inside)}, nil)
	resp, err := client.Get(outside.URL)
	require.NoError(t, err)
	_ = resp.Body.Close()
}

func TestProxyChecksTheTarget(t *testing.T) {
	proxy := &url.URL{Scheme: "http", Host: "proxy:3128"}
	ask := func(target string) error {
		r := httptest.NewRequest(http.MethodGet, target, nil)
		got, err := Proxy(func(*http.Request) (*url.URL, error) { return proxy, nil })(r)
		if err == nil {
			assert.Equal(t, proxy, got)
		}
		return err
	}
	release(t, []string{"10.0.0.0/8", "*.example.com:443"}, nil)
	assert.NoError(t, ask("http://10.0.0.1/"))
	assert.NoError(t, ask("https://www.example.com/"))
	assert.ErrorIs(t, ask("http://www.example.com/"), ErrTargetNotReleased)
	assert.ErrorIs(t, ask("https://other.example/"), ErrTargetNotReleased, "the proxy resolves it, so the range says nothing")

	direct := Proxy(func(*http.Request) (*url.URL, error) { return nil, nil })
	got, err := direct(httptest.NewRequest(http.MethodGet, "http://other.example/", nil))
	assert.NoError(t, err, "a direct connection is checked when it is made")
	assert.Nil(t, got)
}

func TestDialerChecksLikeDial(t *testing.T) {
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	require.NoError(t, err)
	defer ln.Close()
	address := net.JoinHostPort("localhost", strconv.Itoa(ln.Addr().(*net.TCPAddr).Port))

	release(t, []string{"127.0.0.0/8"}, nil)
	dialer, err := Dialer(address)
	require.NoError(t, err)
	conn, err := dialer.Dial("tcp4", address)
	require.NoError(t, err)
	_ = conn.Close()

	// A later change of the rules counts for a dialer that exists.
	release(t, []string{"10.0.0.0/8"}, nil)
	_, err = dialer.Dial("tcp4", address)
	assert.ErrorIs(t, err, ErrTargetNotReleased)
	_, err = Dialer("127.0.0.1:4840")
	assert.ErrorIs(t, err, ErrTargetNotReleased)
}

func TestResolve(t *testing.T) {
	release(t, []string{"10.0.0.0/8:47808", "localhost:1"}, nil)
	at, err := Resolve(context.Background(), "10.1.2.3:47808")
	require.NoError(t, err)
	assert.Equal(t, "10.1.2.3:47808", at.String())
	at, err = Resolve(context.Background(), "localhost:1")
	require.NoError(t, err)
	assert.Equal(t, "127.0.0.1:1", at.String())
	for _, address := range []string{"10.1.2.3:47809", "11.1.2.3:47808", "localhost:47808", "x"} {
		_, err = Resolve(context.Background(), address)
		assert.Error(t, err, address)
	}
}
