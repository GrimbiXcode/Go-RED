// Package tcpout provides the "tcp out" node implementation - connects out
// to a remote host:port and writes msg.payload, once per message (a new
// connection per message, not a persistent one reused across
// messages).
//
// Node-RED's tcp out can also act as its own server, broadcasting to every
// client that has connected to it (sharing a "server" concept with a
// matching tcp in on the same host:port); that mode is not implemented
// here - use internal/nodes/tcpin in server mode to receive, and this node
// to send to a specific known remote address. See
// docs/NODE_PALETTE_PLAN.md for this documented scope cut.
package tcpout

import (
	"context"
	"fmt"
	"net"
	"time"

	"github.com/GrimbiXcode/Go-RED/internal/nodes/base"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/tlsconfig"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

const dialTimeout = 10 * time.Second

// Node holds a TCP-out node's configuration.
type Node struct {
	Host string
	Port int
	// TLS is the ID of a tls-config node; empty: not encrypted.
	TLS string
}

// Start implements registry.Starter: a target flows may not connect to
// shows on the node at once.
func (n *Node) Start(ctx context.Context, _ registry.Output) error {
	base.WarnTarget(ctx, base.Address(n.Host, n.Port))
	return nil
}

// Receive implements registry.InputNode: it dials Host:Port, writes
// msg.payload, closes the connection and sends msg on unchanged. The dial
// and the write are both bounded by the per-message context: its deadline
// becomes the connection's write deadline, and its cancellation closes the
// connection so a stalled write returns.
func (n *Node) Receive(ctx context.Context, msg registry.Msg, out registry.Output) error {
	data, err := base.ToBytes(msg["payload"])
	if err != nil {
		return fmt.Errorf("tcp out: %w", err)
	}

	rt, _ := registry.RuntimeFromContext(ctx)
	conn, err := tlsconfig.Dial(ctx, rt, n.TLS, net.Dialer{Timeout: dialTimeout}, base.Address(n.Host, n.Port))
	if err != nil {
		return fmt.Errorf("tcp out: %w", wrapCtxErr(ctx, err))
	}
	defer conn.Close()

	if d, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(d)
	}
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	defer stop()

	if _, err := conn.Write(data); err != nil {
		return fmt.Errorf("tcp out: %w", wrapCtxErr(ctx, err))
	}
	if secure, ok := conn.(*tlsconfig.Conn); ok {
		if err := secure.Confirm(); err != nil {
			return fmt.Errorf("tcp out: %w", wrapCtxErr(ctx, err))
		}
	}
	out.Send(0, msg)
	return nil
}

// wrapCtxErr attaches the context's own error (context.Canceled or
// context.DeadlineExceeded) to a network error that was caused by that
// context ending, so callers can errors.Is against the context error.
func wrapCtxErr(ctx context.Context, err error) error {
	if cerr := ctx.Err(); cerr != nil {
		return fmt.Errorf("%w: %w", cerr, err)
	}
	return err
}

// Validate checks the configuration; SetConfig calls it.
func (n *Node) Validate() error {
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
	n.TLS, _ = config["tls"].(string)
	return n.Validate()
}

func init() {
	reg := registry.GetGlobalRegistry()
	err := reg.RegisterFactory("tcp out", func() registry.Node {
		return &Node{}
	}, registry.NodeMetadata{
		ID:          "tcp out",
		Type:        "tcp out",
		Name:        "TCP out",
		Description: "Connects out to host:port and writes msg.payload (a new connection per message)",
		Category:    "network",
		Inputs: []registry.Port{
			{ID: "input", Name: "Input", Description: "Message to send", Required: true},
		},
		Outputs: []registry.Port{
			{ID: "output", Name: "Output", Description: "Message after a successful send", Required: true},
		},
		ConfigSchema: registry.Schema{
			Properties: map[string]registry.Property{
				"host": {
					Type:    "string",
					Default: "",
					Label:   "Host",
					Order:   1,
					Widget:  "text",
				},
				"port": {
					Type:   "number",
					Min:    base.FloatPtr(1),
					Max:    base.FloatPtr(65535),
					Label:  "Port",
					Order:  2,
					Widget: "number",
				},
				"tls": tlsconfig.Property(3),
			},
			Required: []string{"host", "port"},
		},
		Help: "**Sends `msg.payload` over a TCP connection** to the given host and port, encrypted if a *TLS configuration* is chosen.\n\n" + base.NetworkHelp,
		Icon: "cable",
		Tags: []string{"network", "tcp", "client"},
	})
	if err != nil {
		panic(err)
	}
}
