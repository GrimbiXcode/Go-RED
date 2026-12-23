// Package websocketclient provides the "websocket-client" config node - an
// outgoing WebSocket connection to a remote URL, referenced by ID from
// websocket in/websocket out (see docs/NODE_PALETTE_PLAN.md, Phase 6's
// config-node concept).
//
// The connection is established from Open (via a background reconnect loop,
// not blocking Deploy), before any node starts.
package websocketclient

import (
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
	"github.com/GrimbiXcode/Go-RED/internal/nodes/tlsconfig"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
	"github.com/gorilla/websocket"
)

const (
	reconnectInterval = 5 * time.Second
	handshakeTimeout  = 10 * time.Second
)

// Node holds a WebSocket-client node's configuration and connection.
type Node struct {
	URL string
	// TLS is the ID of a tls-config node for wss:// connections.
	TLS string
	rt  *registry.NodeRuntime

	onMessage base.Handlers[func(data []byte, isText bool)]

	mu   sync.Mutex
	conn *websocket.Conn
	// cancel ends the context created in SetConfig that the dial, the
	// reconnect back-off and the read loop are all bound to; Close calls it.
	cancel context.CancelFunc
	// loopDone is closed when connectLoop has returned.
	loopDone chan struct{}
	closed   bool
	// refused is why the last attempt to connect was not allowed.
	refused error

	// writeMu serializes writers: gorilla/websocket allows only one
	// concurrent writer per connection, and several websocket-out
	// Receive calls may run at once.
	writeMu sync.Mutex
}

func (n *Node) connectLoop(ctx context.Context) {
	defer close(n.loopDone)

	// gorilla's DialContext honors ctx for the TCP dial and turns
	// HandshakeTimeout into a socket deadline, but a cancel that arrives
	// while it is waiting for the handshake response is not noticed until
	// that deadline. Closing the socket from ctx makes the stalled
	// handshake return at once; the registration is dropped again as soon
	// as DialContext returns (NetDialContext runs synchronously inside it).
	var stopCloseOnCancel func() bool
	dialer := websocket.Dialer{
		HandshakeTimeout: handshakeTimeout,
		NetDialContext: func(dialCtx context.Context, network, addr string) (net.Conn, error) {
			c, err := hostguard.Dial(dialCtx, net.Dialer{}, network, addr)
			if err != nil {
				return nil, err
			}
			stopCloseOnCancel = context.AfterFunc(ctx, func() { c.Close() })
			return c, nil
		},
	}
	for {
		if ctx.Err() != nil {
			return
		}

		stopCloseOnCancel = nil
		config, err := n.tlsConfig()
		var conn *websocket.Conn
		if err == nil {
			dialer.TLSClientConfig = config
			conn, _, err = dialer.DialContext(ctx, n.URL, nil)
		}
		if stopCloseOnCancel != nil {
			stopCloseOnCancel()
		}
		n.setRefused(err)
		if err != nil {
			if !sleepCtx(ctx, reconnectInterval) {
				return
			}
			continue
		}

		n.mu.Lock()
		if n.closed {
			// Close ran between the dial returning and this store: it
			// could not see conn, so close it here.
			n.mu.Unlock()
			conn.Close()
			return
		}
		n.conn = conn
		n.mu.Unlock()

		n.readLoop(conn)

		n.mu.Lock()
		if n.conn == conn {
			n.conn = nil
		}
		n.mu.Unlock()
		conn.Close()

		if !sleepCtx(ctx, reconnectInterval) {
			return
		}
	}
}

// tlsConfig is read for every connection; nil without a tls-config node.
func (n *Node) tlsConfig() (*tls.Config, error) {
	if n.TLS == "" {
		return nil, nil
	}
	return tlsconfig.Load(n.rt, n.TLS)
}

// setRefused remembers whether the server refused to let a flow connect,
// and logs it when that begins.
func (n *Node) setRefused(err error) {
	if !errors.Is(err, hostguard.ErrTargetNotReleased) && !tlsconfig.Failed(err) {
		err = nil
	}
	n.mu.Lock()
	before := n.refused
	n.refused = err
	n.mu.Unlock()
	if err != nil && before == nil {
		slog.Warn("websocket-client: cannot connect", "err", err)
	}
}

// Refused is why there will be no connection until somebody changes
// something: flows may not connect to the server, or the two sides do not
// agree on TLS. Otherwise nil.
func (n *Node) Refused() error {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.refused != nil {
		return n.refused
	}
	if err := hostguard.CheckTarget(base.URLAddress(n.URL)); errors.Is(err, hostguard.ErrTargetNotReleased) {
		return err
	}
	return nil
}

// sleepCtx waits for d, returning false early (without leaking the timer)
// if ctx ends first.
func sleepCtx(ctx context.Context, d time.Duration) bool {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}

func (n *Node) readLoop(conn *websocket.Conn) {
	for {
		msgType, data, err := conn.ReadMessage()
		if err != nil {
			return
		}
		n.dispatch(data, msgType == websocket.TextMessage)
	}
}

func (n *Node) dispatch(data []byte, isText bool) {
	for _, h := range n.onMessage.All() {
		h(data, isText)
	}
}

// Send writes data to the current connection, if any, with no bound on
// how long the write may block; SendContext is what websocket-out uses.
func (n *Node) Send(data []byte, isText bool) error {
	return n.SendContext(context.Background(), data, isText)
}

// SendContext writes data to the current connection, if any. The write is
// bounded by ctx: an already-ended ctx fails immediately, and ctx's
// deadline (if any) becomes the write deadline.
func (n *Node) SendContext(ctx context.Context, data []byte, isText bool) error {
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("websocket-client: %w", err)
	}
	n.mu.Lock()
	conn := n.conn
	n.mu.Unlock()
	if err := n.Refused(); conn == nil && err != nil {
		return fmt.Errorf("websocket-client: %w", err)
	}
	if conn == nil {
		return fmt.Errorf("websocket-client: not connected")
	}
	msgType := websocket.BinaryMessage
	if isText {
		msgType = websocket.TextMessage
	}

	n.writeMu.Lock()
	defer n.writeMu.Unlock()
	deadline, _ := ctx.Deadline() // zero time clears any earlier deadline
	_ = conn.SetWriteDeadline(deadline)
	return conn.WriteMessage(msgType, data)
}

// OnMessage registers handler to run for every message received, across
// reconnects, until remove is called.
func (n *Node) OnMessage(handler func(data []byte, isText bool)) (remove func()) {
	return n.onMessage.Add(handler)
}

// Close stops the reconnect loop (interrupting a dial or back-off wait in
// progress), closes the current connection, if any, and waits for the loop
// goroutine to exit.
func (n *Node) Close() error {
	n.mu.Lock()
	if n.closed {
		n.mu.Unlock()
		return nil
	}
	n.closed = true
	cancel := n.cancel
	loopDone := n.loopDone
	conn := n.conn
	n.mu.Unlock()

	if cancel != nil {
		cancel()
	}
	if conn != nil {
		conn.Close()
	}
	if loopDone != nil {
		<-loopDone
	}
	return nil
}

// Validate checks the configuration; SetConfig calls it.
func (n *Node) Validate() error {
	if n.URL == "" {
		return fmt.Errorf("websocket-client: url is required")
	}
	return nil
}

// SetConfig implements registry.Node.
func (n *Node) SetConfig(config map[string]interface{}) error {
	if v, ok := config["url"].(string); ok {
		n.URL = v
	}
	n.TLS, _ = config["tls"].(string)
	return n.Validate()
}

// Open implements registry.Opener: it starts the background reconnect loop,
// which Close stops.
func (n *Node) Open(rt *registry.NodeRuntime) error {
	n.rt = rt
	ctx, cancel := context.WithCancel(context.Background())
	n.mu.Lock()
	n.cancel = cancel
	n.loopDone = make(chan struct{})
	n.mu.Unlock()
	go n.connectLoop(ctx)
	return nil
}

func init() {
	reg := registry.GetGlobalRegistry()
	err := reg.RegisterFactory("websocket-client", func() registry.Node {
		return &Node{}
	}, registry.NodeMetadata{
		ID:          "websocket-client",
		Type:        "websocket-client",
		Name:        "WebSocket Client",
		Description: "Outgoing WebSocket connection, reconnects on its own",
		Category:    "config",
		Inputs:      []registry.Port{},
		Outputs:     []registry.Port{},
		ConfigSchema: registry.Schema{
			Properties: map[string]registry.Property{
				"url": {
					Type:        "string",
					Default:     "",
					Label:       "URL",
					Placeholder: "ws://host:port/path",
					Order:       1,
					Widget:      "text",
				},
				"tls": {Type: "string", Default: "", Label: "TLS configuration", Order: 2, Widget: registry.WidgetNodeSelect,
					NodeTypes: []string{"tls-config"}, Description: "For wss:// with an own CA or client certificate"},
			},
			Required: []string{"url"},
		},
		Help: "**Outgoing WebSocket connection** shared by `websocket in` and `websocket out` nodes. The connection is kept open and re-established when it drops.\n\n" + base.NetworkHelp,
		Icon: "plug",
		Tags: []string{"config", "websocket", "client"},
	})
	if err != nil {
		panic(err)
	}
}
