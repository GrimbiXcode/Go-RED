// Package knxin provides the "knx in" node: a message for every telegram to
// chosen group addresses.
package knxin

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/GrimbiXcode/Go-RED/internal/knx"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/base"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/knxgateway"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

const (
	chosen     = "values"
	everything = "all"
)

// Node holds the configuration.
type Node struct {
	gateway  string
	what     string
	names    []string
	ask      bool
	reporter knxgateway.Reporter
}

// SetConfig implements registry.Node.
func (n *Node) SetConfig(config map[string]any) error {
	c := base.Config(config)
	n.gateway, n.what, n.names, n.ask = c.String("gateway", ""), c.String("what", chosen), base.TrimmedList(c.StringSlice("names")), c.Bool("ask", true)
	if n.gateway == "" {
		return errors.New("knx in: a KNX gateway is required")
	}
	if n.what != chosen && n.what != everything {
		return fmt.Errorf("knx in: unknown choice %q", n.what)
	}
	return nil
}

// Start implements registry.Starter.
func (n *Node) Start(ctx context.Context, out registry.Output) error {
	gateway, rt, err := knxgateway.Find(ctx, n.gateway)
	var tags []knx.Tag
	if err == nil && n.what == chosen {
		tags, err = gateway.Tags(n.names)
	}
	if err != nil {
		return fmt.Errorf("knx in: %w", err)
	}
	base.WarnTarget(ctx, gateway.Target())
	mine := map[knx.Group]bool{}
	for _, t := range tags {
		mine[t.Group] = true
	}
	inbox := base.NewInbox(rt)
	var mu sync.Mutex
	unfit := map[knx.Group]string{} // so that a wrong type is reported once
	event := func(e knx.Event) {
		if n.what == chosen && (!mine[e.Group] || e.Kind == knx.Read) {
			return
		}
		msg, err := message(gateway, e)
		if err != nil {
			mu.Lock()
			known := unfit[e.Group] == err.Error()
			unfit[e.Group] = err.Error()
			mu.Unlock()
			if !known {
				rt.Error(fmt.Errorf("knx in: %w", err), registry.Msg{"topic": msg["topic"], "payload": nil})
			}
			return
		}
		inbox.Put(msg, nil)
	}
	connected := make(chan struct{}, 1)
	state := func(err error) {
		if n.reporter.Report(rt, "connected", err) {
			rt.Error(fmt.Errorf("knx in: %w", err), registry.Msg{"topic": "", "payload": nil})
		}
		if err == nil {
			select {
			case connected <- struct{}{}:
			default:
			}
		}
	}
	defer gateway.Client().Listen(event, state)()
	var asking sync.WaitGroup
	if n.what == chosen && n.ask {
		asking.Go(func() {
			for {
				select {
				case <-ctx.Done():
					return
				case <-connected:
					askAll(ctx, rt, gateway, tags)
				}
			}
		})
	}
	inbox.Run(ctx, out)
	asking.Wait()
	return nil
}

// askAll asks for all values; the answers come like all telegrams.
func askAll(ctx context.Context, rt *registry.NodeRuntime, gateway *knxgateway.Node, tags []knx.Tag) {
	for _, t := range tags {
		err := gateway.Client().Send(ctx, knx.Event{Group: t.Group, Kind: knx.Read})
		if err != nil && ctx.Err() == nil {
			slog.Warn("knx in: cannot ask for the value at the start", "flow", rt.FlowID, "node", rt.NodeID, "value", t.Name, "err", err)
			if !errors.Is(err, knx.ErrNotTaken) {
				return // it asks again after connecting
			}
		}
	}
}

func message(gateway *knxgateway.Node, e knx.Event) (registry.Msg, error) {
	tag, known := gateway.Tag(e.Group)
	if !known {
		tag.Name = e.Group.String()
	}
	msg := registry.Msg{"topic": tag.Name, "payload": nil, "event": e.Kind, "address": e.Group.String(), "source": e.Source.String(), "timestamp": float64(time.Now().UnixMilli())}
	if e.Kind != knx.Read {
		value, err := tag.Type.Decode(e.Data)
		if err != nil {
			return msg, fmt.Errorf("%s: %w", tag.Name, err)
		}
		msg["payload"] = value
		if tag.Unit != "" {
			msg["unit"] = tag.Unit
		}
	}
	return msg, nil
}

func init() {
	when := &registry.Condition{Property: "what", Values: []string{chosen}}
	err := registry.GetGlobalRegistry().RegisterFactory("knx in", func() registry.Node { return &Node{} }, registry.NodeMetadata{
		ID:          "knx in",
		Type:        "knx in",
		Name:        "KNX in",
		Description: "Sends a message for telegrams on the KNX bus",
		Category:    "protocol",
		Icon:        "log-in",
		Tags:        []string{"knx", "eib", "knxnet/ip", "building", "gebäude", "monitor", "industrial"},
		Outputs:     []registry.Port{{ID: "output", Name: "Output", Description: "A message for each telegram", Required: true}},
		ConfigSchema: registry.Schema{
			Properties: map[string]registry.Property{
				"gateway": knxgateway.Property(1),
				"what": {Type: "string", Default: chosen, Label: "Telegrams", Order: 2, Widget: registry.WidgetSelect, Options: []registry.Option{
					{Value: chosen, Label: "With these values"}, {Value: everything, Label: "All, also unknown ones and reads"}}},
				"names": {Type: "array", Default: []any{}, Label: "Names", Order: 3, Widget: registry.WidgetStringList, Placeholder: "temperature", VisibleWhen: when,
					Description: "Empty: all values of the gateway"},
				"ask": {Type: "boolean", Default: true, Label: "Ask for the values at the start", Order: 4, Widget: registry.WidgetBoolean, VisibleWhen: when},
			},
			Required: []string{"gateway"},
		},
		Help: "**Sends a message for every telegram** that brings one of the values, whether a device writes it or answers a question for it.\n\n" +
			"`msg.topic` is the name, `msg.payload` the value and `msg.unit` its unit. `msg.address` is the group address, `msg.source` the device, `msg.event` is `write` or `response` and `msg.timestamp` the time (ms since 1970).\n\n" +
			"- **Ask for the values at the start**: also after each new connection. Devices answer only for group objects with the *Read* flag in the ETS. With many addresses this keeps the bus busy for a while.\n" +
			"- **All telegrams**: to find out what goes on. The topic of an unknown address is the address itself, and the value is a number for up to 6 bits or a buffer. `msg.event` can also be `read`; the payload is `null` then.\n\n" +
			"What `knx out` of the same connection writes does not come here. Take the status address of the device for that.",
	})
	if err != nil {
		panic(err)
	}
}
