package httplistener

import (
	"net/netip"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

func none(string) (registry.Node, bool) { return nil, false }

func TestSetConfig(t *testing.T) {
	n := &Node{}
	require.NoError(t, n.SetConfig(map[string]interface{}{
		"port": 8443.0, "address": " 127.0.0.1 ", "basePath": "api/", "origins": []interface{}{"https://a.example", " "},
		"trustedProxies": []interface{}{"10.0.0.5", "10.1.2.3/16"}, "maxBodyMB": 0.5, "readTimeout": 5.0,
	}))
	l, err := n.HTTPListener(none)
	require.NoError(t, err)
	assert.Equal(t, "127.0.0.1", l.Address)
	assert.Equal(t, "/api", l.BasePath)
	assert.Equal(t, []string{"https://a.example"}, l.AllowedOrigins)
	assert.Equal(t, []netip.Prefix{netip.MustParsePrefix("10.0.0.5/32"), netip.MustParsePrefix("10.1.0.0/16")}, l.TrustedProxies)
	assert.EqualValues(t, 512<<10, l.MaxBodyBytes)
	assert.Equal(t, 5*time.Second, l.ReadTimeout)
	assert.Nil(t, l.TLS)

	for name, c := range map[string]map[string]interface{}{
		"no port":              {},
		"port":                 {"port": 70000.0},
		"origin":               {"port": 1.0, "origins": []interface{}{"a.example/path"}},
		"proxy":                {"port": 1.0, "trustedProxies": []interface{}{"proxy"}},
		"base path":            {"port": 1.0, "basePath": "/a/*"},
		"address":              {"port": 1.0, "address": "http://x"},
		"client certs, no TLS": {"port": 1.0, "clientCerts": "required"},
		"unknown client certs": {"port": 1.0, "tls": "t", "clientCerts": "maybe"},
		"negative limit":       {"port": 1.0, "maxBodyMB": -1.0},
	} {
		assert.Error(t, (&Node{}).SetConfig(c), name)
	}
}

// A listener whose TLS configuration is gone must not serve without it.
func TestMissingTLSIsAnError(t *testing.T) {
	n := &Node{}
	require.NoError(t, n.SetConfig(map[string]interface{}{"port": 8443.0, "tls": "gone"}))
	_, err := n.HTTPListener(none)
	assert.ErrorContains(t, err, "gone")
}
