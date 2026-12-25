package influxconnection

import (
	"context"
	"crypto/tls"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/GrimbiXcode/Go-RED/internal/hostguard"
	"github.com/GrimbiXcode/Go-RED/internal/influx"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/nodetest"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

func connection(t *testing.T, config map[string]any) *Node {
	n := &Node{}
	require.NoError(t, n.SetConfig(config))
	require.NoError(t, n.Open(registry.NewNodeRuntime(registry.RuntimeOptions{})))
	t.Cleanup(func() { _ = n.Close() })
	return n
}

func TestSetConfig(t *testing.T) {
	for _, config := range []map[string]any{
		{}, {"url": "influx:8086", "org": "o", "database": "d"}, {"url": "ftp://x", "org": "o", "database": "d"}, {"url": "http://", "org": "o", "database": "d"},
		{"url": "http://u:p@x", "org": "o", "database": "d"}, {"url": "http://x?db=y", "org": "o", "database": "d"}, {"url": "http://x\x00", "org": "o", "database": "d"},
		{"url": "http://x", "org": "o"}, {"url": "http://x", "database": "d"}, {"version": "3", "url": "http://x", "database": "a b"}, {"version": "4", "url": "http://x", "database": "d"},
	} {
		assert.Error(t, (&Node{}).SetConfig(config), "%v", config)
	}
	for _, config := range []map[string]any{
		{"version": "1", "url": "http://x:8086", "database": "a b"}, {"url": "https://x/influx", "org": "o", "database": "d"}, {"version": "3", "url": "http://x", "database": "a-b_1"},
	} {
		assert.NoError(t, (&Node{}).SetConfig(config), "%v", config)
	}
}

func TestShort(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	n := connection(t, map[string]any{"version": "3", "url": "http://127.0.0.1:1", "database": "d", "token": "topsecret"})
	err := n.Write(ctx, "m f=1 1")
	assert.Equal(t, "not connected", Short(err), "%v", err)
	assert.NotContains(t, err.Error(), "topsecret")

	s := httptest.NewTLSServer(http.NotFoundHandler())
	defer s.Close()
	s.TLS.MinVersion = tls.VersionTLS12
	n = connection(t, map[string]any{"version": "3", "url": s.URL, "database": "d"})
	_, err = n.Query(ctx, influx.Query{Language: influx.SQL, Text: "x"})
	assert.Equal(t, "TLS failed", Short(err), "%v", err)
	assert.Nil(t, n.transport, "the next request reads the certificates again")

	for want, err := range map[string]error{"": nil, "login refused": &influx.Error{Status: 401}, "refused by the database": &influx.Error{Status: 400}, "error": &influx.Error{Status: 404}, "timeout": context.DeadlineExceeded} {
		assert.Equal(t, want, Short(err))
	}
	assert.Equal(t, "error", Short(errors.New("x")))
}

func TestTargetNotReleased(t *testing.T) {
	nodetest.Release(t, hostguard.Policy{Network: []string{"192.0.2.0/24"}})
	n := connection(t, map[string]any{"version": "3", "url": "http://127.0.0.1:1", "database": "d"})
	assert.ErrorIs(t, n.Write(context.Background(), "m f=1 1"), hostguard.ErrTargetNotReleased)
}
