// Package tcpin provides the "tcp in" node implementation - either listens
// for TCP connections (Server mode) or connects out to a remote host
// (client mode), sending one message per line or per raw read from every
// connection. It is a source node (registry.Starter only) without an
// input port.
//
// Node-RED's tcp in supports a configurable split character/count/time and
// a shared-connection "server" concept keyed by host:port that a matching
// tcp out can also send through. This implementation keeps each node
// self-contained instead (no shared-connection registry): SplitLines picks
// between newline-delimited (bufio.Scanner's default line splitting - "\n",
// tolerant of a preceding "\r") and raw-chunk framing; a configurable
// arbitrary delimiter/byte-count/time-based split is not implemented. See
// docs/NODE_PALETTE_PLAN.md for this documented scope cut.
package tcpin

import (
	"bufio"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"sync"
	"time"

	"github.com/GrimbiXcode/Go-RED/internal/hostguard"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/base"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/httpserver"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/tlsconfig"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

// handshakeTimeout is how long a client may take to agree on TLS.
const handshakeTimeout = 10 * time.Second

// Node holds a TCP-in node's configuration.
type Node struct {
	// Host is used only in client mode (Server == false).
	Host       string
	Port       int
	Server     bool
	SplitLines bool
	// Datatype is "buffer" (default: msg.payload is []byte) or "utf8"
	// (msg.payload is a string).
	Datatype string
	// TLS is the ID of a tls-config node; empty: not encrypted. In server
	// mode ClientCerts is one of the httpserver.ClientCerts* modes.
	TLS         string
	ClientCerts string

	mu       sync.Mutex
	listener net.Listener
	conns    map[net.Conn]struct{}
}

// Start implements registry.Starter: it listens (Server mode) or connects
// out (client mode) and sends one message per line/chunk received on every
// connection, until ctx is cancelled.
func (n *Node) Start(ctx context.Context, out registry.Output) error {
	n.mu.Lock()
	n.conns = make(map[net.Conn]struct{})
	n.mu.Unlock()

	if n.Server {
		return n.runServer(ctx, out)
	}
	return n.runClient(ctx, out)
}

func (n *Node) runServer(ctx context.Context, out registry.Output) error {
	secure, err := n.serverTLS(ctx)
	if err != nil {
		return fmt.Errorf("tcp in: %w", err)
	}
	ln, err := net.Listen("tcp", fmt.Sprintf(":%d", n.Port))
	if err != nil {
		return fmt.Errorf("tcp in: %w", err)
	}
	n.mu.Lock()
	n.listener = ln
	n.mu.Unlock()
	kind := "listening "
	if secure != nil {
		kind = "listening (TLS) "
	}

	if rt, ok := registry.RuntimeFromContext(ctx); ok {
		rt.Status(registry.Status{Fill: "green", Shape: "dot", Text: kind + ln.Addr().String()})
	}

	// Closing the listener (closeAll, below) makes Accept return, which
	// ends this goroutine.
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			if !n.trackConn(conn) {
				conn.Close()
				return
			}
			if secure != nil {
				go n.readSecure(ctx, tls.Server(conn, secure), conn, out)
				continue
			}
			go func() { _ = n.readConn(ctx, conn, out) }()
		}
	}()

	<-ctx.Done()
	n.closeAll()
	return nil
}

// serverTLS is the TLS configuration for listening, nil without one.
func (n *Node) serverTLS(ctx context.Context) (*tls.Config, error) {
	if n.TLS == "" {
		return nil, nil
	}
	rt, _ := registry.RuntimeFromContext(ctx)
	provider, err := tlsconfig.Find(rt, n.TLS)
	if err != nil {
		return nil, err
	}
	return httpserver.TLS{Load: provider.TLSConfig, ClientCerts: n.ClientCerts}.ServerConfig()
}

// readSecure reads from a client once it has proved what it must. raw is the
// tracked connection below.
func (n *Node) readSecure(ctx context.Context, conn *tls.Conn, raw net.Conn, out registry.Output) {
	limited, cancel := context.WithTimeout(ctx, handshakeTimeout)
	err := conn.HandshakeContext(limited)
	cancel()
	if err != nil {
		slog.Debug("tcp in: TLS handshake failed", "client", raw.RemoteAddr().String(), "err", err) // anyone can cause it
		n.dropConn(raw)
		return
	}
	defer n.dropConn(raw)
	_ = n.readConn(ctx, conn, out)
}

func (n *Node) dropConn(conn net.Conn) {
	n.mu.Lock()
	delete(n.conns, conn)
	n.mu.Unlock()
	conn.Close()
}

func (n *Node) runClient(ctx context.Context, out registry.Output) error {
	rt, _ := registry.RuntimeFromContext(ctx)
	conn, err := tlsconfig.Dial(ctx, rt, n.TLS, net.Dialer{}, base.Address(n.Host, n.Port))
	if err != nil {
		if rt, ok := base.Runtime(ctx); ok && errors.Is(err, hostguard.ErrTargetNotReleased) {
			rt.Status(base.NotReleased)
		}
		return fmt.Errorf("tcp in: %w", err)
	}
	if !n.trackConn(conn) {
		conn.Close()
		return nil
	}

	done := make(chan error, 1)
	go func() { done <- n.readConn(ctx, conn, out) }()

	select {
	case <-ctx.Done():
		n.closeAll()
	case err := <-done:
		if tlsconfig.Failed(err) && ctx.Err() == nil {
			return fmt.Errorf("tcp in: %w", err)
		}
	}
	return nil
}

// trackConn records conn so closeAll can close it. It reports false once
// closeAll has run (a connection accepted in the window between the
// context ending and the listener closing must not be kept).
func (n *Node) trackConn(conn net.Conn) bool {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.conns == nil {
		return false
	}
	n.conns[conn] = struct{}{}
	return true
}

func (n *Node) closeAll() {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.listener != nil {
		n.listener.Close()
	}
	for c := range n.conns {
		c.Close()
	}
	n.conns = nil
}

// readConn sends what it reads. While the flow is full it does not read on,
// which makes the peer wait (TCP flow control). It returns why it ended.
func (n *Node) readConn(ctx context.Context, conn net.Conn, out registry.Output) error {
	defer n.dropConn(conn)

	remote := conn.RemoteAddr().String()
	if n.SplitLines {
		scanner := bufio.NewScanner(conn)
		for scanner.Scan() {
			if registry.SendWait(ctx, out, 0, n.buildMessage(scanner.Bytes(), remote)) != nil && ctx.Err() != nil {
				return ctx.Err()
			}
		}
		return scanner.Err()
	}

	buf := make([]byte, 4096)
	for {
		nRead, err := conn.Read(buf)
		if nRead > 0 {
			if registry.SendWait(ctx, out, 0, n.buildMessage(buf[:nRead], remote)) != nil && ctx.Err() != nil {
				return ctx.Err()
			}
		}
		if err != nil {
			return err
		}
	}
}

func (n *Node) buildMessage(data []byte, remote string) registry.Msg {
	var payload interface{} = append([]byte(nil), data...)
	if n.Datatype == "utf8" {
		payload = string(data)
	}
	return registry.Msg{"payload": payload, "ip": remote}
}

// Validate checks the configuration; SetConfig calls it.
func (n *Node) Validate() error {
	if n.Port <= 0 || n.Port > 65535 {
		return fmt.Errorf("tcp in: port must be between 1 and 65535")
	}
	if !n.Server && n.Host == "" {
		return fmt.Errorf("tcp in: host is required in client mode")
	}
	switch n.ClientCerts {
	case httpserver.ClientCertsOff:
	case httpserver.ClientCertsOptional, httpserver.ClientCertsRequired:
		if n.TLS == "" {
			return fmt.Errorf("tcp in: client certificates need a TLS configuration")
		}
	default:
		return fmt.Errorf("tcp in: unknown client certificate mode %q", n.ClientCerts)
	}
	switch n.Datatype {
	case "", "buffer", "utf8":
	default:
		return fmt.Errorf("tcp in: unsupported datatype %q", n.Datatype)
	}
	return nil
}

// SetConfig implements registry.Node.
func (n *Node) SetConfig(config map[string]any) error {
	if v, ok := config["host"].(string); ok {
		n.Host = v
	}
	if v, ok := config["port"].(float64); ok {
		n.Port = int(v)
	}
	if v, ok := config["server"].(bool); ok {
		n.Server = v
	}
	if v, ok := config["splitLines"].(bool); ok {
		n.SplitLines = v
	}
	n.Datatype = "buffer"
	if v, ok := config["datatype"].(string); ok && v != "" {
		n.Datatype = v
	}
	n.TLS, _ = config["tls"].(string)
	n.ClientCerts = httpserver.ClientCertsOff
	if v, ok := config["clientCerts"].(string); ok && v != "off" && n.Server {
		n.ClientCerts = v
	}
	return n.Validate()
}

func init() {
	reg := registry.GetGlobalRegistry()
	err := reg.RegisterFactory("tcp in", func() registry.Node {
		return &Node{Server: true, Datatype: "buffer"}
	}, registry.NodeMetadata{
		ID:          "tcp in",
		Type:        "tcp in",
		Name:        "TCP in",
		Description: "Listens for TCP connections (server mode) or connects out (client mode), emitting one message per line or raw read",
		Category:    "network",
		Inputs:      []registry.Port{},
		Outputs: []registry.Port{
			{ID: "output", Name: "Output", Description: "One message per line/chunk received", Required: true},
		},
		ConfigSchema: registry.Schema{
			Properties: map[string]registry.Property{
				"server": {
					Type:    "boolean",
					Default: true,
					Label:   "Listen for connections",
					Order:   1,
					Widget:  "boolean",
				},
				"host": {
					Type:        "string",
					Default:     "",
					Label:       "Connect to host",
					Order:       2,
					Widget:      "text",
					VisibleWhen: &registry.Condition{Property: "server", Values: []string{"false"}},
				},
				"port": {
					Type:   "number",
					Min:    base.FloatPtr(1),
					Max:    base.FloatPtr(65535),
					Label:  "Port",
					Order:  3,
					Widget: "number",
				},
				"datatype": {
					Type:    "string",
					Default: "buffer",
					Label:   "Data type",
					Order:   4,
					Widget:  "select",
					Options: []registry.Option{{Value: "buffer", Label: "Buffer (base64)"}, {Value: "utf8", Label: "Text (UTF-8)"}},
				},
				"splitLines": {
					Type:        "boolean",
					Default:     false,
					Label:       "One message per line",
					Order:       5,
					Widget:      "boolean",
					VisibleWhen: &registry.Condition{Property: "datatype", Values: []string{"utf8"}},
				},
				"tls": tlsconfig.Property(6),
				"clientCerts": {Type: "string", Default: "off", Label: "Client certificates", Order: 7, Widget: registry.WidgetSelect,
					Options:     []registry.Option{{Value: "off", Label: "Not asked for"}, {Value: "optional", Label: "Checked if sent"}, {Value: "required", Label: "Required"}},
					VisibleWhen: &registry.Condition{Property: "server", Values: []string{"true"}}, Description: "Checked with the CA of the TLS configuration"},
			},
			Required: []string{"port"},
		},
		Help: "**Receives data over TCP**, either by listening on a port or by connecting to a host. Emits one message per line or per chunk received.\n\nWith a *TLS configuration* the connection is encrypted. A listening node needs a certificate in it; *Client certificates: required* lets only clients in that have one of its CA. Without that, everyone who reaches the port can send.\n\n" + base.NetworkHelp,
		Icon: "cable",
		Tags: []string{"network", "tcp", "server"},
	})
	if err != nil {
		panic(err)
	}
}
