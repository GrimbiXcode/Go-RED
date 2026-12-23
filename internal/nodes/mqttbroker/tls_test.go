package mqttbroker

import (
	"crypto/tls"
	"net"
	"strings"
	"syscall"
	"testing"
	"time"

	mqtt "github.com/eclipse/paho.mqtt.golang"
	"github.com/eclipse/paho.mqtt.golang/packets"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/GrimbiXcode/Go-RED/internal/nodes/nodetest"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/tlsconfig"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

func material(t *testing.T, config map[string]any) registry.Node {
	t.Helper()
	n := &tlsconfig.Node{VerifyServerCert: true}
	require.NoError(t, n.SetConfig(config))
	return n
}

// The broker wants a client certificate, and its own is from a plant CA.
func TestNode_ConnectsWithItsOwnCertificate(t *testing.T) {
	ca, other := nodetest.NewAuthority(t, time.Time{}), nodetest.NewAuthority(t, time.Time{})
	server, client := ca.Issue(t, "broker", time.Time{}), ca.Issue(t, "press-07", time.Time{})
	stranger := other.Issue(t, "press-07", time.Time{})
	ln, err := tls.Listen("tcp", "127.0.0.1:0", &tls.Config{Certificates: []tls.Certificate{server.Pair}, ClientCAs: ca.Pool(), ClientAuth: tls.RequireAndVerifyClientCert})
	require.NoError(t, err)
	serve(t, ln)
	rt := nodetest.Nodes(map[string]registry.Node{
		"client":   material(t, map[string]any{"certType": "pem", "ca": ca.PEM, "cert": client.Cert, "keyPem": client.Key}),
		"stranger": material(t, map[string]any{"certType": "pem", "ca": ca.PEM, "cert": stranger.Cert, "keyPem": stranger.Key}),
		"ca":       material(t, map[string]any{"certType": "pem", "ca": ca.PEM}),
		"computer": material(t, map[string]any{}),
		"broken":   material(t, map[string]any{"certType": "pem", "ca": "nothing"}),
	})
	config := func(scheme, id string) map[string]any {
		return map[string]any{"url": scheme + "://" + ln.Addr().String(), "useTLS": true, "tls": id}
	}
	for _, scheme := range []string{"mqtts", "tcp", "mqtt"} {
		t.Run(scheme, func(t *testing.T) {
			n, h := openWith(t, rt, config(scheme, "client"))
			assert.Eventually(t, func() bool { c, _ := h.state(); return c }, 5*time.Second, 5*time.Millisecond)
			assert.NoError(t, n.Refused())
		})
	}
	for id, reason := range map[string]string{
		"stranger": "tls:", "ca": "certificate", "computer": "unknown authority", "": "unknown authority",
		"broken": "no valid certificates", "gone": "does not exist",
	} {
		t.Run("refused "+id, func(t *testing.T) {
			n, h := openWith(t, rt, config("mqtts", id))
			assert.Eventually(t, func() bool { _, f := h.state(); return len(f) > 0 }, 5*time.Second, 5*time.Millisecond)
			connected, failed := h.state()
			assert.False(t, connected)
			require.Len(t, failed, 1, "told once")
			assert.ErrorContains(t, failed[0], reason)
			assert.ErrorContains(t, n.Refused(), reason)
		})
	}
}

// "Use TLS" on a tcp:// address never talks to the broker in the clear.
func TestNode_UseTLSNeverFallsBack(t *testing.T) {
	for _, scheme := range []string{"tcp", "mqtt", "ws"} {
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		require.NoError(t, err)
		defer ln.Close()
		openWith(t, nil, map[string]any{"url": scheme + "://" + ln.Addr().String(), "useTLS": true, "insecureSkipVerify": true, "username": "u", "password": "p"})
		conn, err := ln.Accept()
		require.NoError(t, err)
		first := make([]byte, 2)
		_, err = conn.Read(first)
		require.NoError(t, err)
		assert.Equal(t, []byte{0x16, 0x03}, first, "%s: a TLS handshake", scheme)
		conn.Close()
	}
}

// A broker that is not there now is no failure the nodes have to be told of.
func TestNode_AbsentBrokerIsNotRefused(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	address := ln.Addr().String()
	require.NoError(t, ln.Close())
	n, h := openWith(t, nil, map[string]any{"url": "mqtts://" + address, "useTLS": true})
	time.Sleep(100 * time.Millisecond)
	_, failed := h.state()
	assert.Empty(t, failed)
	assert.NoError(t, n.Refused())
	assert.True(t, strings.HasPrefix(n.address(), "mqtts://"))
}

func TestNode_ForgetsARefusalWhenTheBrokerIsGone(t *testing.T) {
	n, h := &Node{}, &heard{}
	require.NoError(t, n.SetConfig(map[string]any{"url": "tcp://127.0.0.1:1"}))
	defer n.Close()
	h.connected = true
	defer n.Subscribe(Subscription{Filter: "a", Connected: func(c bool) { h.mu.Lock(); h.connected = c; h.mu.Unlock() }, Failed: func(err error) { h.mu.Lock(); h.failed = append(h.failed, err); h.mu.Unlock() }})()
	n.notify(nil, mqtt.ConnectionNotificationFailed{Reason: packets.ErrorRefusedNotAuthorised})
	assert.Error(t, n.Refused())
	n.notify(nil, mqtt.ConnectionNotificationFailed{Reason: &net.OpError{Op: "dial", Err: syscall.ECONNREFUSED}})
	assert.NoError(t, n.Refused())
	n.notify(nil, mqtt.ConnectionNotificationFailed{Reason: packets.ErrorRefusedNotAuthorised})
	_, failed := h.state()
	assert.Len(t, failed, 2, "told again")
}
