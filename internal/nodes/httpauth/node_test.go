package httpauth_test

import (
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/hmac"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/go-jose/go-jose/v4"
	"github.com/go-jose/go-jose/v4/jwt"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/GrimbiXcode/Go-RED/internal/nodes/httpauth"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/httplistener"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/httpserver"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/tlsconfig"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

type config = map[string]interface{}

func freePort(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	defer ln.Close()
	return ln.Addr().(*net.TCPAddr).Port
}

// serve mounts an endpoint with the profile and returns a function that
// calls it and yields the status and the caller the flow would see.
func serve(t *testing.T, profile config) func(header map[string]string, body string) (int, *httpserver.Identity) {
	t.Helper()
	n := &httpauth.Node{}
	require.NoError(t, n.SetConfig(profile))
	port := freePort(t)
	var seen *httpserver.Identity
	m, err := httpserver.Mount(httpserver.Endpoint{Method: "POST", Path: "/x", Profile: n, Listener: &httpserver.Listener{Address: "127.0.0.1", Port: port},
		Handler: func(w http.ResponseWriter, r *httpserver.Request) {
			seen = r.Identity
			assert.Empty(t, r.FlowHeaders().Get("Authorization"))
			assert.Empty(t, r.FlowHeaders().Get("X-Key"))
			body, _ := r.Body()
			_, _ = w.Write(body)
		}})
	require.NoError(t, err)
	t.Cleanup(m.Unmount)
	return func(header map[string]string, body string) (int, *httpserver.Identity) {
		seen = nil
		req, err := http.NewRequest("POST", "http://127.0.0.1:"+strconv.Itoa(port)+"/x", strings.NewReader(body))
		require.NoError(t, err)
		for k, v := range header {
			req.Header.Set(k, v)
		}
		resp, err := http.DefaultClient.Do(req)
		require.NoError(t, err)
		defer resp.Body.Close()
		got, _ := io.ReadAll(resp.Body)
		if resp.StatusCode == 200 {
			assert.Equal(t, body, string(got))
		} else {
			assert.Nil(t, seen, "a refused request reached the flow")
		}
		return resp.StatusCode, seen
	}
}

func basicAuth(user, password string) map[string]string {
	return map[string]string{"Authorization": "Basic " + base64.StdEncoding.EncodeToString([]byte(user+":"+password))}
}

func TestBasic(t *testing.T) {
	call := serve(t, config{"method": "basic", "users": "erp:se:cret\n\nmes:other", "roles": []interface{}{config{"name": "erp", "roles": "read, write"}}})
	status, id := call(basicAuth("erp", "se:cret"), "hi")
	assert.Equal(t, 200, status)
	assert.Equal(t, &httpserver.Identity{Method: "basic", Subject: "erp", Scopes: []string{"read", "write"}}, id)

	status, _ = call(nil, "")
	assert.Equal(t, 401, status)
	status, _ = call(basicAuth("erp", "other"), "") // another user's password
	assert.Equal(t, 401, status)
	status, _ = call(basicAuth("nobody", "se:cret"), "")
	assert.Equal(t, 401, status)

	for range 9 {
		call(basicAuth("erp", "guess"), "")
	}
	status, _ = call(basicAuth("erp", "se:cret"), "")
	assert.Equal(t, 429, status, "guessing is slowed down")
	status, _ = call(basicAuth("mes", "other"), "")
	assert.Equal(t, 200, status, "for that user only")
}

func TestKeys(t *testing.T) {
	keys := "erp:0123456789abcdef-old\nerp:0123456789abcdef-new\nmes:0123456789abcdef-mes"
	call := serve(t, config{"method": "apikey", "header": "X-Key", "keys": keys})
	for key, want := range map[string]int{"0123456789abcdef-old": 200, "0123456789abcdef-new": 200, "0123456789abcdef": 401, "": 401, "erp:0123456789abcdef-old": 401} {
		status, id := call(map[string]string{"X-Key": key}, "")
		assert.Equal(t, want, status, key)
		if want == 200 {
			assert.Equal(t, "erp", id.Subject)
		}
	}
	call = serve(t, config{"method": "bearer", "keys": keys})
	status, id := call(map[string]string{"Authorization": "bearer 0123456789abcdef-mes"}, "")
	assert.Equal(t, 200, status)
	assert.Equal(t, "mes", id.Subject)
	status, _ = call(map[string]string{"Authorization": "0123456789abcdef-mes"}, "")
	assert.Equal(t, 401, status)
}

func TestConfigErrorsNameNoSecret(t *testing.T) {
	for name, c := range map[string]config{
		"no method":           {},
		"unknown method":      {"method": "magic"},
		"no users":            {"method": "basic"},
		"line without colon":  {"method": "basic", "users": "topsecret"},
		"short key":           {"method": "apikey", "keys": "a:topsecret"},
		"same key twice":      {"method": "apikey", "keys": "a:topsecret-topsecret\nb:topsecret-topsecret"},
		"no issuer":           {"method": "jwt"},
		"issuer without TLS":  {"method": "jwt", "issuer": "http://login.example"},
		"short shared secret": {"method": "jwtkey", "jwtKey": "topsecret"},
		"broken PEM":          {"method": "jwtkey", "jwtKey": "-----BEGIN topsecret"},
		"no signature secret": {"method": "hmac"},
		"algorithm":           {"method": "hmac", "secret": "topsecret", "algorithm": "md5"},
		"address":             {"method": "none", "addresses": []interface{}{"300.1.1.1"}},
		"negative limit":      {"method": "none", "rateLimit": -1.0},
	} {
		err := (&httpauth.Node{}).SetConfig(c)
		if assert.Error(t, err, name) {
			assert.NotContains(t, err.Error(), "topsecret", name)
		}
	}
}

func sign(t *testing.T, alg jose.SignatureAlgorithm, key any, id string, claims config) map[string]string {
	t.Helper()
	signer, err := jose.NewSigner(jose.SigningKey{Algorithm: alg, Key: jose.JSONWebKey{Key: key, KeyID: id}}, nil)
	require.NoError(t, err)
	raw, err := jwt.Signed(signer).Claims(claims).Serialize()
	require.NoError(t, err)
	return map[string]string{"Authorization": "Bearer " + raw}
}

func claims(changes config) config {
	c := config{"iss": "https://login.example", "aud": "go-red", "sub": "anna", "exp": time.Now().Add(time.Hour).Unix()}
	for k, v := range changes {
		if v == nil {
			delete(c, k)
		} else {
			c[k] = v
		}
	}
	return c
}

func publicPEM(t *testing.T, key crypto.PublicKey) string {
	t.Helper()
	der, err := x509.MarshalPKIXPublicKey(key)
	require.NoError(t, err)
	return string(pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: der}))
}

func TestTokensCheckedWithAKey(t *testing.T) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)
	public := publicPEM(t, &key.PublicKey)
	call := serve(t, config{"method": "jwtkey", "jwtKey": public, "issuer": "https://login.example", "audience": "go-red"})

	status, id := call(sign(t, jose.RS256, key, "", claims(config{"scope": "a b", "scp": []string{"c"}, "roles": []string{"d"}, "realm_access": config{"roles": []string{"e"}}})), "")
	assert.Equal(t, 200, status)
	assert.Equal(t, "anna", id.Subject)
	assert.Equal(t, []string{"a", "b", "c", "d", "e"}, id.Scopes)
	assert.Equal(t, "https://login.example", id.Claims["iss"])

	past := time.Now().Add(-time.Hour).Unix()
	other, _ := rsa.GenerateKey(rand.Reader, 2048)
	unsigned := base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"none"}`)) + "." + base64.RawURLEncoding.EncodeToString([]byte(`{"iss":"https://login.example","aud":"go-red","exp":9999999999}`)) + "."
	for name, header := range map[string]map[string]string{
		"expired":                 sign(t, jose.RS256, key, "", claims(config{"exp": past})),
		"never expires":           sign(t, jose.RS256, key, "", claims(config{"exp": nil})),
		"not yet valid":           sign(t, jose.RS256, key, "", claims(config{"nbf": time.Now().Add(time.Hour).Unix()})),
		"other issuer":            sign(t, jose.RS256, key, "", claims(config{"iss": "https://evil.example"})),
		"no issuer":               sign(t, jose.RS256, key, "", claims(config{"iss": nil})),
		"for another application": sign(t, jose.RS256, key, "", claims(config{"aud": "mail"})),
		"for nobody":              sign(t, jose.RS256, key, "", claims(config{"aud": nil})),
		"other key":               sign(t, jose.RS256, other, "", claims(nil)),
		"public key as secret":    sign(t, jose.HS256, []byte(public), "", claims(nil)),
		"public key, trimmed":     sign(t, jose.HS256, []byte(strings.TrimSpace(public)), "", claims(nil)),
		"not signed":              {"Authorization": "Bearer " + unsigned},
		"nonsense":                {"Authorization": "Bearer abc"},
		"nothing":                 nil,
	} {
		status, _ := call(header, "")
		assert.Equal(t, 401, status, name)
	}

	secret := strings.Repeat("s", 32)
	call = serve(t, config{"method": "jwtkey", "jwtKey": secret})
	status, _ = call(sign(t, jose.HS256, []byte(secret), "", claims(nil)), "")
	assert.Equal(t, 200, status)
	status, _ = call(sign(t, jose.RS256, key, "", claims(nil)), "")
	assert.Equal(t, 401, status)
}

func TestTokensOfALoginService(t *testing.T) {
	first, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	second, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	var fetches atomic.Int32
	var down atomic.Bool
	down.Store(true)
	mux := http.NewServeMux()
	service := httptest.NewServer(mux)
	defer service.Close()
	mux.HandleFunc("/.well-known/openid-configuration", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(config{"issuer": service.URL, "jwks_uri": service.URL + "/keys"})
	})
	mux.HandleFunc("/keys", func(w http.ResponseWriter, r *http.Request) {
		fetches.Add(1)
		if down.Load() {
			w.WriteHeader(500)
			return
		}
		_ = json.NewEncoder(w).Encode(config{"keys": []any{
			jose.JSONWebKey{Key: &first.PublicKey, KeyID: "one", Use: "sig"},
			config{"kty": "future", "kid": "two"},
			jose.JSONWebKey{Key: &second.PublicKey, KeyID: "enc", Use: "enc"},
		}})
	})

	profile := config{"method": "jwt", "issuer": service.URL, "audience": "go-red"}
	ours := claims(config{"iss": service.URL})
	call := serve(t, profile)
	status, _ := call(sign(t, jose.ES256, first, "one", ours), "")
	assert.Equal(t, 503, status, "the service is down: nobody knows whether the token is good")

	down.Store(false)
	call = serve(t, profile)
	status, id := call(sign(t, jose.ES256, first, "one", ours), "")
	assert.Equal(t, 200, status)
	assert.Equal(t, "jwt", id.Method)

	before := fetches.Load()
	for range 5 {
		status, _ = call(sign(t, jose.ES256, second, "made-up", ours), "")
		assert.Equal(t, 401, status)
	}
	assert.Equal(t, before, fetches.Load(), "made-up keys do not become requests to the service")
	status, _ = call(sign(t, jose.ES256, second, "enc", ours), "")
	assert.Equal(t, 401, status, "a key for encryption signs nothing")
	status, _ = call(sign(t, jose.ES256, second, "one", ours), "")
	assert.Equal(t, 401, status)
	status, _ = call(sign(t, jose.ES256, first, "", ours), "")
	assert.Equal(t, 200, status, "a token without a key ID")

	assert.WithinDuration(t, time.Now().Add(time.Hour+time.Minute), id.Expires, 5*time.Second, "with the leeway of a minute")
}

// An open connection ends when the login service takes the key back.
func TestRecheck(t *testing.T) {
	key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	service := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(config{"keys": []any{jose.JSONWebKey{Key: &key.PublicKey, KeyID: "one"}}})
	}))
	defer service.Close()
	n := &httpauth.Node{}
	require.NoError(t, n.SetConfig(config{"method": "jwt", "issuer": "https://login.example", "jwksUrl": service.URL}))
	request := func(id string) *httpserver.Request {
		r := httptest.NewRequest("GET", "/x", nil)
		for k, v := range sign(t, jose.ES256, key, id, claims(nil)) {
			r.Header.Set(k, v)
		}
		return &httpserver.Request{Request: r}
	}
	assert.NoError(t, n.Recheck(t.Context(), request("one")))
	assert.Error(t, n.Recheck(t.Context(), request("withdrawn")))

	// Passwords and keys change with a deploy only, and signatures are too
	// old by now.
	n = &httpauth.Node{}
	require.NoError(t, n.SetConfig(config{"method": "basic", "users": "a:b"}))
	assert.NoError(t, n.Recheck(t.Context(), request("one")))
}

func TestSignatures(t *testing.T) {
	mac := func(text string) []byte {
		h := hmac.New(sha256.New, []byte("shared-0123456789"))
		h.Write([]byte(text))
		return h.Sum(nil)
	}
	call := serve(t, config{"method": "hmac", "secret": "shared-0123456789", "signatureHeader": "X-Hub-Signature-256"})
	for name, tt := range map[string]struct {
		signature, body string
		want            int
	}{
		"hex":           {hex.EncodeToString(mac("hello")), "hello", 200},
		"github":        {"sha256=" + hex.EncodeToString(mac("hello")), "hello", 200},
		"base64":        {base64.StdEncoding.EncodeToString(mac("hello")), "hello", 200},
		"other body":    {hex.EncodeToString(mac("hello")), "hello!", 401},
		"none":          {"", "hello", 401},
		"cut off":       {hex.EncodeToString(mac("hello"))[:10], "hello", 401},
		"only a prefix": {"sha256=", "hello", 401},
		"empty body":    {hex.EncodeToString(mac("")), "", 401},
	} {
		status, _ := call(map[string]string{"X-Hub-Signature-256": tt.signature}, tt.body)
		assert.Equal(t, tt.want, status, name)
	}

	call = serve(t, config{"method": "hmac", "secret": "shared-0123456789", "timestampHeader": "X-Time", "tolerance": 60.0})
	stamped := func(at time.Time, signed string) int {
		stamp := strconv.FormatInt(at.Unix(), 10)
		status, _ := call(map[string]string{"X-Time": stamp, "X-Signature": hex.EncodeToString(mac(signed + "hello"))}, "hello")
		return status
	}
	now := time.Now()
	assert.Equal(t, 200, stamped(now, strconv.FormatInt(now.Unix(), 10)+"."))
	assert.Equal(t, 401, stamped(now, ""), "the timestamp must be signed")
	old := now.Add(-2 * time.Minute)
	assert.Equal(t, 401, stamped(old, strconv.FormatInt(old.Unix(), 10)+"."), "a replay")
	assert.Equal(t, 401, stamped(now, strconv.FormatInt(old.Unix(), 10)+"."), "a replay with a new timestamp")
}

func TestSignatureOfTheWholeRequest(t *testing.T) {
	call := serve(t, config{"method": "hmac", "secret": "shared-0123456789", "signedContent": "request"})
	sign := func(text string) map[string]string {
		h := hmac.New(sha256.New, []byte("shared-0123456789"))
		h.Write([]byte(text))
		return map[string]string{"X-Signature": hex.EncodeToString(h.Sum(nil))}
	}
	for text, want := range map[string]int{"POST /x\nhello": 200, "hello": 401, "POST /y\nhello": 401, "POST /x?n=1\nhello": 401, "GET /x\nhello": 401} {
		status, _ := call(sign(text), "hello")
		assert.Equal(t, want, status, text)
	}
	assert.Error(t, (&httpauth.Node{}).SetConfig(config{"method": "hmac", "secret": "too short"}))
	assert.Error(t, (&httpauth.Node{}).SetConfig(config{"method": "hmac", "secret": "shared-0123456789", "signedContent": "all"}))
}

func TestTheRateLimitCountsWrongKeys(t *testing.T) {
	call := serve(t, config{"method": "apikey", "keys": "erp:0123456789abcdef", "rateLimit": 0.01})
	for range 10 {
		status, _ := call(map[string]string{"X-API-Key": "wrong"}, "")
		assert.Equal(t, 401, status)
	}
	status, _ := call(map[string]string{"X-API-Key": "0123456789abcdef"}, "")
	assert.Equal(t, 429, status)
}

// authority issues certificates for the TLS tests.
type authority struct {
	cert *x509.Certificate
	key  *ecdsa.PrivateKey
	pem  string
}

func newAuthority(t *testing.T) *authority {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	template := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "plant CA"}, NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour),
		IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	require.NoError(t, err)
	cert, _ := x509.ParseCertificate(der)
	return &authority{cert: cert, key: key, pem: string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}))}
}

func (a *authority) issue(t *testing.T, name string) (certPEM, keyPEM string) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	template := &x509.Certificate{SerialNumber: big.NewInt(time.Now().UnixNano()), Subject: pkix.Name{CommonName: name}, NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour),
		IPAddresses: []net.IP{net.IPv4(127, 0, 0, 1)}, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth, x509.ExtKeyUsageClientAuth}}
	der, err := x509.CreateCertificate(rand.Reader, template, a.cert, &key.PublicKey, a.key)
	require.NoError(t, err)
	keyDER, _ := x509.MarshalECPrivateKey(key)
	return string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})), string(pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER}))
}

func (a *authority) client(t *testing.T, serverCA *authority, name string) *http.Client {
	t.Helper()
	pool := x509.NewCertPool()
	pool.AddCert(serverCA.cert)
	c := &tls.Config{RootCAs: pool}
	if name != "" {
		cert, err := tls.X509KeyPair(first2(a.issue(t, name)))
		require.NoError(t, err)
		// Always sent, also if the server does not know the CA.
		c.GetClientCertificate = func(*tls.CertificateRequestInfo) (*tls.Certificate, error) { return &cert, nil }
	}
	return &http.Client{Transport: &http.Transport{TLSClientConfig: c, DisableKeepAlives: true}}
}

func first2(a, b string) ([]byte, []byte) { return []byte(a), []byte(b) }

func TestClientCertificates(t *testing.T) {
	ca, stranger := newAuthority(t), newAuthority(t)
	cert, key := ca.issue(t, "server")
	nodes := map[string]registry.Node{}
	getNode := func(id string) (registry.Node, bool) { n, ok := nodes[id]; return n, ok }
	add := func(id string, n registry.Node, c config) {
		require.NoError(t, n.SetConfig(c))
		nodes[id] = n
	}
	port := freePort(t)
	add("tls", &tlsconfig.Node{}, config{"certType": "pem", "cert": cert, "keyPem": key, "ca": ca.pem})
	add("open", &httplistener.Node{}, config{"port": float64(port), "address": "127.0.0.1", "tls": "tls", "clientCerts": "optional"})
	add("noask", &httplistener.Node{}, config{"port": float64(port), "address": "127.0.0.1", "tls": "tls"})
	add("plain", &httplistener.Node{}, config{"port": float64(port), "address": "127.0.0.1"})
	add("machines", &httpauth.Node{}, config{"method": "cert", "names": []interface{}{"press-07", "press-08"}, "roles": []interface{}{config{"name": "press-07", "roles": "state"}}})

	mount := func(listener string) (*httpserver.Mounted, error) {
		l, p, err := httpserver.Resolve(getNode, listener, "machines")
		require.NoError(t, err)
		return httpserver.Mount(httpserver.Endpoint{Method: "GET", Path: "/machines/:id/state", Listener: l, Profile: p, SubjectParam: "id", Roles: []string{"state"},
			Handler: func(w http.ResponseWriter, r *httpserver.Request) {
				_, _ = io.WriteString(w, r.Identity.Subject+" "+r.Identity.Claims["issuer"].(string))
			}})
	}
	for _, listener := range []string{"noask", "plain"} {
		_, err := mount(listener)
		assert.ErrorContains(t, err, "client certificate", listener)
	}
	m, err := mount("open")
	require.NoError(t, err)
	defer m.Unmount()

	// The same port with other TLS settings would change it for everyone.
	l, _, err := httpserver.Resolve(getNode, "plain", "")
	require.NoError(t, err)
	_, err = httpserver.Mount(httpserver.Endpoint{Method: "GET", Path: "/other", Listener: l})
	assert.ErrorContains(t, err, "other TLS settings")

	get := func(c *http.Client, path string) (int, string, error) {
		resp, err := c.Get("https://127.0.0.1:" + strconv.Itoa(port) + path)
		if err != nil {
			return 0, "", err
		}
		defer resp.Body.Close()
		body, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(body), nil
	}
	status, body, err := get(ca.client(t, ca, "press-07"), "/machines/press-07/state")
	require.NoError(t, err)
	assert.Equal(t, 200, status)
	assert.Equal(t, "press-07 CN=plant CA", body)
	for name, tt := range map[string]struct {
		client, path string
		want         int
	}{
		"another machine's path": {"press-07", "/machines/press-08/state", 403},
		"lacks the role":         {"press-08", "/machines/press-08/state", 403},
		"not on the list":        {"press-99", "/machines/press-99/state", 403},
		"no certificate":         {"", "/machines/press-07/state", 401},
	} {
		status, _, err := get(ca.client(t, ca, tt.client), tt.path)
		require.NoError(t, err)
		assert.Equal(t, tt.want, status, name)
	}
	_, _, err = get(stranger.client(t, ca, "press-07"), "/machines/press-07/state")
	assert.Error(t, err, "a certificate of another CA")
}

func TestKeyHeader(t *testing.T) {
	for want, c := range map[string]config{
		"X-API-Key": {"method": "apikey", "keys": "a:0123456789abcdef"},
		"X-Sig":     {"method": "hmac", "secret": "0123456789abcdef0123456789abcdef", "signatureHeader": "X-Sig"},
	} {
		n := &httpauth.Node{}
		require.NoError(t, n.SetConfig(c))
		assert.Equal(t, want, n.KeyHeader())
	}
}
