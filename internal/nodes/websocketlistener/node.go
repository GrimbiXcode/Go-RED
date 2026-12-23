// Package websocketlistener provides the "websocket-listener" config node -
// a server-side WebSocket endpoint, referenced by ID from websocket
// in/websocket out. Port, TLS and access work as for "http in": it can name
// an http-listener and an http-auth node, and the server's policy applies
// (internal/nodes/httpserver).
//
// The endpoint is mounted in Open, which the engine calls once every config
// node is configured and before any node starts, so a consumer resolving
// this node via registry.NodeRuntime.GetNode from its own Start finds it
// mounted.
package websocketlistener

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"sync"

	"github.com/GrimbiXcode/Go-RED/internal/nodes/base"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/httpserver"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
	"github.com/gorilla/websocket"
)

var upgrader = websocket.Upgrader{
	ReadBufferSize:  4096,
	WriteBufferSize: 4096,
	// httpserver has checked the origin already (Endpoint.Upgrade).
	CheckOrigin: func(r *http.Request) bool { return true },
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
	// Listener and Auth are IDs of an http-listener and an http-auth node;
	// empty means the default port and no profile.
	Listener, Auth string
	// Roles the caller needs.
	Roles []string

	onMessage base.Handlers[func(data []byte, isText bool)]

	mu      sync.Mutex
	conns   map[*websocket.Conn]*client
	mounted *httpserver.Mounted
	closed  bool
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
// connected client, until remove is called.
func (n *Node) OnMessage(handler func(data []byte, isText bool)) (remove func()) {
	return n.onMessage.Add(handler)
}

func (n *Node) dispatch(data []byte, isText bool) {
	for _, h := range n.onMessage.All() {
		h(data, isText)
	}
}

func (n *Node) handleUpgrade(w http.ResponseWriter, r *httpserver.Request) {
	conn, err := upgrader.Upgrade(w, r.Request, nil)
	if err != nil {
		return
	}
	conn.SetReadLimit(r.MaxBody())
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
			if errors.Is(err, websocket.ErrReadLimit) {
				r.CountRefusal(fmt.Sprintf("message over %d bytes", r.MaxBody()))
			}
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
	mounted := n.mounted
	n.mounted = nil
	conns := n.conns
	n.conns = nil
	n.mu.Unlock()

	if mounted != nil {
		mounted.Unmount()
	}
	for c := range conns {
		c.Close()
	}
	return nil
}

// Validate checks the configuration; SetConfig calls it.
func (n *Node) Validate() error {
	if err := httpserver.CheckPath(n.Path); err != nil {
		return fmt.Errorf("websocket-listener: %w", err)
	}
	return nil
}

// SetConfig implements registry.Node.
func (n *Node) SetConfig(config map[string]interface{}) error {
	c := base.Config(config)
	n.Path = c.String("path", "")
	n.Listener = c.String("listener", "")
	n.Auth = c.String("auth", "")
	n.Roles = base.TrimmedList(c.StringSlice("roles"))
	return n.Validate()
}

// Open implements registry.Opener: it mounts the endpoint.
func (n *Node) Open(rt *registry.NodeRuntime) error {
	listener, profile, err := httpserver.Resolve(rt.GetNode, n.Listener, n.Auth)
	if err != nil {
		return fmt.Errorf("websocket-listener: %w", err)
	}
	ep := httpserver.Endpoint{
		NodeType: "websocket-listener",
		Method:   http.MethodGet,
		Path:     n.Path,
		Listener: listener,
		Profile:  profile,
		Roles:    n.Roles,
		Upgrade:  true,
		Handler:  func(w http.ResponseWriter, r *httpserver.Request) { n.handleUpgrade(w, r) },
	}
	if rt != nil {
		ep.FlowID, ep.NodeID = rt.FlowID, rt.NodeID
	}
	n.mu.Lock()
	n.conns = make(map[*websocket.Conn]*client)
	n.closed = false
	n.mu.Unlock()
	mounted, err := httpserver.Mount(ep)
	if err != nil {
		return fmt.Errorf("websocket-listener: %w", err)
	}
	n.mu.Lock()
	n.mounted = mounted
	n.mu.Unlock()
	if mounted.Closed() {
		return fmt.Errorf("websocket-listener: %s", mounted.ClosedText())
	}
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
		Description: "WebSocket endpoint of this server",
		Category:    "config",
		Inputs:      []registry.Port{},
		Outputs:     []registry.Port{},
		ConfigSchema: registry.Schema{
			Properties: map[string]registry.Property{
				"path": {
					Type:        "string",
					Default:     "",
					Label:       "Path",
					Placeholder: "/ws",
					Order:       1,
					Widget:      "text",
				},
				"listener": httpserver.ListenerProperty(2),
				"auth":     httpserver.AuthProperty(3),
				"roles":    httpserver.RolesProperty(4),
			},
			Required: []string{"path"},
		},
		Help: "**WebSocket endpoint** served by Go-RED. `websocket in` receives what clients send, `websocket out` broadcasts to them.\n\nThe listener sets port and TLS, the access profile who may connect; both work as for `http in`. Browsers cannot send a key or token when they open a WebSocket, only a user name and password. Pages of other websites may connect only if the listener names them. A message larger than the listener's largest body ends the connection.",
		Icon: "server",
		Tags: []string{"config", "websocket", "server"},
	})
	if err != nil {
		panic(err)
	}
}
