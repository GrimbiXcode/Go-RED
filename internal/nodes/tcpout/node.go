// Package tcpout provides the "tcp out" node implementation. It writes
// msg.payload to a host:port it connects to, for every message anew or with
// KeepOpen over one connection, or to connections of "tcp in" nodes: the one
// a message came from (msg._session) or all of the same flow.
//
// Node-RED's tcp out can also listen itself; here a "tcp in" node in server
// mode does that, and this node sends to all of its connections.
package tcpout

import (
	"context"
	"errors"
	"fmt"
	"net"
	"slices"
	"sync"
	"time"

	"github.com/GrimbiXcode/Go-RED/internal/nodes/base"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/tcputil"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/tlsconfig"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

const dialTimeout = 10 * time.Second

// Mode values: where a message goes.
const (
	ModeClient = "client" // to Host:Port
	ModeReply  = "reply"  // back to where it came from
	ModeAll    = "all"    // to all connections of the flow's tcp in nodes
)

// Node holds a TCP-out node's configuration.
type Node struct {
	Mode string
	Host string
	Port int
	// TLS is the ID of a tls-config node; empty: not encrypted.
	TLS string
	// KeepOpen sends all messages over one connection, with ModeClient.
	KeepOpen bool
	// CloseAfter closes the connection after a message, with the others.
	CloseAfter bool

	once sync.Once
	line *line // the open connection
}

// Start implements registry.Starter: a target flows may not connect to
// shows on the node at once.
func (n *Node) Start(ctx context.Context, _ registry.Output) error {
	if n.Mode == ModeClient {
		base.WarnTarget(ctx, base.Address(n.Host, n.Port))
		return nil
	}
	if rt, ok := base.Runtime(ctx); ok {
		defer tcputil.Answering(rt.FlowID)()
	}
	<-ctx.Done()
	return nil
}

// Close implements registry.Closer.
func (n *Node) Close() error {
	n.keeper().end()
	return nil
}

func (n *Node) keeper() *line {
	n.once.Do(func() { n.line = newLine() })
	return n.line
}

// Receive implements registry.InputNode: it writes msg.payload and sends msg
// on unchanged. Connecting and writing are both bounded by the per-message
// context. msg.reset true closes the connection instead.
func (n *Node) Receive(ctx context.Context, msg registry.Msg, out registry.Output) error {
	if err := n.send(ctx, msg); err != nil {
		return fmt.Errorf("tcp out: %w", err)
	}
	out.Send(0, msg)
	return nil
}

func (n *Node) send(ctx context.Context, msg registry.Msg) error {
	reset := msg["reset"] == true
	var data []byte
	if !reset {
		var err error
		if data, err = base.ToBytes(msg["payload"]); err != nil {
			return err
		}
	}
	rt, _ := registry.RuntimeFromContext(ctx)
	switch n.Mode {
	case ModeReply:
		conn, err := tcputil.Find(msg)
		if err != nil {
			return err
		}
		if !reset {
			err = conn.Write(ctx, data)
		}
		if reset || n.CloseAfter {
			conn.Close()
		}
		return err
	case ModeAll:
		if rt == nil {
			return nil
		}
		return n.toAll(ctx, tcputil.OfFlow(rt.FlowID), data, reset)
	}
	dial := func() (net.Conn, error) {
		conn, err := tlsconfig.Dial(ctx, rt, n.TLS, net.Dialer{Timeout: dialTimeout}, base.Address(n.Host, n.Port))
		return conn, tcputil.CtxErr(ctx, err)
	}
	if n.KeepOpen {
		if reset {
			return n.keeper().drop(ctx)
		}
		return n.keeper().write(ctx, dial, data)
	}
	if reset {
		return nil
	}
	conn, err := dial()
	if err != nil {
		return err
	}
	defer conn.Close()
	if err := tcputil.Write(ctx, conn, data); err != nil {
		return err
	}
	if secure, ok := conn.(*tlsconfig.Conn); ok {
		stop := context.AfterFunc(ctx, func() { conn.Close() })
		defer stop()
		return tcputil.CtxErr(ctx, secure.Confirm())
	}
	return nil
}

// toAll writes to every connection at once, so that a slow one does not hold
// up the others.
func (n *Node) toAll(ctx context.Context, conns []*tcputil.Conn, data []byte, reset bool) error {
	errs := make([]error, len(conns))
	var all sync.WaitGroup
	for i, conn := range conns {
		all.Go(func() {
			if !reset {
				errs[i] = conn.Write(ctx, data)
			}
			if reset || n.CloseAfter {
				conn.Close()
			}
		})
	}
	all.Wait()
	failed := slices.DeleteFunc(errs, func(err error) bool {
		return err == nil || errors.Is(err, tcputil.ErrGone) // it left just now
	})
	if len(failed) > 0 {
		return fmt.Errorf("%d of %d connections: %w", len(failed), len(conns), failed[0])
	}
	return nil
}

// Validate checks the configuration; SetConfig calls it.
func (n *Node) Validate() error {
	switch n.Mode {
	case ModeReply, ModeAll:
		return nil
	case ModeClient:
	default:
		return fmt.Errorf("tcp out: unknown mode %q", n.Mode)
	}
	if n.Host == "" {
		return fmt.Errorf("tcp out: host is required")
	}
	if n.Port <= 0 || n.Port > 65535 {
		return fmt.Errorf("tcp out: port must be between 1 and 65535")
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
	c := base.Config(config)
	n.Mode = c.String("mode", ModeClient)
	n.TLS = c.String("tls", "")
	n.KeepOpen = c.Bool("keepOpen", false)
	n.CloseAfter = c.Bool("closeAfter", false)
	return n.Validate()
}

var clientOnly, answersOnly = &registry.Condition{Property: "mode", Values: []string{ModeClient}}, &registry.Condition{Property: "mode", Values: []string{ModeReply, ModeAll}}

func tlsProperty() registry.Property {
	p := tlsconfig.Property(4)
	p.VisibleWhen = clientOnly
	return p
}

func init() {
	reg := registry.GetGlobalRegistry()
	err := reg.RegisterFactory("tcp out", func() registry.Node {
		return &Node{Mode: ModeClient}
	}, registry.NodeMetadata{
		ID:          "tcp out",
		Type:        "tcp out",
		Name:        "TCP out",
		Description: "Writes msg.payload to host:port, or answers on the connections of tcp in nodes",
		Category:    "network",
		Inputs: []registry.Port{
			{ID: "input", Name: "Input", Description: "Message to send", Required: true},
		},
		Outputs: []registry.Port{
			{ID: "output", Name: "Output", Description: "Message after a successful send", Required: true},
		},
		ConfigSchema: registry.Schema{
			Properties: map[string]registry.Property{
				"mode": {
					Type:    "string",
					Default: ModeClient,
					Label:   "Send",
					Order:   1,
					Widget:  registry.WidgetSelect,
					Options: []registry.Option{{Value: ModeClient, Label: "To a host"}, {Value: ModeReply, Label: "Back to where the message came from"}, {Value: ModeAll, Label: "To all that are connected to this flow"}},
				},
				"host": {
					Type:        "string",
					Default:     "",
					Label:       "Host",
					Order:       2,
					Widget:      "text",
					VisibleWhen: clientOnly,
				},
				"port": {
					Type:        "number",
					Min:         base.FloatPtr(1),
					Max:         base.FloatPtr(65535),
					Label:       "Port",
					Order:       3,
					Widget:      "number",
					VisibleWhen: clientOnly,
				},
				"tls": tlsProperty(),
				"keepOpen": {
					Type:        "boolean",
					Default:     false,
					Label:       "Keep the connection open",
					Order:       5,
					Widget:      registry.WidgetBoolean,
					VisibleWhen: clientOnly,
					Description: "Otherwise every message has its own",
				},
				"closeAfter": {
					Type:        "boolean",
					Default:     false,
					Label:       "Close the connection afterwards",
					Order:       6,
					Widget:      registry.WidgetBoolean,
					VisibleWhen: answersOnly,
				},
			},
			Required: []string{"host", "port"},
		},
		Help: "**Sends `msg.payload` over TCP.** It adds nothing to it, so end your messages as the receiver expects, e.g. with a line break.\n\n- **To a host**: connects to the given host and port, encrypted if a *TLS configuration* is chosen, for every message anew or over a connection that stays open. It opens again with the next message if the other side closed it.\n- **Back to where the message came from**: answers on the connection of the `tcp in` node that the message is from, which it knows by `msg._session`. *Close the connection afterwards* suits clients that wait for the end.\n- **To all that are connected to this flow**: every connection of its `tcp in` nodes, also those that they opened themselves.\n\n`msg.reset` set to true sends nothing and closes the connection. That a message was sent does not mean the receiver has handled it; TCP does not tell. If you need to know, have it answer and use `tcp request`.\n\n" + base.NetworkHelp,
		Icon: "cable",
		Tags: []string{"network", "tcp", "client"},
	})
	if err != nil {
		panic(err)
	}
}
