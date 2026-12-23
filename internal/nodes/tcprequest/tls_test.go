package tcprequest

import (
	"crypto/tls"
	"io"
	"net"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/GrimbiXcode/Go-RED/internal/nodes/nodetest"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/tlsconfig"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

func TestNode_Receive_WithTLS(t *testing.T) {
	ca := nodetest.NewAuthority(t, time.Time{})
	server, own := ca.Issue(t, "s", time.Time{}), ca.Issue(t, "c", time.Time{})
	ln, err := tls.Listen("tcp", "127.0.0.1:0", &tls.Config{Certificates: []tls.Certificate{server.Pair}, ClientCAs: ca.Pool(), ClientAuth: tls.RequireAndVerifyClientCert})
	require.NoError(t, err)
	defer ln.Close()
	got := make(chan string, 4)
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				defer conn.Close()
				if data, err := io.ReadAll(conn); err == nil {
					got <- string(data)
					_, _ = conn.Write(append([]byte("echo:"), data...))
				}
			}()
		}
	}()
	material := func(config map[string]any) registry.Node {
		config["certType"] = "pem"
		n := &tlsconfig.Node{VerifyServerCert: true}
		require.NoError(t, n.SetConfig(config))
		return n
	}
	ctx := nodetest.Context(nodetest.Nodes(map[string]registry.Node{
		"own":   material(map[string]any{"ca": ca.PEM, "cert": own.Cert, "keyPem": own.Key}),
		"ca":    material(map[string]any{"ca": ca.PEM}),
		"trust": material(map[string]any{}),
	}))
	node := func(id string) *Node {
		n := &Node{}
		require.NoError(t, n.SetConfig(map[string]any{"host": "127.0.0.1", "port": float64(ln.Addr().(*net.TCPAddr).Port), "datatype": "utf8", "tls": id}))
		return n
	}
	out, err := nodetest.Single(t, ctx, node("own"), registry.Msg{"payload": "hello"})
	require.NoError(t, err)
	assert.Equal(t, "echo:hello", out["payload"])
	assert.Equal(t, "hello", <-got)
	for _, id := range []string{"ca", "trust", "gone"} {
		sent, err := nodetest.Run(ctx, node(id), registry.Msg{"payload": "hello"})
		assert.Error(t, err, id)
		assert.Zero(t, sent.Len(), id)
	}
	assert.Empty(t, got)
}
