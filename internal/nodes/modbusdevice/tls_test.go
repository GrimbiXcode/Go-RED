package modbusdevice

import (
	"context"
	"crypto/tls"
	"io"
	"net"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/GrimbiXcode/Go-RED/internal/modbus"
	"github.com/GrimbiXcode/Go-RED/internal/modbus/modbustest"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/nodetest"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/tlsconfig"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

// Modbus/TCP Security: both ends show a certificate.
func TestEncryptedConnection(t *testing.T) {
	d := modbustest.New(t, false)
	d.Set(modbus.Holding, 0, 7)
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
			go func() {
				defer conn.Close()
				if conn.(*tls.Conn).Handshake() != nil {
					return
				}
				device, err := net.Dial("tcp", d.Address())
				if err != nil {
					return
				}
				defer device.Close()
				go func() { _, _ = io.Copy(device, conn); _ = device.Close() }()
				_, _ = io.Copy(conn, device)
			}()
		}
	}()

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
	read := func(id string) ([]byte, error) {
		n := &Node{}
		require.NoError(t, n.SetConfig(map[string]any{"host": "127.0.0.1", "port": float64(ln.Addr().(*net.TCPAddr).Port), "tls": id, "retries": 0.0}))
		require.NoError(t, n.Open(rt))
		defer n.Close()
		data, _, err := n.ReadRange(context.Background(), Range{Area: modbus.Holding, Count: 1})
		return data, err
	}
	data, err := read("own")
	require.NoError(t, err)
	assert.Equal(t, []byte{0, 7}, data)
	for _, id := range []string{"ca", "gone"} {
		_, err := read(id)
		assert.Error(t, err, id)
	}
	assert.Len(t, d.Requests(), 1)
}
