package httpclient

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestDigestAuthorizationRFC2617Example(t *testing.T) {
	challenge := parseAuthParams(`realm="testrealm@host.com", qop="auth,auth-int", nonce="dcd98b7102dd2f0e8b11d0f600bfb0c093", opaque="5ccc069c403ebaf9f0171e9517f40e41"`)
	got, err := digestAuthorization(challenge, "Mufasa", "Circle Of Life", "GET", "/dir/index.html", "0a4f113b")
	require.NoError(t, err)
	assert.Contains(t, got, `response="6629fae49393a05397450978507c4ef1"`)
	assert.Contains(t, got, `opaque="5ccc069c403ebaf9f0171e9517f40e41"`)
	assert.True(t, strings.HasPrefix(got, "Digest "))
}

func TestParseAuthParams(t *testing.T) {
	assert.Equal(t, map[string]string{"realm": `a "b", c`, "algorithm": "SHA-256", "nonce": "n"},
		parseAuthParams(`realm="a \"b\", c", algorithm=SHA-256 ,nonce="n"`))
}

func TestDigestAuthorizationRefusesUnknown(t *testing.T) {
	_, err := digestAuthorization(map[string]string{"algorithm": "SHA-512-256"}, "u", "p", "GET", "/", "c")
	assert.Error(t, err)
	_, err = digestAuthorization(map[string]string{"qop": "auth-int"}, "u", "p", "GET", "/", "c")
	assert.Error(t, err)
}

func TestLogin_DigestAnswersTheChallenge(t *testing.T) {
	for _, algorithm := range []string{"MD5", "SHA-256", "MD5-sess"} {
		t.Run(algorithm, func(t *testing.T) {
			var requests int
			var body string
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				requests++
				raw, _ := io.ReadAll(r.Body)
				auth := r.Header.Get("Authorization")
				if auth == "" {
					w.Header().Set("WWW-Authenticate", `Digest realm="r", qop="auth", nonce="abc", opaque="o", algorithm=`+algorithm)
					w.WriteHeader(http.StatusUnauthorized)
					return
				}
				p := parseAuthParams(strings.TrimPrefix(auth, "Digest "))
				want, err := digestAuthorization(map[string]string{"realm": "r", "qop": "auth", "nonce": "abc", "opaque": "o", "algorithm": algorithm},
					"user", "pw", r.Method, r.URL.RequestURI(), p["cnonce"])
				if err != nil || want != auth || p["uri"] != "/path?q=1" {
					w.WriteHeader(http.StatusForbidden)
					return
				}
				body = string(raw)
				_, _ = w.Write([]byte("ok"))
			}))
			defer srv.Close()

			l := &Login{Method: MethodDigest, User: "user", Secret: "pw"}
			req, err := http.NewRequest("POST", srv.URL+"/path?q=1", strings.NewReader("data"))
			require.NoError(t, err)
			require.NoError(t, l.Authorize(context.Background(), req))
			resp, err := http.DefaultClient.Do(req)
			require.NoError(t, err)
			resp.Body.Close()
			again, err := l.Answer(context.Background(), req, resp)
			require.NoError(t, err)
			require.NotNil(t, again)
			resp, err = http.DefaultClient.Do(again)
			require.NoError(t, err)
			resp.Body.Close()
			assert.Equal(t, 200, resp.StatusCode)
			assert.Equal(t, 2, requests)
			assert.Equal(t, "data", body, "the retry sends the body again")
		})
	}
}
