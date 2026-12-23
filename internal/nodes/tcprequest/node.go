// Package tcprequest provides the "tcp request" node implementation -
// connects out, writes msg.payload, half-closes the write side (signaling
// EOF to the peer, the common TCP request/response idiom), and returns
// whatever the peer sends back before closing its own side (or before
// TimeoutMs/maxReplyBytes is hit).
package tcprequest

import (
	"context"
	"fmt"
	"io"
	"net"
	"time"

	"github.com/GrimbiXcode/Go-RED/internal/nodes/base"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/tlsconfig"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

const (
	defaultTimeout = 30 * time.Second
	maxReplyBytes  = 10 << 20 // 10 MiB
)

// Node holds a TCP-request node's configuration.
type Node struct {
	Host      string
	Port      int
	TimeoutMs int64
	// Datatype is "buffer" (default: msg.payload is []byte) or "utf8"
	// (msg.payload is a string) for the reply.
	Datatype string
	// TLS is the ID of a tls-config node; empty: not encrypted.
	TLS string
}

// Start implements registry.Starter: a target flows may not connect to
// shows on the node at once.
func (n *Node) Start(ctx context.Context, _ registry.Output) error {
	base.WarnTarget(ctx, base.Address(n.Host, n.Port))
	return nil
}

func (n *Node) timeout() time.Duration {
	if n.TimeoutMs <= 0 {
		return defaultTimeout
	}
	return time.Duration(n.TimeoutMs) * time.Millisecond
}

// ReceiveTimeout implements registry.TimeLimited.
func (n *Node) ReceiveTimeout() time.Duration { return n.timeout() + time.Second }

// Receive implements registry.InputNode: it connects to Host:Port, writes
// msg.payload, half-closes the connection, and reads the reply until the
// peer closes its side, the reply exceeds maxReplyBytes, TimeoutMs elapses,
// or the per-message context ends (its deadline, if earlier than
// TimeoutMs, is the effective one; its cancellation closes the connection
// so the blocking read returns). The reply replaces msg.payload and msg is
// sent on.
func (n *Node) Receive(ctx context.Context, msg registry.Msg, out registry.Output) error {
	data, err := base.ToBytes(msg["payload"])
	if err != nil {
		return fmt.Errorf("tcp request: %w", err)
	}

	deadline := time.Now().Add(n.timeout())
	if d, ok := ctx.Deadline(); ok && d.Before(deadline) {
		deadline = d
	}

	rt, _ := registry.RuntimeFromContext(ctx)
	registry.AllowNext(ctx) // other requests need not wait for this answer
	conn, err := tlsconfig.Dial(ctx, rt, n.TLS, net.Dialer{Deadline: deadline}, base.Address(n.Host, n.Port))
	if err != nil {
		return fmt.Errorf("tcp request: %w", wrapCtxErr(ctx, err))
	}
	defer conn.Close()
	_ = conn.SetDeadline(deadline)
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	defer stop()

	if _, err := conn.Write(data); err != nil {
		return fmt.Errorf("tcp request: %w", wrapCtxErr(ctx, err))
	}
	if half, ok := conn.(interface{ CloseWrite() error }); ok {
		_ = half.CloseWrite()
	}

	reply, err := io.ReadAll(io.LimitReader(conn, maxReplyBytes))
	if err != nil {
		return fmt.Errorf("tcp request: reading reply: %w", wrapCtxErr(ctx, err))
	}

	if n.Datatype == "utf8" {
		msg["payload"] = string(reply)
	} else {
		msg["payload"] = reply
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
		return fmt.Errorf("tcp request: host is required")
	}
	if n.Port <= 0 || n.Port > 65535 {
		return fmt.Errorf("tcp request: port must be between 1 and 65535")
	}
	switch n.Datatype {
	case "", "buffer", "utf8":
	default:
		return fmt.Errorf("tcp request: unsupported datatype %q", n.Datatype)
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
	if v, ok := config["timeoutMs"].(float64); ok {
		n.TimeoutMs = int64(v)
	}
	n.Datatype = "buffer"
	if v, ok := config["datatype"].(string); ok && v != "" {
		n.Datatype = v
	}
	return n.Validate()
}

func init() {
	reg := registry.GetGlobalRegistry()
	err := reg.RegisterFactory("tcp request", func() registry.Node {
		return &Node{Datatype: "buffer"}
	}, registry.NodeMetadata{
		ID:          "tcp request",
		Type:        "tcp request",
		Name:        "TCP request",
		Description: "Connects out, writes msg.payload, and returns the peer's reply",
		Category:    "network",
		Inputs: []registry.Port{
			{ID: "input", Name: "Input", Description: "Message to send", Required: true},
		},
		Outputs: []registry.Port{
			{ID: "output", Name: "Output", Description: "payload=the peer's reply", Required: true},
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
				"datatype": {
					Type:    "string",
					Default: "buffer",
					Label:   "Data type",
					Order:   3,
					Widget:  "select",
					Options: []registry.Option{{Value: "buffer", Label: "Buffer (base64)"}, {Value: "utf8", Label: "Text (UTF-8)"}},
				},
				"timeoutMs": {
					Type:    "number",
					Default: float64(30000),
					Min:     base.FloatPtr(0),
					Label:   "Timeout",
					Order:   4,
					Widget:  "duration",
					Unit:    "ms",
				},
				"tls": tlsconfig.Property(5),
			},
			Required: []string{"host", "port"},
		},
		Help: "**Sends `msg.payload` over TCP and waits for the reply**, which becomes the outgoing `msg.payload`. With a *TLS configuration* the connection is encrypted; a reply that breaks off without the end TLS prescribes is an error, since a part may be missing.\n\n" + base.NetworkHelp,
		Icon: "arrow-left-right",
		Tags: []string{"network", "tcp", "request"},
	})
	if err != nil {
		panic(err)
	}
}
