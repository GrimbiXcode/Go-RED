package httplogin

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/GrimbiXcode/Go-RED/internal/hostguard"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/nodetest"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

func TestConfig(t *testing.T) {
	for name, c := range map[string]struct {
		config map[string]any
		header string
		value  string
	}{
		"basic":  {map[string]any{"method": "basic", "user": "Aladdin", "password": "open sesame"}, "Authorization", "Basic QWxhZGRpbjpvcGVuIHNlc2FtZQ=="},
		"bearer": {map[string]any{"method": "bearer", "token": "tok"}, "Authorization", "Bearer tok"},
		"key":    {map[string]any{"key": "k"}, "X-API-Key", "k"},
		"named":  {map[string]any{"method": "apikey", "key": "k", "keyName": "X-Erp"}, "X-Erp", "k"},
	} {
		n := &Node{}
		require.NoError(t, n.SetConfig(c.config), name)
		req, _ := http.NewRequest("GET", "http://erp/", nil)
		require.NoError(t, n.Login().Authorize(context.Background(), req), name)
		assert.Equal(t, c.value, req.Header.Get(c.header), name)
	}
	n := &Node{}
	require.NoError(t, n.SetConfig(map[string]any{"method": "apikey", "key": "k", "keyIn": "query", "keyName": "key", "hosts": []any{"erp", " "}}))
	req, _ := http.NewRequest("GET", "http://erp/", nil)
	require.NoError(t, n.Login().Authorize(context.Background(), req))
	assert.Equal(t, "key=k", req.URL.RawQuery)
	req, _ = http.NewRequest("GET", "http://other/", nil)
	assert.Error(t, n.Login().Authorize(context.Background(), req))

	for _, bad := range []map[string]any{{}, {"method": "none"}, {"key": "k", "keyName": ""}, {"method": "oauth2", "clientId": "i", "clientSecret": "s", "tokenUrl": "http://login.example"}} {
		assert.Error(t, (&Node{}).SetConfig(bad))
	}
	meta, err := registry.GetGlobalRegistry().GetMetadata("http-login")
	require.NoError(t, err)
	assert.ElementsMatch(t, []string{"password", "token", "key", "clientSecret"}, meta.SecretFields())
}

func TestTokenServiceNotReleasedShowsOnTheNode(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	defer srv.Close()
	nodetest.Release(t, hostguard.Policy{Network: []string{"10.0.0.1"}})
	var status []string
	rt := registry.NewNodeRuntime(registry.RuntimeOptions{NodeID: "n", Events: registry.NewEventBus()})
	rt.OnStatus(func(e registry.NodeStatusEvent) { status = append(status, e.Status.Text) })
	n := &Node{}
	require.NoError(t, n.SetConfig(map[string]any{"method": "oauth2", "tokenUrl": srv.URL, "clientId": "i", "clientSecret": "s"}))
	require.NoError(t, n.Open(rt))
	assert.Equal(t, []string{"address not released on the server"}, status)
	req, _ := http.NewRequest("GET", "http://erp/", nil)
	assert.ErrorIs(t, n.Login().Authorize(context.Background(), req), hostguard.ErrTargetNotReleased)
}
