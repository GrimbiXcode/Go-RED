package websocketclient

import (
	"crypto/tls"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/GrimbiXcode/Go-RED/internal/nodes/nodetest"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/tlsconfig"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

func TestNode_ConnectsWithItsOwnCertificate(t *testing.T) {
	ca := nodetest.NewAuthority(t, time.Time{})
	server, own := ca.Issue(t, "s", time.Time{}), ca.Issue(t, "c", time.Time{})
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if conn, err := testUpgrader.Upgrade(w, r, nil); err == nil {
			defer conn.Close()
			_, _, _ = conn.ReadMessage()
		}
	}))
	srv.TLS = &tls.Config{Certificates: []tls.Certificate{server.Pair}, ClientCAs: ca.Pool(), ClientAuth: tls.RequireAndVerifyClientCert}
	srv.StartTLS()
	defer srv.Close()

	material := func(config map[string]any) registry.Node {
		config["certType"] = "pem"
		n := &tlsconfig.Node{VerifyServerCert: true}
		require.NoError(t, n.SetConfig(config))
		return n
	}
	rt := nodetest.Nodes(map[string]registry.Node{
		"own": material(map[string]any{"ca": ca.PEM, "cert": own.Cert, "keyPem": own.Key}),
		"ca":  material(map[string]any{"ca": ca.PEM}),
	})
	open := func(id string) *Node {
		n := &Node{}
		require.NoError(t, n.SetConfig(map[string]any{"url": "wss" + strings.TrimPrefix(srv.URL, "https"), "tls": id}))
		require.NoError(t, n.Open(rt))
		t.Cleanup(func() { _ = n.Close() })
		return n
	}
	n := open("own")
	require.Eventually(t, func() bool { return n.Send([]byte("hi"), true) == nil }, 2*time.Second, 5*time.Millisecond)
	for _, id := range []string{"ca", "", "gone"} {
		n := open(id)
		require.Eventually(t, func() bool { return n.Refused() != nil }, 2*time.Second, 5*time.Millisecond, id)
		assert.ErrorIs(t, n.Send([]byte("hi"), true), n.Refused())
	}
}
