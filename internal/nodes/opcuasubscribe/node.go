// Package opcuasubscribe provides the "opcua subscribe" node: a message for
// every change of values of an OPC UA server.
package opcuasubscribe

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/GrimbiXcode/Go-RED/internal/nodes/base"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/opcuaendpoint"
	"github.com/GrimbiXcode/Go-RED/internal/opcua"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

const (
	minInterval = 10 * time.Millisecond
	maxQueue    = 10000
)

// Node holds the configuration.
type Node struct {
	endpoint string
	names    []string
	bad      string
	sub      opcua.Subscription
	reporter opcuaendpoint.Reporter
}

// SetConfig implements registry.Node.
func (n *Node) SetConfig(config map[string]any) error {
	c := base.Config(config)
	n.endpoint, n.names, n.bad = c.String("endpoint", ""), base.TrimmedList(c.StringSlice("names")), c.String("bad", opcuaendpoint.BadIsError)
	n.sub = opcua.Subscription{Publish: c.Duration("intervalMs", time.Second), Sample: c.Duration("sampleMs", 0), Queue: c.Int("queue", 10), Deadband: c.Float("deadband", 0)}
	switch {
	case n.endpoint == "":
		return fmt.Errorf("opcua subscribe: an OPC UA endpoint is required")
	case n.bad != opcuaendpoint.BadIsError && n.bad != opcuaendpoint.BadIsNull:
		return fmt.Errorf("opcua subscribe: unknown choice %q for bad values", n.bad)
	case n.sub.Publish < minInterval || n.sub.Sample != 0 && n.sub.Sample < minInterval:
		return fmt.Errorf("opcua subscribe: the intervals must be at least %v", minInterval)
	case n.sub.Queue < 1 || n.sub.Queue > maxQueue:
		return fmt.Errorf("opcua subscribe: the server can keep 1 to %d changes", maxQueue)
	case !(n.sub.Deadband >= 0):
		return fmt.Errorf("opcua subscribe: the smallest change must not be negative")
	}
	return nil
}

// Start implements registry.Starter.
func (n *Node) Start(ctx context.Context, out registry.Output) error {
	endpoint, rt, err := opcuaendpoint.Find(ctx, n.endpoint)
	var values []opcuaendpoint.Value
	if err == nil {
		values, err = endpoint.Values(n.names)
	}
	if err != nil {
		return fmt.Errorf("opcua subscribe: %w", err)
	}
	base.WarnTarget(ctx, endpoint.Target())
	sub := n.sub
	for _, v := range values {
		sub.Values = append(sub.Values, opcua.Watched{Name: v.Name, Address: v.Address})
	}
	// Other nodes wait for the same connection, so nothing may hold it up.
	inbox := base.NewInbox(rt)
	bad := map[int]opcua.Status{} // what is reported
	dropped := false
	change := func(c opcua.Change) {
		v := values[c.Index]
		if c.Dropped && !dropped {
			dropped = true
			slog.Warn("opcua subscribe: a value changes more often than the server keeps changes; some are missing", "flow", rt.FlowID, "node", rt.NodeID, "value", v.Name)
		}
		if !c.Status.Good() && n.bad == opcuaendpoint.BadIsError {
			if bad[c.Index] != c.Status {
				bad[c.Index] = c.Status
				rt.Error(fmt.Errorf("opcua subscribe: %s: %w", v.Name, c.Status), registry.Msg{"topic": v.Name, "payload": nil})
			}
			return
		}
		delete(bad, c.Index)
		at := c.Time
		if at.IsZero() {
			at = time.Now()
		}
		msg := registry.Msg{"topic": v.Name, "payload": c.Value.Value, "timestamp": float64(at.UnixMilli())}
		if v.Unit != "" {
			msg["unit"] = v.Unit
		}
		opcuaendpoint.Quality(msg, c.Value)
		inbox.Put(msg, nil)
	}
	state := func(err error) {
		if n.reporter.Report(rt, "subscribed", err) {
			rt.Error(fmt.Errorf("opcua subscribe: %w", err), registry.Msg{"topic": "", "payload": nil})
		}
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		inbox.Run(ctx, out)
	}()
	endpoint.Client().Subscribe(ctx, sub, change, state)
	<-done
	return nil
}

func init() {
	err := registry.GetGlobalRegistry().RegisterFactory("opcua subscribe", func() registry.Node { return &Node{} }, registry.NodeMetadata{
		ID:          "opcua subscribe",
		Type:        "opcua subscribe",
		Name:        "OPC UA subscribe",
		Description: "Sends a message for every change of values of an OPC UA server",
		Category:    "protocol",
		Icon:        "activity",
		Tags:        []string{"opc", "opcua", "opc-ua", "plc", "sps", "monitor", "changes", "industrial"},
		Outputs:     []registry.Port{{ID: "output", Name: "Output", Description: "A message for each change", Required: true}},
		ConfigSchema: registry.Schema{
			Properties: map[string]registry.Property{
				"endpoint": opcuaendpoint.Property(1),
				"names": {Type: "array", Default: []any{}, Label: "Names", Order: 2, Widget: registry.WidgetStringList, Placeholder: "speed",
					Description: "Empty: all values of the endpoint"},
				"bad":        opcuaendpoint.BadProperty(3),
				"intervalMs": {Type: "number", Default: float64(1000), Min: base.FloatPtr(10), Label: "Send changes every", Group: "Changes", Order: 4, Widget: registry.WidgetDuration, Unit: "ms"},
				"sampleMs":   {Type: "number", Default: float64(0), Min: base.FloatPtr(0), Label: "Look at the values every", Group: "Changes", Order: 5, Widget: registry.WidgetDuration, Unit: "ms", Description: "0: as often as it sends"},
				"queue":      {Type: "number", Default: float64(10), Min: base.FloatPtr(1), Max: base.FloatPtr(maxQueue), Label: "Changes to keep for each value", Group: "Changes", Order: 6, Widget: registry.WidgetNumber, Description: "Between two times of sending; 1: the latest"},
				"deadband":   {Type: "number", Default: float64(0), Min: base.FloatPtr(0), Label: "Smallest change of numbers", Group: "Changes", Order: 7, Widget: registry.WidgetNumber, Description: "0: every change"},
			},
			Required: []string{"endpoint"},
		},
		Help: "**Sends a message for every change of the values of an OPC UA endpoint.** The server watches the values and tells of changes, so this is quicker than reading again and again.\n\n" +
			"`msg.topic` is the name, `msg.payload` the value, `msg.unit` its unit, `msg.timestamp` when it changed by the clock of the server (ms since 1970) and `msg.quality` how good the server calls it (`good`, `uncertain`, `bad`).\n\n" +
			"- **At the start**, and whenever the connection has to be made again, there is a message for each value as it is then. What changed while the connection was away is missing, unless the server has kept it: after a short interruption many do.\n" +
			"- **Changes to keep**: if values change between two times of sending, the server keeps that many. To see every step of a fast value, look at it often and keep enough changes. Servers may set limits of their own.\n" +
			"- **Bad values**: *Report an error* gives one error for `catch` when a value becomes bad, and messages again once it is good. With *Send null*, `msg.status` has the reason.\n\n" +
			"A value the server does not know is in the status of the node and an error for `catch`; the others arrive all the same. Every 30 seconds the node asks for it again.",
	})
	if err != nil {
		panic(err)
	}
}
