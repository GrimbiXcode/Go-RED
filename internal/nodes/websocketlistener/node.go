// Package websocketlistener provides the "websocket-listener" config node -
// a server-side WebSocket endpoint mounted on the shared "http in" listener
// (internal/nodes/httpin), referenced by ID from websocket in/websocket out
// (see docs/NODE_PALETTE_PLAN.md, Phase 6's config-node concept).
//
// The handler is mounted in SetConfig, not in a Start, for the same reason
// internal/nodes/mqttbroker connects there: Deploy configures every node
// before it starts any, so a consumer resolving this node via
// registry.NodeRuntime.GetNode from its own Start is guaranteed the
// handler is already mounted - Start goroutines have no ordering guarantee
// between each other. Like every config node it implements only
// registry.Node and registry.Closeable.
package websocketlistener

import (
	"context"
	"fmt"
	"net/http"
	"sync"

	"github.com/GrimbiXcode/Go-RED/internal/nodes/httpin"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
	"github.com/gorilla/websocket"
)

var upgrader = websocket.Upgrader{
	ReadBufferSize:  4096,
	WriteBufferSize: 4096,
	CheckOrigin:     func(r *http.Request) bool { return true },
}

// client is one connected WebSocket peer. writeMu serializes writers on
// it: gorilla/websocket allows only one concurrent writer per connection,
// and several websocket-out Receive calls may broadcast at once.
type client struct {
	conn    *websocket.Conn
	writeMu sync.Mutex
}

// Node holds a WebSocket-listener node's configuration and connected
// clients.
type Node struct {
	Path string

	mu         sync.Mutex
	conns      map[*websocket.Conn]*client
	onMessage  []func(data []byte, isText bool)
	unregister func()
	closed     bool
}

// Send broadcasts data to every currently connected client, with no bound
// on how long each write may block; SendContext is what websocket-out
// uses.
func (n *Node) Send(data []byte, isText bool) error {
	return n.SendContext(context.Background(), data, isText)
}

// SendContext broadcasts data to every currently connected client. The
// writes are bounded by ctx: an already-ended ctx fails immediately, and
// ctx's deadline (if any) becomes each write's deadline. The first write
// error is returned after every client has been attempted.
func (n *Node) SendContext(ctx context.Context, data []byte, isText bool) error {
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("websocket-listener: %w", err)
	}
	msgType := websocket.BinaryMessage
	if isText {
		msgType = websocket.TextMessage
	}

	n.mu.Lock()
	clients := make([]*client, 0, len(n.conns))
	for _, c := range n.conns {
		clients = append(clients, c)
	}
	n.mu.Unlock()

	deadline, _ := ctx.Deadline() // zero time clears any earlier deadline
	var firstErr error
	for _, c := range clients {
		if ctx.Err() != nil {
			if firstErr == nil {
				firstErr = fmt.Errorf("websocket-listener: %w", ctx.Err())
			}
			break
		}
		c.writeMu.Lock()
		_ = c.conn.SetWriteDeadline(deadline)
		err := c.conn.WriteMessage(msgType, data)
		c.writeMu.Unlock()
		if err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

// OnMessage registers handler to run for every message received from any
// connected client, for as long as this node is deployed.
func (n *Node) OnMessage(handler func(data []byte, isText bool)) {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.onMessage = append(n.onMessage, handler)
}

func (n *Node) dispatch(data []byte, isText bool) {
	n.mu.Lock()
	handlers := append([]func([]byte, bool){}, n.onMessage...)
	n.mu.Unlock()
	for _, h := range handlers {
		h(data, isText)
	}
}

func (n *Node) handleUpgrade(w http.ResponseWriter, r *http.Request) {
	conn, err := upgrader.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	n.mu.Lock()
	if n.closed {
		// Close raced with this upgrade (the route is unmounted just
		// after the closed flag is set): don't track a connection Close
		// will never see.
		n.mu.Unlock()
		conn.Close()
		return
	}
	n.conns[conn] = &client{conn: conn}
	n.mu.Unlock()
	defer func() {
		n.mu.Lock()
		delete(n.conns, conn)
		n.mu.Unlock()
		conn.Close()
	}()

	// Close closes conn, which makes this ReadMessage return - that is
	// what ends the handler goroutine on undeploy.
	for {
		msgType, data, err := conn.ReadMessage()
		if err != nil {
			return
		}
		n.dispatch(data, msgType == websocket.TextMessage)
	}
}

// Close unmounts the upgrade handler and closes every connected client,
// which unblocks their read loops.
func (n *Node) Close() error {
	n.mu.Lock()
	n.closed = true
	unregister := n.unregister
	conns := n.conns
	n.conns = nil
	n.mu.Unlock()

	if unregister != nil {
		unregister()
	}
	for c := range conns {
		c.Close()
	}
	return nil
}

// Validate checks the configuration; SetConfig calls it.
func (n *Node) Validate() error {
	if n.Path == "" {
		return fmt.Errorf("websocket-listener: path is required")
	}
	return nil
}

// SetConfig implements registry.Node: it validates the path and mounts
// the upgrade handler on the shared listener.
func (n *Node) SetConfig(config map[string]interface{}) error {
	if v, ok := config["path"].(string); ok {
		n.Path = v
	}
	if err := n.Validate(); err != nil {
		return err
	}
	n.mu.Lock()
	n.conns = make(map[*websocket.Conn]*client)
	n.closed = false
	n.mu.Unlock()
	unregister, err := httpin.RegisterHandler(n.Path, http.HandlerFunc(n.handleUpgrade))
	if err != nil {
		return fmt.Errorf("websocket-listener: %w", err)
	}
	n.unregister = unregister
	return nil
}

func init() {
	reg := registry.GetGlobalRegistry()
	err := reg.RegisterFactory("websocket-listener", func() registry.Node {
		return &Node{}
	}, registry.NodeMetadata{
		ID:          "websocket-listener",
		Type:        "websocket-listener",
		Name:        "WebSocket Listener",
		Description: "Server-side WebSocket endpoint on the shared http-in listener, referenced by ID from websocket in/out",
		Category:    "config",
		Inputs:      []registry.Port{},
		Outputs:     []registry.Port{},
		ConfigSchema: registry.Schema{
			Properties: map[string]registry.Property{
				"path": {
					Type:        "string",
					Description: "WebSocket endpoint path, e.g. /ws/echo",
					Default:     "",
					Label:       "Path",
					Placeholder: "/ws",
					Order:       1,
					Widget:      "text",
				},
			},
			Required: []string{"path"},
		},
		Help: "**WebSocket endpoint** served by Go-RED on the `http in` port. `websocket in` receives what clients send, `websocket out` broadcasts to them.",
		Icon: "server",
		Tags: []string{"config", "websocket", "server"},
	})
	if err != nil {
		panic(err)
	}
}
