// Package tcprequest provides the "tcp request" node implementation -
// connects out, writes msg.payload and returns what the peer answers. Where
// the answer ends says Until: with UntilClose where the peer closes the
// connection (the node half-closes its own side after the request, the
// common idiom), else as in "tcp in" after a line, a delimiter or a number
// of bytes, or after a time. With KeepOpen the requests share a connection,
// one after the other.
package tcprequest

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"sync"
	"time"

	"github.com/GrimbiXcode/Go-RED/internal/nodes/base"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/tcputil"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/tlsconfig"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

const (
	defaultTimeout = 30 * time.Second
	defaultWaitMs  = 500.0
)

// Until values besides tcputil.SplitLine, SplitDelimiter and SplitLength:
// where an answer ends.
const (
	UntilClose = "close" // where the peer closes the connection
	UntilTime  = "time"  // Wait after its first byte
)

// Node holds a TCP-request node's configuration.
type Node struct {
	Host      string
	Port      int
	TimeoutMs int64
	// Framing.Split is one of the Until values.
	Framing tcputil.Framing
	// Wait is how long an answer is collected with UntilTime.
	Wait time.Duration
	// KeepOpen uses one connection for all requests.
	KeepOpen bool
	// Datatype is "buffer" (default: msg.payload is []byte) or "utf8"
	// (msg.payload is a string) for the reply.
	Datatype string
	// TLS is the ID of a tls-config node; empty: not encrypted.
	TLS string

	once sync.Once
	line *line // the open connection
}

// Close implements registry.Closer.
func (n *Node) Close() error {
	n.keeper().end()
	return nil
}

func (n *Node) keeper() *line {
	n.once.Do(func() { n.line = &line{turn: make(chan struct{}, 1)} })
	return n.line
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

// Receive implements registry.InputNode: it writes msg.payload to Host:Port
// and reads the reply until it is complete, TimeoutMs elapses, or the
// per-message context ends (its deadline, if earlier than TimeoutMs, is the
// effective one; its cancellation closes the connection so the blocking read
// returns). The reply replaces msg.payload and msg is sent on.
func (n *Node) Receive(ctx context.Context, msg registry.Msg, out registry.Output) error {
	data, err := base.ToBytes(msg["payload"])
	if err != nil {
		return fmt.Errorf("tcp request: %w", err)
	}

	deadline := time.Now().Add(n.timeout())
	if d, ok := ctx.Deadline(); ok && d.Before(deadline) {
		deadline = d
	}
	registry.AllowNext(ctx) // other requests need not wait for this answer

	line := &line{turn: make(chan struct{}, 1)}
	if n.KeepOpen {
		line = n.keeper()
	}
	if err := line.take(ctx, deadline); err != nil {
		return fmt.Errorf("tcp request: waiting for the requests before: %w", err)
	}
	defer line.give()
	reply, err := n.ask(ctx, line, data, deadline)
	if err != nil || !n.KeepOpen {
		line.close() // what is left of a reply must not answer the next request
	}
	if err != nil {
		return fmt.Errorf("tcp request: %w", tcputil.CtxErr(ctx, err))
	}
	msg["payload"] = tcputil.Payload(reply, n.Datatype)
	out.Send(0, msg)
	return nil
}

// ask sends data and reads the reply. The caller has the turn on line.
func (n *Node) ask(ctx context.Context, line *line, data []byte, deadline time.Time) ([]byte, error) {
	if line.conn != nil && !line.usable() {
		line.close()
	}
	if line.conn == nil {
		rt, _ := registry.RuntimeFromContext(ctx)
		conn, err := tlsconfig.Dial(ctx, rt, n.TLS, net.Dialer{Deadline: deadline}, base.Address(n.Host, n.Port))
		if err != nil {
			return nil, err
		}
		if err := line.open(conn, tcputil.NewReader(conn, n.framing())); err != nil {
			return nil, err
		}
	}
	conn := line.conn
	_ = conn.SetDeadline(deadline)
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stop()

	if _, err := conn.Write(data); err != nil {
		return nil, err
	}
	if n.Framing.Split == UntilTime {
		return n.collect(line, deadline)
	}
	if half, ok := conn.(interface{ CloseWrite() error }); ok && n.Framing.Split == UntilClose {
		_ = half.CloseWrite()
	}
	reply, err := line.reader.Next()
	if err == io.EOF && n.Framing.Split != UntilClose {
		return nil, fmt.Errorf("the connection ended before the reply was complete (%d bytes)", len(reply))
	}
	if err != nil && err != io.EOF {
		return nil, fmt.Errorf("reading reply: %w", err)
	}
	return reply, nil
}

// framing is n.Framing as the reader knows it.
func (n *Node) framing() tcputil.Framing {
	switch n.Framing.Split {
	case UntilClose:
		return tcputil.Framing{Split: tcputil.SplitWhole}
	case UntilTime:
		return tcputil.Framing{Split: tcputil.SplitNone}
	}
	return n.Framing
}

// collect reads what comes within n.Wait after the first bytes.
func (n *Node) collect(line *line, deadline time.Time) ([]byte, error) {
	var reply []byte
	for {
		piece, err := line.reader.Next()
		if len(reply)+len(piece) > tcputil.MaxFrame {
			return nil, tcputil.ErrTooLong
		}
		if len(reply) == 0 && len(piece) > 0 {
			if end := time.Now().Add(n.Wait); end.Before(deadline) {
				_ = line.conn.SetReadDeadline(end)
			}
		}
		reply = append(reply, piece...)
		if err == nil {
			continue
		}
		if len(reply) > 0 && (err == io.EOF || errors.Is(err, os.ErrDeadlineExceeded)) {
			return reply, nil
		}
		if err == io.EOF {
			err = errors.New("the connection ended without a reply")
		}
		return nil, fmt.Errorf("reading reply: %w", err)
	}
}

// Validate checks the configuration; SetConfig calls it.
func (n *Node) Validate() error {
	if n.Host == "" {
		return fmt.Errorf("tcp request: host is required")
	}
	if n.Port <= 0 || n.Port > 65535 {
		return fmt.Errorf("tcp request: port must be between 1 and 65535")
	}
	switch n.Framing.Split {
	case UntilClose:
		if n.KeepOpen {
			return fmt.Errorf("tcp request: the connection cannot stay open if its end is the end of the reply")
		}
	case UntilTime:
		if n.Wait <= 0 {
			return fmt.Errorf("tcp request: say how long to collect the reply")
		}
	case tcputil.SplitLine, tcputil.SplitDelimiter, tcputil.SplitLength:
		if err := n.Framing.Validate(); err != nil {
			return fmt.Errorf("tcp request: %w", err)
		}
	default:
		return fmt.Errorf("tcp request: unknown end of a reply %q", n.Framing.Split)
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
	if err := n.Framing.Configure(config, "until", UntilClose); err != nil {
		return fmt.Errorf("tcp request: %w", err)
	}
	c := base.Config(config)
	n.Wait = time.Duration(c.Float("waitMs", defaultWaitMs) * float64(time.Millisecond))
	n.KeepOpen = c.Bool("keepOpen", false) && n.Framing.Split != UntilClose // hidden then
	n.Datatype = "buffer"
	if v, ok := config["datatype"].(string); ok && v != "" {
		n.Datatype = v
	}
	return n.Validate()
}

func schema() map[string]registry.Property {
	return map[string]registry.Property{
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
			Options: []registry.Option{{Value: "buffer", Label: "Buffer"}, {Value: "utf8", Label: "Text (UTF-8)"}},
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
		"until": {
			Type:    "string",
			Default: UntilClose,
			Label:   "The reply ends",
			Order:   5,
			Widget:  registry.WidgetSelect,
			Options: []registry.Option{
				{Value: UntilClose, Label: "When the other side closes the connection"}, {Value: tcputil.SplitLine, Label: "With the line"},
				{Value: tcputil.SplitDelimiter, Label: "At a delimiter"}, {Value: tcputil.SplitLength, Label: "After a number of bytes"},
				{Value: UntilTime, Label: "A time after it began"},
			},
		},
		"waitMs": {
			Type:        "number",
			Default:     defaultWaitMs,
			Min:         base.FloatPtr(1),
			Label:       "Collect it for",
			Order:       9,
			Widget:      registry.WidgetDuration,
			Unit:        "ms",
			VisibleWhen: &registry.Condition{Property: "until", Values: []string{UntilTime}},
		},
		"keepOpen": {
			Type:        "boolean",
			Default:     false,
			Label:       "Keep the connection open",
			Order:       10,
			Widget:      registry.WidgetBoolean,
			VisibleWhen: &registry.Condition{Property: "until", Values: []string{tcputil.SplitLine, tcputil.SplitDelimiter, tcputil.SplitLength, UntilTime}},
			Description: "The requests then wait for each other",
		},
		"tls": tlsconfig.Property(11),
	}
}

func init() {
	properties := schema()
	tcputil.AddProperties(properties, "until", 6)
	reg := registry.GetGlobalRegistry()
	err := reg.RegisterFactory("tcp request", func() registry.Node {
		return &Node{Datatype: "buffer", Framing: tcputil.Framing{Split: UntilClose}}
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
			Properties: properties,
			Required:   []string{"host", "port"},
		},
		Help: "**Sends `msg.payload` over TCP and waits for the reply**, which becomes the outgoing `msg.payload`. The node adds nothing to the request, so end it as the device expects.\n\n*The reply ends* tells when it is complete. Many servers close the connection then; the node ends its own side after the request to let them. Devices that stay connected mark the end of a telegram, e.g. with a line break or with `\\x03` (ETX), or always send the same number of bytes. If nothing marks the end, collect what comes for a short time. A reply can have 10 MiB; one that breaks off is an error.\n\n*Keep the connection open* spares devices a new connection for every request, and many allow only one. The requests are then sent one after the other, and the timeout includes waiting for those before. After an error or if the device closed it, the node connects again.\n\nWith a *TLS configuration* the connection is encrypted; a reply that breaks off without the end TLS prescribes is an error, since a part may be missing.\n\n" + base.NetworkHelp,
		Icon: "arrow-left-right",
		Tags: []string{"network", "tcp", "request"},
	})
	if err != nil {
		panic(err)
	}
}
