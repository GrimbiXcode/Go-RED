package mqttbroker

import (
	"crypto/tls"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	mqtt "github.com/eclipse/paho.mqtt.golang"
	"github.com/eclipse/paho.mqtt.golang/packets"
	"github.com/gorilla/websocket"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/GrimbiXcode/Go-RED/internal/hostguard"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/nodetest"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

// answer is a broker that accepts whoever connects and sends one message in
// two halves.
func answer(conn io.ReadWriteCloser) {
	defer conn.Close()
	if _, err := packets.ReadPacket(conn); err != nil {
		return
	}
	_ = packets.NewControlPacket(packets.Connack).Write(conn)
	msg := packets.NewControlPacket(packets.Publish).(*packets.PublishPacket)
	msg.TopicName, msg.Payload = "greeting", []byte("hello")
	var raw strings.Builder
	_ = msg.Write(&raw)
	_, _ = io.WriteString(conn, raw.String()[:5])
	_, _ = io.WriteString(conn, raw.String()[5:])
	for {
		if _, err := packets.ReadPacket(conn); err != nil {
			return
		}
	}
}

func serve(t *testing.T, ln net.Listener) {
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go answer(conn)
		}
	}()
}

// brokers starts one broker for each kind of connection and returns their
// addresses.
func brokers(t *testing.T) map[string]string {
	t.Helper()
	upgrade := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		u := websocket.Upgrader{Subprotocols: []string{"mqtt"}}
		if ws, err := u.Upgrade(w, r, nil); err == nil {
			answer(&websocketConn{Conn: ws})
		}
	})
	ws, wss := httptest.NewServer(upgrade), httptest.NewTLSServer(upgrade)
	t.Cleanup(ws.Close)
	t.Cleanup(wss.Close)

	plain, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	serve(t, plain)
	secure, err := tls.Listen("tcp", "127.0.0.1:0", &tls.Config{Certificates: wss.TLS.Certificates})
	require.NoError(t, err)
	serve(t, secure)
	file := filepath.Join(t.TempDir(), "s")
	socket, err := net.Listen("unix", file)
	require.NoError(t, err)
	serve(t, socket)
	return map[string]string{
		"tcp":  "tcp://" + plain.Addr().String(),
		"ssl":  "ssl://" + secure.Addr().String(),
		"ws":   "ws" + strings.TrimPrefix(ws.URL, "http"),
		"wss":  "wss" + strings.TrimPrefix(wss.URL, "https"),
		"unix": "unix://" + file,
	}
}

// heard is what a node told its subscriber.
type heard struct {
	mu        sync.Mutex
	connected bool
	failed    []error
	got       string
}

func (h *heard) state() (bool, []error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.connected, h.failed
}

func open(t *testing.T, url string) (*Node, *heard) {
	t.Helper()
	secure := strings.HasPrefix(url, "ssl:") || strings.HasPrefix(url, "wss:")
	return openWith(t, nil, map[string]any{"url": url, "useTLS": secure, "insecureSkipVerify": true})
}

func openWith(t *testing.T, rt *registry.NodeRuntime, config map[string]any) (*Node, *heard) {
	t.Helper()
	n, h := &Node{}, &heard{}
	require.NoError(t, n.SetConfig(config))
	t.Cleanup(func() { _ = n.Close() })
	t.Cleanup(n.Subscribe(Subscription{
		Filter:    "greeting",
		Message:   func(m mqtt.Message) { h.mu.Lock(); h.got += string(m.Payload()); h.mu.Unlock() },
		Connected: func(c bool) { h.mu.Lock(); h.connected = c; h.mu.Unlock() },
		Failed:    func(err error) { h.mu.Lock(); h.failed = append(h.failed, err); h.mu.Unlock() },
	}))
	require.NoError(t, n.Open(rt))
	return n, h
}

func TestNode_ConnectsByEveryProtocol(t *testing.T) {
	for kind, url := range brokers(t) {
		t.Run(kind, func(t *testing.T) {
			t.Parallel()
			n, h := open(t, url)
			assert.Eventually(t, func() bool {
				h.mu.Lock()
				defer h.mu.Unlock()
				return h.connected && h.got == "hello"
			}, 5*time.Second, 5*time.Millisecond)
			assert.NoError(t, n.Refused())
		})
	}
}

func TestNode_ConnectsOnlyToReleasedBrokers(t *testing.T) {
	nodetest.Release(t, hostguard.Policy{Network: []string{"10.0.0.0/8"}, Files: []string{t.TempDir()}})
	for kind, url := range brokers(t) {
		t.Run(kind, func(t *testing.T) {
			n, h := open(t, url)
			assert.Eventually(t, func() bool { _, f := h.state(); return len(f) > 0 }, 5*time.Second, 5*time.Millisecond)
			connected, failed := h.state()
			assert.False(t, connected)
			want := hostguard.ErrTargetNotReleased
			if kind == "unix" {
				want = hostguard.ErrFileNotReleased
			}
			require.Len(t, failed, 1)
			assert.ErrorIs(t, failed[0], want)
			assert.ErrorIs(t, n.Refused(), want)
		})
	}
}

func TestWebsocketConn_ReadsMessagesAsAStream(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ws, err := (&websocket.Upgrader{}).Upgrade(w, r, nil)
		if err != nil {
			return
		}
		for _, part := range []string{"ab", "", "cdefg"} {
			_ = ws.WriteMessage(websocket.BinaryMessage, []byte(part))
		}
		_, _, _ = ws.ReadMessage()
		_ = ws.Close()
	}))
	defer server.Close()
	ws, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(server.URL, "http"), nil)
	require.NoError(t, err)
	conn := &websocketConn{Conn: ws}
	defer conn.Close()
	buf := make([]byte, 7)
	_, err = io.ReadFull(conn, buf[:4])
	require.NoError(t, err)
	_, err = io.ReadFull(conn, buf[4:])
	require.NoError(t, err)
	assert.Equal(t, "abcdefg", string(buf))
}
