// Package tcpin provides the "tcp in" node implementation - either listens
// for TCP connections (Server mode) or connects out to a remote host
// (client mode, again and again if the connection ends), sending one message
// per telegram from every connection. It is a source node (registry.Starter
// only) without an input port.
//
// What a telegram is says Framing (internal/nodes/tcputil). Every message
// has msg._session, by which a "tcp out" node answers on the same
// connection; one of the same flow can also send to all of them.
package tcpin

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"sync"
	"time"

	"github.com/GrimbiXcode/Go-RED/internal/nodes/base"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/httpserver"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/tcputil"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/tlsconfig"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

const (
	// handshakeTimeout is how long a client may take to agree on TLS.
	handshakeTimeout = 10 * time.Second
	dialTimeout      = 10 * time.Second
	// reconnectInterval is the pause in client mode before the next attempt.
	reconnectInterval = 5 * time.Second
)

// Node holds a TCP-in node's configuration.
type Node struct {
	// Host is used only in client mode (Server == false).
	Host   string
	Port   int
	Server bool
	// Framing says where one message ends and the next begins.
	Framing tcputil.Framing
	// Datatype is "buffer" (default: msg.payload is []byte) or "utf8"
	// (msg.payload is a string).
	Datatype string
	// TLS is the ID of a tls-config node; empty: not encrypted. In server
	// mode ClientCerts is one of the httpserver.ClientCerts* modes.
	TLS         string
	ClientCerts string

	pause    time.Duration // reconnectInterval, except in tests
	rt       *registry.NodeRuntime
	reporter base.Reporter

	mu       sync.Mutex
	listener net.Listener
	conns    map[net.Conn]struct{}
}

// Start implements registry.Starter: it listens (Server mode) or connects
// out (client mode) and sends one message per telegram received on every
// connection, until ctx is cancelled.
func (n *Node) Start(ctx context.Context, out registry.Output) error {
	n.rt, _ = registry.RuntimeFromContext(ctx)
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

	n.rt.Status(registry.Status{Fill: "green", Shape: "dot", Text: kind + ln.Addr().String()})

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
			go n.serve(ctx, conn, conn, out)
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
	provider, err := tlsconfig.Find(n.rt, n.TLS)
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
	n.serve(ctx, conn, raw, out)
}

// serve reads from a client until it ends. raw is the tracked connection,
// which conn may encrypt.
func (n *Node) serve(ctx context.Context, conn, raw net.Conn, out registry.Output) {
	defer n.dropConn(raw)
	err := n.readConn(ctx, conn, out)
	if isFramingError(err) {
		n.rt.Error(fmt.Errorf("tcp in: %s: %w", raw.RemoteAddr(), err), nil)
	}
}

// isFramingError reports whether a telegram was lost, not just a connection.
func isFramingError(err error) bool {
	var incomplete tcputil.IncompleteError
	return errors.Is(err, tcputil.ErrTooLong) || errors.As(err, &incomplete)
}

func (n *Node) dropConn(conn net.Conn) {
	n.mu.Lock()
	delete(n.conns, conn)
	n.mu.Unlock()
	conn.Close()
}

// runClient stays connected until ctx ends.
func (n *Node) runClient(ctx context.Context, out registry.Output) error {
	if n.pause == 0 {
		n.pause = reconnectInterval
	}
	defer n.closeAll()
	stop := context.AfterFunc(ctx, n.closeAll)
	defer stop()
	for ctx.Err() == nil {
		err := n.connect(ctx, out)
		if ctx.Err() != nil {
			break
		}
		short := "not connected"
		if tlsconfig.Failed(err) {
			short = "TLS failed"
		}
		if err == nil { // the other side is done; that is no error
			n.reporter.Report(n.rt, "", io.EOF, "disconnected")
		} else if n.reporter.Report(n.rt, "", err, short) {
			n.rt.Error(fmt.Errorf("tcp in: %w", err), nil)
		}
		select {
		case <-ctx.Done():
		case <-time.After(n.pause):
		}
	}
	return nil
}

// connect reads from one connection until it ends.
func (n *Node) connect(ctx context.Context, out registry.Output) error {
	address := base.Address(n.Host, n.Port)
	conn, err := tlsconfig.Dial(ctx, n.rt, n.TLS, net.Dialer{Timeout: dialTimeout}, address)
	if err != nil {
		return err
	}
	if !n.trackConn(conn) {
		_ = conn.Close()
		return nil
	}
	defer n.dropConn(conn)
	n.reporter.Report(n.rt, "connected to "+address, nil, "")
	return n.readConn(ctx, conn, out)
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
// which makes the peer wait (TCP flow control). It returns why it ended, nil
// if the peer ended the connection.
func (n *Node) readConn(ctx context.Context, conn net.Conn, out registry.Output) error {
	flow := ""
	if n.rt != nil {
		flow = n.rt.FlowID
	}
	session := tcputil.Add(flow, conn)
	defer session.Close()

	remote := conn.RemoteAddr().String()
	reader := tcputil.NewReader(conn, n.Framing)
	for {
		data, err := reader.Next()
		if err == nil || len(data) > 0 {
			msg := registry.Msg{"payload": tcputil.Payload(data, n.Datatype), "ip": remote, "_session": session.Session()}
			if registry.SendWait(ctx, out, 0, msg) != nil && ctx.Err() != nil {
				return ctx.Err()
			}
		}
		if errors.Is(err, io.EOF) {
			if n.Server {
				session.Linger(ctx) // it may wait for an answer
			}
			return nil
		}
		if err != nil {
			return err
		}
	}
}

// Validate checks the configuration; SetConfig calls it.
func (n *Node) Validate() error {
	if n.Port <= 0 || n.Port > 65535 {
		return fmt.Errorf("tcp in: port must be between 1 and 65535")
	}
	if !n.Server && n.Host == "" {
		return fmt.Errorf("tcp in: host is required in client mode")
	}
	if err := n.Framing.Validate(); err != nil {
		return fmt.Errorf("tcp in: %w", err)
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
	if err := n.Framing.Configure(config, "split", tcputil.SplitNone); err != nil {
		return fmt.Errorf("tcp in: %w", err)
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

func schema() map[string]registry.Property {
	return map[string]registry.Property{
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
			Options: []registry.Option{{Value: "buffer", Label: "Buffer"}, {Value: "utf8", Label: "Text (UTF-8)"}},
		},
		"split": {
			Type:    "string",
			Default: tcputil.SplitNone,
			Label:   "One message",
			Order:   5,
			Widget:  registry.WidgetSelect,
			Options: []registry.Option{
				{Value: tcputil.SplitNone, Label: "For what arrives together"}, {Value: tcputil.SplitLine, Label: "Per line"},
				{Value: tcputil.SplitDelimiter, Label: "Up to a delimiter"}, {Value: tcputil.SplitLength, Label: "Per number of bytes"},
				{Value: tcputil.SplitWhole, Label: "Per connection"},
			},
		},
		"tls": tlsconfig.Property(9),
		"clientCerts": {Type: "string", Default: "off", Label: "Client certificates", Order: 10, Widget: registry.WidgetSelect,
			Options:     []registry.Option{{Value: "off", Label: "Not asked for"}, {Value: "optional", Label: "Checked if sent"}, {Value: "required", Label: "Required"}},
			VisibleWhen: &registry.Condition{Property: "server", Values: []string{"true"}}, Description: "Checked with the CA of the TLS configuration"},
	}
}

func init() {
	properties := schema()
	tcputil.AddProperties(properties, "split", 6)
	reg := registry.GetGlobalRegistry()
	err := reg.RegisterFactory("tcp in", func() registry.Node {
		return &Node{Server: true, Datatype: "buffer", Framing: tcputil.Framing{Split: tcputil.SplitNone}}
	}, registry.NodeMetadata{
		ID:          "tcp in",
		Type:        "tcp in",
		Name:        "TCP in",
		Description: "Listens for TCP connections (server mode) or connects out (client mode), one message per telegram",
		Category:    "network",
		Inputs:      []registry.Port{},
		Outputs: []registry.Port{
			{ID: "output", Name: "Output", Description: "One message per telegram received", Required: true},
		},
		ConfigSchema: registry.Schema{
			Properties: properties,
			Required:   []string{"port"},
		},
		Help: "**Receives data over TCP**, either by listening on a port or by connecting to a host. When a connection to a host ends or fails, the node connects again every 5 seconds.\n\nTCP does not keep messages apart: two sent quickly can arrive together, and a long one in pieces. So choose under *One message* how the device ends its telegrams. `\\x03` as delimiter stands for the byte 3 (ETX). A telegram can have 10 MiB; a longer one ends the connection.\n\nTo **answer** on the same connection, let a `tcp out` node follow and choose *Reply* there; it finds the connection by `msg._session`.\n\nWith a *TLS configuration* the connection is encrypted. A listening node needs a certificate in it; *Client certificates: required* lets only clients in that have one of its CA. Without that, everyone who reaches the port can send.\n\n" + base.NetworkHelp,
		Icon: "cable",
		Tags: []string{"network", "tcp", "server"},
	})
	if err != nil {
		panic(err)
	}
}
