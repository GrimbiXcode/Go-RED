// Package udpin provides the "udp in" node implementation - listens for
// UDP datagrams on Port and sends one message per received datagram. It is
// a source node (registry.Starter only) without an input port.
//
// Node-RED's udp in also supports joining a multicast group; that is not
// implemented here (unicast/broadcast reception only) - see
// docs/NODE_PALETTE_PLAN.md for this documented scope cut.
package udpin

import (
	"context"
	"fmt"
	"net"

	"github.com/GrimbiXcode/Go-RED/internal/nodes/base"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

const maxDatagramBytes = 65535

// Node holds a UDP-in node's configuration.
type Node struct {
	Port int
	// Datatype is "buffer" (default: msg.payload is []byte) or "utf8"
	// (msg.payload is a string).
	Datatype string
}

// Start implements registry.Starter: it listens on Port and sends one
// message per received datagram until ctx is cancelled.
func (n *Node) Start(ctx context.Context, out registry.Output) error {
	addr, err := net.ResolveUDPAddr("udp", fmt.Sprintf(":%d", n.Port))
	if err != nil {
		return fmt.Errorf("udp in: %w", err)
	}
	conn, err := net.ListenUDP("udp", addr)
	if err != nil {
		return fmt.Errorf("udp in: %w", err)
	}

	// The system throws datagrams away unseen when nobody reads them, so
	// read on while the flow is full and count what does not fit.
	rt, _ := registry.RuntimeFromContext(ctx)
	inbox := base.NewInbox(rt)
	runCtx, stop := context.WithCancel(ctx)
	defer stop()
	passed := make(chan struct{})
	go func() {
		defer close(passed)
		inbox.Run(runCtx, out)
	}()

	done := make(chan struct{})
	go func() {
		defer close(done)
		buf := make([]byte, maxDatagramBytes)
		for {
			nRead, remote, err := conn.ReadFromUDP(buf)
			if nRead > 0 {
				inbox.Put(n.buildMessage(buf[:nRead], remote), nil)
			}
			if err != nil {
				return
			}
		}
	}()

	select {
	case <-ctx.Done():
		conn.Close()
		<-done
	case <-done:
	}
	stop()
	<-passed
	return nil
}

func (n *Node) buildMessage(data []byte, remote *net.UDPAddr) registry.Msg {
	var payload interface{} = append([]byte(nil), data...)
	if n.Datatype == "utf8" {
		payload = string(data)
	}
	return registry.Msg{
		"payload": payload,
		"ip":      remote.IP.String(),
		"port":    float64(remote.Port),
	}
}

// Validate checks the configuration; SetConfig calls it.
func (n *Node) Validate() error {
	if n.Port <= 0 || n.Port > 65535 {
		return fmt.Errorf("udp in: port must be between 1 and 65535")
	}
	switch n.Datatype {
	case "", "buffer", "utf8":
	default:
		return fmt.Errorf("udp in: unsupported datatype %q", n.Datatype)
	}
	return nil
}

// SetConfig implements registry.Node.
func (n *Node) SetConfig(config map[string]any) error {
	if v, ok := config["port"].(float64); ok {
		n.Port = int(v)
	}
	n.Datatype = "buffer"
	if v, ok := config["datatype"].(string); ok && v != "" {
		n.Datatype = v
	}
	return n.Validate()
}

func init() {
	reg := registry.GetGlobalRegistry()
	err := reg.RegisterFactory("udp in", func() registry.Node {
		return &Node{Datatype: "buffer"}
	}, registry.NodeMetadata{
		ID:          "udp in",
		Type:        "udp in",
		Name:        "UDP in",
		Description: "Listens for UDP datagrams and emits one message per received datagram",
		Category:    "network",
		Inputs:      []registry.Port{},
		Outputs: []registry.Port{
			{ID: "output", Name: "Output", Description: "One message per received datagram", Required: true},
		},
		ConfigSchema: registry.Schema{
			Properties: map[string]registry.Property{
				"port": {
					Type:   "number",
					Min:    base.FloatPtr(1),
					Max:    base.FloatPtr(65535),
					Label:  "Port",
					Order:  1,
					Widget: "number",
				},
				"datatype": {
					Type:    "string",
					Default: "buffer",
					Label:   "Data type",
					Order:   2,
					Widget:  "select",
					Options: []registry.Option{{Value: "buffer", Label: "Buffer (base64)"}, {Value: "utf8", Label: "Text (UTF-8)"}},
				},
			},
			Required: []string{"port"},
		},
		Help: "**Receives UDP datagrams** on a port. Each datagram becomes a message with `msg.payload` and `msg.ip`/`msg.port` of the sender.",
		Icon: "satellite-dish",
		Tags: []string{"network", "udp", "server"},
	})
	if err != nil {
		panic(err)
	}
}
