package mqttbroker

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/GrimbiXcode/Go-RED/internal/hostguard"
	mqtt "github.com/eclipse/paho.mqtt.golang"
	"github.com/gorilla/websocket"
	"golang.org/x/net/proxy"
)

// open connects to a broker like the client library does, but only to what
// the server releases to flows.
func (n *Node) open(broker *url.URL, options mqtt.ClientOptions) (net.Conn, error) {
	conn, err := dialBroker(broker, options.TLSConfig, options.ConnectTimeout)
	if errors.Is(err, hostguard.ErrTargetNotReleased) || errors.Is(err, hostguard.ErrFileNotReleased) {
		if n.subs.refuse(err) {
			slog.Warn("mqtt-broker: not released to flows", "broker", broker.Redacted(), "err", err)
		}
	}
	return conn, err
}

// target is the host and port of a broker's address, "" for a socket file.
func target(broker *url.URL) (address string, encrypted bool, err error) {
	switch broker.Scheme {
	case "ws":
		return withPort(broker, "80"), false, nil
	case "wss":
		return withPort(broker, "443"), true, nil
	case "mqtt", "tcp":
		return broker.Host, false, nil
	case "ssl", "tls", "mqtts", "mqtt+ssl", "tcps":
		return broker.Host, true, nil
	case "unix":
		return "", false, nil
	}
	return "", false, fmt.Errorf("mqtt-broker: unknown protocol %q", broker.Scheme)
}

func withPort(u *url.URL, port string) string {
	if u.Port() != "" {
		return u.Host
	}
	return net.JoinHostPort(u.Hostname(), port)
}

func dialBroker(broker *url.URL, config *tls.Config, timeout time.Duration) (net.Conn, error) {
	address, encrypted, err := target(broker)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancel(context.Background())
	if timeout > 0 {
		cancel()
		ctx, cancel = context.WithTimeout(context.Background(), timeout)
	}
	defer cancel()

	switch {
	case address == "":
		file, err := hostguard.File(broker.Host + broker.Path)
		if err != nil {
			return nil, err
		}
		return (&net.Dialer{}).DialContext(ctx, "unix", file)
	case strings.HasPrefix(broker.Scheme, "ws"):
		return dialWebsocket(ctx, broker, config)
	}

	conn, err := dialTCP(ctx, address)
	if err != nil || !encrypted {
		return conn, err
	}
	if config == nil {
		config = &tls.Config{}
	}
	if config.ServerName == "" {
		config = config.Clone()
		config.ServerName, _, _ = net.SplitHostPort(address)
	}
	secure := tls.Client(conn, config)
	if err := secure.HandshakeContext(ctx); err != nil {
		_ = conn.Close()
		return nil, err
	}
	return secure, nil
}

// forward connects to the proxy of the environment (ALL_PROXY), or to the
// broker if there is none for it.
type forward struct{ ctx context.Context }

func (f forward) Dial(network, address string) (net.Conn, error) {
	return hostguard.Dial(f.ctx, net.Dialer{}, network, address)
}

func dialTCP(ctx context.Context, address string) (net.Conn, error) {
	if err := hostguard.CheckTarget(address); err != nil {
		return nil, fmt.Errorf("dial %s: %w", address, err)
	}
	return proxy.FromEnvironmentUsing(forward{ctx}).Dial("tcp", address)
}

func dialWebsocket(ctx context.Context, broker *url.URL, config *tls.Config) (net.Conn, error) {
	dialer := websocket.Dialer{
		Proxy:           hostguard.Proxy(http.ProxyFromEnvironment),
		TLSClientConfig: config,
		Subprotocols:    []string{"mqtt"},
		NetDialContext: func(ctx context.Context, network, address string) (net.Conn, error) {
			return hostguard.Dial(ctx, net.Dialer{}, network, address)
		},
	}
	address := *broker
	address.User = nil // the library sends it in the MQTT login
	ws, _, err := dialer.DialContext(ctx, address.String(), nil)
	if err != nil {
		return nil, err
	}
	return &websocketConn{Conn: ws}, nil
}

// websocketConn makes a stream of a WebSocket. One goroutine may read and
// one may write at a time, as the client library does.
type websocketConn struct {
	*websocket.Conn
	message io.Reader
}

func (c *websocketConn) Read(p []byte) (int, error) {
	for {
		if c.message == nil {
			var err error
			if _, c.message, err = c.NextReader(); err != nil {
				return 0, err
			}
		}
		n, err := c.message.Read(p)
		if errors.Is(err, io.EOF) {
			c.message = nil
			if n == 0 && len(p) > 0 {
				continue
			}
			err = nil
		}
		return n, err
	}
}

func (c *websocketConn) Write(p []byte) (int, error) {
	if err := c.WriteMessage(websocket.BinaryMessage, p); err != nil {
		return 0, err
	}
	return len(p), nil
}

func (c *websocketConn) SetDeadline(t time.Time) error {
	return errors.Join(c.SetReadDeadline(t), c.SetWriteDeadline(t))
}
