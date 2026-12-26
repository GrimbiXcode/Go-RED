package tcpin

import (
	"crypto/tls"
	"io"
	"net"
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/GrimbiXcode/Go-RED/internal/nodes/nodetest"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/tlsconfig"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

func material(t *testing.T, config map[string]any) registry.Node {
	t.Helper()
	config["certType"] = "pem"
	n := &tlsconfig.Node{VerifyServerCert: true}
	require.NoError(t, n.SetConfig(config))
	return n
}

func start(t *testing.T, rt *registry.NodeRuntime, config map[string]any, out registry.Output) (*Node, func()) {
	t.Helper()
	n := &Node{}
	require.NoError(t, n.SetConfig(config))
	return n, nodetest.Start(t, n, rt, out)
}

func TestNode_ServerWithTLS(t *testing.T) {
	ca, other := nodetest.NewAuthority(t, time.Time{}), nodetest.NewAuthority(t, time.Time{})
	server, client, stranger := ca.Issue(t, "s", time.Time{}), ca.Issue(t, "c", time.Time{}), other.Issue(t, "c", time.Time{})
	rt := nodetest.Nodes(map[string]registry.Node{"tls": material(t, map[string]any{"ca": ca.PEM, "cert": server.Cert, "keyPem": server.Key})})
	port := freePort(t)
	address := net.JoinHostPort("127.0.0.1", strconv.Itoa(port))
	received := make(chanOutput, 4)
	_, stop := start(t, rt, map[string]any{"server": true, "port": float64(port), "datatype": "utf8", "tls": "tls", "clientCerts": "required"}, received)

	// One that never begins the handshake keeps nobody else out.
	var silent net.Conn
	require.Eventually(t, func() bool {
		var err error
		silent, err = net.Dial("tcp", address)
		return err == nil
	}, 2*time.Second, 5*time.Millisecond)
	defer silent.Close()

	send := func(certificates ...tls.Certificate) error {
		conn, err := tls.Dial("tcp", address, &tls.Config{RootCAs: ca.Pool(), GetClientCertificate: func(*tls.CertificateRequestInfo) (*tls.Certificate, error) {
			if len(certificates) == 0 {
				return &tls.Certificate{}, nil
			}
			return &certificates[0], nil
		}})
		if err != nil {
			return err
		}
		defer conn.Close()
		_, _ = conn.Write([]byte("hello"))
		_ = conn.CloseWrite()
		_, err = io.ReadAll(conn)
		return err
	}
	assert.Error(t, send())
	assert.Error(t, send(stranger.Pair))
	plain, err := net.Dial("tcp", address)
	require.NoError(t, err)
	_, _ = plain.Write([]byte("hello, in the clear\n"))
	_, _ = io.ReadAll(plain)
	assert.Empty(t, received, "only who has a certificate can send")
	require.NoError(t, send(client.Pair))
	select {
	case msg := <-received:
		assert.Equal(t, "hello", msg["payload"])
	case <-time.After(2 * time.Second):
		t.Fatal("nothing arrived")
	}

	begin := time.Now()
	stop() // with the silent client still there
	assert.Less(t, time.Since(begin), time.Second)
}

func TestNode_ClientWithTLS(t *testing.T) {
	ca := nodetest.NewAuthority(t, time.Time{})
	server, own := ca.Issue(t, "s", time.Time{}), ca.Issue(t, "c", time.Time{})
	ln, err := tls.Listen("tcp", "127.0.0.1:0", &tls.Config{Certificates: []tls.Certificate{server.Pair}, ClientCAs: ca.Pool(), ClientAuth: tls.RequireAndVerifyClientCert})
	require.NoError(t, err)
	defer ln.Close()
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func() { _, _ = conn.Write([]byte("line 1\nline 2\n")); _ = conn.Close() }()
		}
	}()
	rt := nodetest.Nodes(map[string]registry.Node{
		"own": material(t, map[string]any{"ca": ca.PEM, "cert": own.Cert, "keyPem": own.Key}),
		"ca":  material(t, map[string]any{"ca": ca.PEM}),
	})
	config := func(id string) map[string]any {
		return map[string]any{"server": false, "host": "127.0.0.1", "port": float64(ln.Addr().(*net.TCPAddr).Port), "datatype": "utf8", "split": "line", "tls": id}
	}
	received := make(chanOutput, 2)
	start(t, rt, config("own"), received)
	for _, want := range []string{"line 1", "line 2"} {
		select {
		case msg := <-received:
			assert.Equal(t, want, msg["payload"])
		case <-time.After(2 * time.Second):
			t.Fatal("nothing arrived")
		}
	}

	errs := make(chan error, 1)
	refused := registry.NewNodeRuntime(registry.RuntimeOptions{NodeID: "n", GetNode: rt.GetNode, Error: func(err error, _ registry.Msg) { errs <- err }})
	start(t, refused, config("ca"), received)
	assert.ErrorContains(t, next(t, errs), "certificate", "the server's refusal is told")
}

func TestNode_TLSConfiguration(t *testing.T) {
	assert.Error(t, (&Node{}).SetConfig(map[string]any{"server": true, "port": 9000.0, "clientCerts": "required"}), "without TLS nobody would check")
	assert.Error(t, (&Node{}).SetConfig(map[string]any{"server": true, "port": 9000.0, "tls": "x", "clientCerts": "maybe"}))
	n := &Node{}
	require.NoError(t, n.SetConfig(map[string]any{"server": true, "port": 9000.0, "tls": "x", "clientCerts": "off"}))
	assert.ErrorContains(t, n.Start(nodetest.Context(nodetest.Nodes(nil)), nil), "does not exist")
	rt := nodetest.Nodes(map[string]registry.Node{"x": material(t, map[string]any{})})
	assert.ErrorContains(t, n.Start(nodetest.Context(rt), nil), "certificate")
}
