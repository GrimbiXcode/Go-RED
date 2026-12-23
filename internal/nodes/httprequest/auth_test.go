package httprequest

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/GrimbiXcode/Go-RED/internal/nodes/httpclient"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/nodetest"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
	"github.com/GrimbiXcode/Go-RED/internal/typedvalue"
)

func authNode(url, authType, user, password string) *Node {
	return &Node{Url: typedvalue.Value{Type: typedvalue.TypeString, Value: url}, Method: "POST", AuthType: authType, User: user, Password: password}
}

func TestNode_BasicAndBearerAuth(t *testing.T) {
	var got string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r.Header.Get("Authorization")
	}))
	defer srv.Close()

	_, err := nodetest.Single(t, context.Background(), authNode(srv.URL, httpclient.MethodBasic, "Aladdin", "open sesame"), registry.Msg{})
	require.NoError(t, err)
	assert.Equal(t, "Basic QWxhZGRpbjpvcGVuIHNlc2FtZQ==", got)

	_, err = nodetest.Single(t, context.Background(), authNode(srv.URL, httpclient.MethodBearer, "", "tok"), registry.Msg{})
	require.NoError(t, err)
	assert.Equal(t, "Bearer tok", got)

	_, err = nodetest.Single(t, context.Background(), authNode(srv.URL, httpclient.MethodNone, "u", "p"), registry.Msg{})
	require.NoError(t, err)
	assert.Empty(t, got)
}

func TestNode_DigestAuthAnswersTheChallenge(t *testing.T) {
	var bodies []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		bodies = append(bodies, string(raw))
		if !strings.HasPrefix(r.Header.Get("Authorization"), `Digest username="user", realm="r"`) {
			w.Header().Set("WWW-Authenticate", `Digest realm="r", qop="auth", nonce="abc"`)
			w.WriteHeader(http.StatusUnauthorized)
		}
	}))
	defer srv.Close()
	out, err := nodetest.Single(t, context.Background(), authNode(srv.URL, httpclient.MethodDigest, "user", "pw"), registry.Msg{"payload": "data"})
	require.NoError(t, err)
	assert.Equal(t, float64(200), out["statusCode"])
	assert.Equal(t, []string{"data", "data"}, bodies, "the retry sends the body again")
}

func TestNode_AuthConfig(t *testing.T) {
	n := &Node{}
	require.NoError(t, n.SetConfig(map[string]interface{}{
		"url": map[string]interface{}{"type": "str", "value": "http://x"}, "authType": "digest", "user": "u", "password": "p",
	}))
	assert.Equal(t, httpclient.MethodDigest, n.AuthType)
	assert.Equal(t, "u", n.User)
	assert.Equal(t, "p", n.Password)
	assert.Error(t, n.SetConfig(map[string]interface{}{"url": map[string]interface{}{"type": "str", "value": "http://x"}, "authType": "ntlm"}))

	meta, err := registry.GetGlobalRegistry().GetMetadata("http request")
	require.NoError(t, err)
	assert.Equal(t, []string{"password"}, meta.SecretFields())
}
