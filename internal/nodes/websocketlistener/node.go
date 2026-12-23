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
	"slices"
	"strings"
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

// Node holds a WebSocket-listener node's configuration and connected
// clients.
type Node struct {
	Path string
	// Listener and Auth are IDs of an http-listener and an http-auth node;
	// empty means the default port and no profile.
	Listener, Auth string
	// Roles the caller needs; SubjectParam is a path parameter that must be
	// the caller's name.
	Roles        []string
	SubjectParam string

	onMessage base.Handlers[func(from *Client, data []byte, isText bool)]
	onClient  base.Handlers[func(Event)]

	rt       *registry.NodeRuntime
	timing   timing
	statusMu sync.Mutex

	mu      sync.Mutex
	clients map[string]*Client
	mounted *httpserver.Mounted
	closed  bool
}

// Target says which clients get a message: the one with this ID, those of
// this caller, or all of them if both are empty.
type Target struct{ ID, Subject string }

// Errors of SendTo.
var (
	ErrGone     = errors.New("the client is no longer connected")
	ErrNoClient = errors.New("no client of that name is connected")
)

// Send sends data to every connected client.
func (n *Node) Send(data []byte, isText bool) error {
	return n.SendContext(context.Background(), data, isText)
}

// SendContext sends data to every connected client, bounded by ctx.
func (n *Node) SendContext(ctx context.Context, data []byte, isText bool) error {
	return n.SendTo(ctx, Target{}, data, isText)
}

// SendTo sends data to the clients to names, at the same time, so that a slow
// one does not hold up the others. An already-ended ctx fails immediately,
// and its deadline (if any) bounds each write, as does writeTimeout. All
// clients have been tried when it returns the first error; for a caller it is
// enough if one of its connections got the message.
func (n *Node) SendTo(ctx context.Context, to Target, data []byte, isText bool) error {
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("websocket-listener: %w", err)
	}
	var clients []*Client
	n.mu.Lock()
	for _, c := range n.clients {
		if (to.ID == "" || c.ID == to.ID) && (to.Subject == "" || c.subject() == to.Subject) {
			clients = append(clients, c)
		}
	}
	n.mu.Unlock()
	switch {
	case len(clients) == 0 && to.ID != "":
		return ErrGone
	case len(clients) == 0 && to.Subject != "":
		return fmt.Errorf("%w: %q", ErrNoClient, to.Subject)
	}

	msgType := websocket.BinaryMessage
	if isText {
		msgType = websocket.TextMessage
	}
	errs := make([]error, len(clients))
	var wg sync.WaitGroup
	for i, c := range clients {
		wg.Go(func() { errs[i] = c.write(ctx, msgType, data) })
	}
	wg.Wait()
	var first error
	for _, err := range errs {
		if err == nil && to.Subject != "" {
			return nil
		}
		if first == nil {
			first = err
		}
	}
	return first
}

// OnMessage registers handler to run for every message received from any
// connected client, until remove is called.
func (n *Node) OnMessage(handler func(from *Client, data []byte, isText bool)) (remove func()) {
	return n.onMessage.Add(handler)
}

// OnClient registers handler to run whenever a client connects or its
// connection ends, until remove is called. It returns the clients that are
// connected already; handler does not hear of their connecting.
func (n *Node) OnClient(handler func(Event)) (connected []*Client, remove func()) {
	n.mu.Lock()
	defer n.mu.Unlock()
	for _, c := range n.clients {
		connected = append(connected, c)
	}
	slices.SortFunc(connected, func(a, b *Client) int { return a.Since.Compare(b.Since) })
	return connected, n.onClient.Add(handler)
}

// Count is how many clients are connected.
func (n *Node) Count() int {
	n.mu.Lock()
	defer n.mu.Unlock()
	return len(n.clients)
}

// add takes a client on, unless the node has been closed meanwhile.
func (n *Node) add(c *Client) bool {
	n.mu.Lock()
	if n.closed {
		// Close raced with this upgrade: don't track a connection Close
		// will never see.
		n.mu.Unlock()
		return false
	}
	n.clients[c.ID] = c
	event, handlers := Event{Client: c, Connected: true, Count: len(n.clients)}, n.onClient.All()
	n.mu.Unlock()
	n.tell(event, handlers)
	return true
}

func (n *Node) remove(c *Client, reason string) {
	n.mu.Lock()
	delete(n.clients, c.ID)
	event, handlers := Event{Client: c, Count: len(n.clients), Reason: reason}, n.onClient.All()
	closed := n.closed
	n.mu.Unlock()
	if !closed {
		n.tell(event, handlers)
	}
}

func (n *Node) tell(event Event, handlers []func(Event)) {
	n.status()
	for _, h := range handlers {
		h(event)
	}
}

// status shows how many clients there are. The count is read under statusMu,
// so the last status shown is the latest.
func (n *Node) status() {
	if n.rt == nil {
		return
	}
	n.statusMu.Lock()
	defer n.statusMu.Unlock()
	n.rt.Status(CountStatus(n.Count()))
}

// CountStatus is the status of a node whose listener has count clients.
func CountStatus(count int) registry.Status {
	if count == 0 {
		return registry.Status{Fill: "grey", Shape: "ring", Text: "nobody connected"}
	}
	return registry.Status{Fill: "green", Shape: "dot", Text: fmt.Sprintf("%d connected", count)}
}

func (n *Node) handleUpgrade(w http.ResponseWriter, r *httpserver.Request) {
	conn, err := upgrader.Upgrade(w, r.Request, nil)
	if err != nil {
		return
	}
	c := newClient(conn, r)
	c.timing = n.timing
	if n.rt != nil {
		c.server = n.rt.FlowID + "/" + n.rt.NodeID
	}
	defer c.conn.Close()
	if !n.add(c) {
		return
	}
	done := make(chan struct{})
	defer close(done)
	go c.watch(done)

	// Close closes the connection, which makes read return - that is what
	// ends the handler goroutine on undeploy.
	reason := c.read(func(data []byte, isText bool) {
		for _, h := range n.onMessage.All() {
			h(c, data, isText)
		}
	})
	n.remove(c, reason)
}

// Close unmounts the upgrade handler and says goodbye to every connected
// client, which ends their read loops.
func (n *Node) Close() error {
	n.mu.Lock()
	n.closed = true
	mounted := n.mounted
	n.mounted = nil
	clients := n.clients
	n.clients = nil
	n.mu.Unlock()

	if mounted != nil {
		mounted.Unmount()
	}
	var wg sync.WaitGroup
	for _, c := range clients {
		wg.Go(func() { c.end(websocket.CloseGoingAway, "") })
	}
	wg.Wait()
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
	n.SubjectParam = strings.TrimPrefix(strings.TrimSpace(c.String("subjectParam", "")), ":")
	return n.Validate()
}

// Open implements registry.Opener: it mounts the endpoint.
func (n *Node) Open(rt *registry.NodeRuntime) error {
	listener, profile, err := httpserver.Resolve(rt.GetNode, n.Listener, n.Auth)
	if err != nil {
		return fmt.Errorf("websocket-listener: %w", err)
	}
	ep := httpserver.Endpoint{
		NodeType:     "websocket-listener",
		Method:       http.MethodGet,
		Path:         n.Path,
		Listener:     listener,
		Profile:      profile,
		Roles:        n.Roles,
		SubjectParam: n.SubjectParam,
		Upgrade:      true,
		Handler:      n.handleUpgrade,
	}
	if rt != nil {
		ep.FlowID, ep.NodeID = rt.FlowID, rt.NodeID
	}
	n.mu.Lock()
	n.rt = rt
	if n.timing == (timing{}) {
		n.timing = usualTiming
	}
	n.clients = make(map[string]*Client)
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
	n.status()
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
				"listener":     httpserver.ListenerProperty(2),
				"auth":         httpserver.AuthProperty(3),
				"roles":        httpserver.RolesProperty(4),
				"subjectParam": httpserver.SubjectProperty(5),
			},
			Required: []string{"path"},
		},
		Help: "**WebSocket endpoint** served by Go-RED. `websocket in` receives what clients send and tells who connects, `websocket out` sends to them. The node shows how many are connected.\n\n" +
			"The listener sets port and TLS, the access profile who may connect; both work as for `http in`, as do *Required roles* and *Caller must be*. Browsers cannot send a key or token when they open a WebSocket, only a user name and password. Pages of other websites may connect only if the listener names them.\n\n" +
			"**Open connections are checked again** every minute. One whose token or certificate has expired is closed with code 1008; the client connects again with a new one. Clients that no longer answer are dropped after about a minute. A message may be as large as a request to the listener.",
		Icon: "server",
		Tags: []string{"config", "websocket", "server"},
	})
	if err != nil {
		panic(err)
	}
}
