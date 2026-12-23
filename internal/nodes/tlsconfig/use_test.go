package tlsconfig

import (
	"context"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"io"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"software.sslmate.com/src/go-pkcs12"

	"github.com/GrimbiXcode/Go-RED/internal/hostguard"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/nodetest"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

func node(t *testing.T, config map[string]any) *Node {
	t.Helper()
	n := &Node{VerifyServerCert: true}
	require.NoError(t, n.SetConfig(config))
	return n
}

// peer listens with TLS and passes what it read from each client to got.
func peer(t *testing.T, config *tls.Config) (address string, got chan string) {
	t.Helper()
	ln, err := tls.Listen("tcp", "127.0.0.1:0", config)
	require.NoError(t, err)
	t.Cleanup(func() { _ = ln.Close() })
	got = make(chan string, 8)
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				defer conn.Close()
				data, err := io.ReadAll(conn)
				if err != nil {
					data = []byte("error")
				}
				got <- string(data)
			}()
		}
	}()
	return ln.Addr().String(), got
}

func TestDial(t *testing.T) {
	ca, other := nodetest.NewAuthority(t, time.Time{}), nodetest.NewAuthority(t, time.Time{})
	server, client := ca.Issue(t, "server", time.Time{}), ca.Issue(t, "client", time.Time{})
	stranger := other.Issue(t, "client", time.Time{})
	rt := nodetest.Nodes(map[string]registry.Node{
		"ca":       node(t, map[string]any{"certType": "pem", "ca": ca.PEM}),
		"client":   node(t, map[string]any{"certType": "pem", "ca": ca.PEM, "cert": client.Cert, "keyPem": client.Key}),
		"stranger": node(t, map[string]any{"certType": "pem", "ca": ca.PEM, "cert": stranger.Cert, "keyPem": stranger.Key}),
		"other":    node(t, map[string]any{"certType": "pem", "ca": other.PEM}),
		"computer": node(t, map[string]any{}),
	})
	for _, version := range []uint16{tls.VersionTLS12, tls.VersionTLS13} {
		open, _ := peer(t, &tls.Config{Certificates: []tls.Certificate{server.Pair}, MaxVersion: version})
		closed, got := peer(t, &tls.Config{Certificates: []tls.Certificate{server.Pair}, MaxVersion: version,
			ClientCAs: ca.Pool(), ClientAuth: tls.RequireAndVerifyClientCert})
		// send writes the way "tcp out" does.
		send := func(id, address string) error {
			conn, err := Dial(context.Background(), rt, id, net.Dialer{Timeout: 5 * time.Second}, address)
			if err != nil {
				return err
			}
			defer conn.Close()
			if _, err := conn.Write([]byte("hello")); err != nil {
				return err
			}
			return conn.(*Conn).Confirm()
		}
		assert.NoError(t, send("ca", open))
		for _, id := range []string{"other", "computer"} {
			assert.True(t, Failed(send(id, open)), id)
		}
		require.NoError(t, send("client", closed))
		assert.Equal(t, "hello", <-got)
		for _, id := range []string{"ca", "stranger"} {
			err := send(id, closed)
			assert.True(t, Failed(err), "%s: %v", id, err)
			assert.Equal(t, "error", <-got)
		}
	}

	t.Run("no TLS at the other end", func(t *testing.T) {
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		require.NoError(t, err)
		defer ln.Close()
		go func() {
			if conn, err := ln.Accept(); err == nil {
				_, _ = conn.Write([]byte("220 welcome\r\n"))
			}
		}()
		_, err = Dial(context.Background(), rt, "ca", net.Dialer{Timeout: 5 * time.Second}, ln.Addr().String())
		assert.True(t, Failed(err), "%v", err)
	})
	t.Run("hangs up", func(t *testing.T) {
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		require.NoError(t, err)
		defer ln.Close()
		go func() {
			if conn, err := ln.Accept(); err == nil {
				_, _ = conn.Read(make([]byte, 4096))
				_ = conn.Close()
			}
		}()
		_, err = Dial(context.Background(), rt, "ca", net.Dialer{Timeout: 5 * time.Second}, ln.Addr().String())
		assert.True(t, Failed(err), "%v", err)
		assert.ErrorContains(t, err, "may not use TLS")
	})
	t.Run("nobody there", func(t *testing.T) {
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		require.NoError(t, err)
		address := ln.Addr().String()
		ln.Close()
		_, err = Dial(context.Background(), rt, "ca", net.Dialer{}, address)
		require.Error(t, err)
		assert.False(t, Failed(err), "it may come back")
	})
	t.Run("unusable node", func(t *testing.T) {
		_, err := Dial(context.Background(), rt, "gone", net.Dialer{}, "127.0.0.1:1")
		assert.ErrorContains(t, err, "does not exist")
	})
	t.Run("not released", func(t *testing.T) {
		nodetest.Release(t, hostguard.Policy{Network: []string{"10.0.0.0/8"}})
		_, err := Dial(context.Background(), rt, "ca", net.Dialer{}, "127.0.0.1:1")
		assert.ErrorIs(t, err, hostguard.ErrTargetNotReleased)
	})
}

// A peer that accepts and says nothing must not hold the node up.
func TestDial_CancelledDuringHandshake(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	defer ln.Close()
	rt := nodetest.Nodes(map[string]registry.Node{"ca": node(t, map[string]any{})})
	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(20*time.Millisecond, cancel)
	begin := time.Now()
	_, err = Dial(ctx, rt, "ca", net.Dialer{}, ln.Addr().String())
	assert.ErrorIs(t, err, context.Canceled)
	_, err = Dial(context.Background(), rt, "ca", net.Dialer{Timeout: 20 * time.Millisecond}, ln.Addr().String())
	assert.ErrorIs(t, err, context.DeadlineExceeded)
	assert.Less(t, time.Since(begin), 2*time.Second)
}

func TestNode_TLSConfig_PKCS12(t *testing.T) {
	ca := nodetest.NewAuthority(t, time.Time{})
	own := ca.Issue(t, "press-07", time.Time{})
	leaf, err := x509.ParseCertificate(own.Pair.Certificate[0])
	require.NoError(t, err)
	dir := t.TempDir()
	nodetest.Release(t, hostguard.Policy{Files: []string{dir}})
	write := func(name string, data []byte, err error) string {
		require.NoError(t, err)
		file := filepath.Join(dir, name)
		require.NoError(t, os.WriteFile(file, data, 0o600))
		return file
	}
	files := map[string]string{}
	for name, encoder := range map[string]*pkcs12.Encoder{"modern": pkcs12.Modern, "legacy": pkcs12.LegacyDES} {
		data, err := encoder.WithRand(rand.Reader).Encode(own.Pair.PrivateKey, leaf, []*x509.Certificate{ca.Cert}, "geheim")
		files[name] = write(name+".p12", data, err)
	}
	for name, file := range files {
		n := node(t, map[string]any{"certType": "p12", "p12": file, "passphrase": "geheim"})
		cfg, err := n.TLSConfig()
		require.NoError(t, err, name)
		require.Len(t, cfg.Certificates, 1)
		assert.Len(t, cfg.Certificates[0].Certificate, 2, "sent with its chain")
		assert.True(t, cfg.RootCAs.Equal(ca.Pool()), name)

		_, err = node(t, map[string]any{"certType": "p12", "p12": file, "passphrase": "falsch"}).TLSConfig()
		assert.ErrorContains(t, err, "wrong passphrase", name)
		assert.NotContains(t, err.Error(), "falsch")
	}

	data, err := pkcs12.Modern.EncodeTrustStore([]*x509.Certificate{ca.Cert}, "geheim")
	cfg, err := node(t, map[string]any{"certType": "p12", "p12": write("trust.p12", data, err), "passphrase": "geheim"}).TLSConfig()
	require.NoError(t, err)
	assert.Empty(t, cfg.Certificates)
	assert.True(t, cfg.RootCAs.Equal(ca.Pool()))

	_, err = node(t, map[string]any{"certType": "p12", "p12": write("text.p12", []byte("no such format"), nil)}).TLSConfig()
	assert.Error(t, err)
	_, err = node(t, map[string]any{"certType": "p12", "p12": filepath.Join(t.TempDir(), "x.p12")}).TLSConfig()
	assert.ErrorIs(t, err, hostguard.ErrFileNotReleased)
	assert.Error(t, (&Node{}).SetConfig(map[string]any{"certType": "p12"}))
}

func TestNode_ShowsWhenCertificatesEnd(t *testing.T) {
	now := time.Now()
	day := func(days int) time.Time { return now.AddDate(0, 0, days) }
	ca := nodetest.NewAuthority(t, day(900))
	for name, c := range map[string]struct {
		config     map[string]any
		fill, text string
		watched    int
	}{
		"nothing":       {config: map[string]any{}},
		"long":          {inline(ca, ca.Issue(t, "a", day(400))), "green", "certificate valid until " + day(400).UTC().Format(time.DateOnly), 2},
		"soon":          {inline(ca, ca.Issue(t, "a", day(20))), "yellow", "certificate expires on " + day(20).UTC().Format(time.DateOnly), 2},
		"over":          {inline(ca, ca.Issue(t, "a", day(-2))), "red", "certificate expired on " + day(-2).UTC().Format(time.DateOnly), 2},
		"CA soon":       {map[string]any{"certType": "pem", "ca": nodetest.NewAuthority(t, day(3)).PEM}, "yellow", "CA expires on " + day(3).UTC().Format(time.DateOnly), 1},
		"CA renewed":    {map[string]any{"certType": "pem", "ca": nodetest.NewAuthority(t, day(3)).PEM + ca.PEM}, "green", "CA valid until " + day(900).UTC().Format(time.DateOnly), 1},
		"not readable":  {map[string]any{"certType": "files", "ca": "/nowhere/ca.pem"}, "red", "certificates cannot be read", 0},
		"no passphrase": {map[string]any{"certType": "pem", "keyPem": "-----BEGIN ENCRYPTED PRIVATE KEY-----"}, "red", "certificates cannot be read", 0},
	} {
		t.Run(name, func(t *testing.T) {
			seen, bus := make(chan registry.NodeStatusEvent, 4), registry.NewEventBus()
			bus.OnStatus(func(ev registry.NodeStatusEvent) { seen <- ev })
			rt := registry.NewNodeRuntime(registry.RuntimeOptions{FlowID: "f", NodeID: "n", Events: bus})
			n := node(t, c.config)
			require.NoError(t, n.Open(rt))
			assert.Len(t, Expiries(), c.watched)
			require.NoError(t, n.Close())
			require.NoError(t, n.Close())
			assert.Empty(t, Expiries())
			n.check(rt, now)
			assert.Empty(t, Expiries(), "a check that was under way changes nothing")
			if c.fill == "" {
				assert.Empty(t, seen)
				return
			}
			require.Len(t, seen, 1)
			status := (<-seen).Status
			assert.Equal(t, c.fill, status.Fill)
			assert.Equal(t, c.text, status.Text)
		})
	}
}

func inline(ca *nodetest.Authority, own nodetest.Issued) map[string]any {
	return map[string]any{"certType": "pem", "ca": ca.PEM, "cert": own.Cert, "keyPem": own.Key}
}
