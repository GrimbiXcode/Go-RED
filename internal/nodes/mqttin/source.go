package mqttin

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/GrimbiXcode/Go-RED/internal/hostguard"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/base"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/mqttbroker"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

// Values of Confirmation.Confirm.
const (
	ConfirmTaken = "taken"
	ConfirmNext  = "next"
	ConfirmNodes = "nodes"
)

// Confirmation is when a message is acknowledged to the broker; Nodes and
// Timeout belong to ConfirmNodes.
type Confirmation struct {
	Confirm string
	Nodes   []string
	Timeout time.Duration
}

// ReadConfirmation reads the settings that AddConfirmation describes.
func ReadConfirmation(c base.Config) Confirmation {
	return Confirmation{
		Confirm: c.String("confirm", ConfirmTaken),
		Nodes:   c.StringSlice("nodes"),
		Timeout: time.Duration(c.Int64("timeoutMs", 60000)) * time.Millisecond,
	}
}

// Validate checks the settings.
func (c Confirmation) Validate() error {
	switch c.Confirm {
	case "", ConfirmTaken, ConfirmNext:
	case ConfirmNodes:
		if len(c.Nodes) == 0 {
			return errors.New("choose the node that confirms the messages")
		}
		if c.Timeout < time.Second {
			return errors.New("the wait for the confirmation must be a second at least")
		}
	default:
		return fmt.Errorf("unknown value %q for confirm", c.Confirm)
	}
	return nil
}

// AddConfirmation adds the settings to the properties of a node; order is the
// first free place.
func AddConfirmation(properties map[string]registry.Property, order int) map[string]registry.Property {
	nodes := &registry.Condition{Property: "confirm", Values: []string{ConfirmNodes}}
	properties["confirm"] = registry.Property{Type: "string", Default: ConfirmTaken, Label: "Acknowledge to the broker when", Order: order, Widget: registry.WidgetSelect,
		Options: []registry.Option{
			{Value: ConfirmTaken, Label: "The flow has taken the message"},
			{Value: ConfirmNext, Label: "The next node has finished"},
			{Value: ConfirmNodes, Label: "A chosen node has finished"},
		}, Description: "From QoS 1. Until then the broker keeps it"}
	properties["nodes"] = registry.Property{Type: "array", Default: []any{}, Label: "Nodes that confirm", Order: order + 1, Widget: registry.WidgetNodeSelect, Multiple: true,
		VisibleWhen: nodes, Description: "One of them is enough"}
	properties["timeoutMs"] = registry.Property{Type: "number", Default: 60000.0, Min: base.FloatPtr(1000), Label: "Wait at most", Order: order + 2, Widget: registry.WidgetDuration, Unit: "ms",
		VisibleWhen: nodes, Description: "Then the message is acknowledged with an error"}
	return properties
}

// Source passes messages from a broker to a flow. "mqtt in" is one with its
// settings; other nodes that receive over a broker use it, too.
type Source struct {
	Name    string // of the node type, for errors
	Broker  string // ID of the mqtt-broker node
	Filters []string
	QoS     byte
	Label   string // what the status shows behind "connected"
	Confirmation
	// Decode makes a message for the flow; receipt is told what became of
	// it, usually msg itself. Without a message Decode has dealt with msg.
	// With an error the message goes to catch nodes and is acknowledged.
	Decode func(msg *mqttbroker.Message) (out registry.Msg, receipt base.Receipt, err error)

	tracker *tracker // nil with ConfirmTaken
}

// Open has to be called in registry.Opener.Open, before other nodes run.
func (s *Source) Open(rt *registry.NodeRuntime) {
	if s.Confirm == ConfirmNext || s.Confirm == ConfirmNodes {
		s.tracker = newTracker(s, rt)
	}
}

// Run subscribes at the broker node and sends one message per received
// publish, until ctx is cancelled. Then the subscriptions end, also if the
// connection stays up for other nodes.
func (s *Source) Run(ctx context.Context, out registry.Output) error {
	rt, ok := registry.RuntimeFromContext(ctx)
	if !ok {
		return fmt.Errorf("%s: no runtime available", s.Name)
	}
	broker, err := mqttbroker.Find(rt, s.Broker)
	if err != nil {
		return fmt.Errorf("%s: %w", s.Name, err)
	}

	// The callback must not wait: the connection may be shared with an
	// "mqtt out" of this flow. A message is acknowledged once the flow took
	// it or is through with it, so the broker holds back more (from QoS 1)
	// while the flow is full.
	inbox := base.NewInbox(rt)
	passed := make(chan struct{})
	go func() {
		defer close(passed)
		if s.tracker == nil {
			inbox.Run(ctx, out)
			return
		}
		inbox.Each(ctx, func(msg registry.Msg, r base.Receipt) { s.tracker.send(ctx, inbox, msg, r) })
	}()

	var ends []func()
	for _, filter := range s.Filters {
		ends = append(ends, broker.Subscribe(mqttbroker.Subscription{
			Filter: filter,
			QoS:    s.QoS,
			Message: func(msg *mqttbroker.Message) {
				if ctx.Err() != nil {
					inbox.Return(msg)
					return
				}
				out, receipt, err := s.Decode(msg)
				switch {
				case err != nil:
					rt.Error(fmt.Errorf("%s: message on %q: %w", s.Name, msg.Topic, err), out)
					msg.Ack()
				case out != nil:
					inbox.Put(out, receipt)
				}
			},
			Connected: func(connected bool) {
				if ctx.Err() == nil {
					rt.Status(ConnectedStatus(connected, s.Label))
				}
			},
			Failed: func(err error) {
				if ctx.Err() == nil {
					rt.Status(FailedStatus(broker, err))
					rt.Error(fmt.Errorf("%s: subscribe to %q: %w", s.Name, filter, err), nil)
				}
			},
		}))
	}
	<-ctx.Done()
	for _, end := range ends {
		end()
	}
	<-passed
	if s.tracker != nil {
		s.tracker.end()
	}
	// Whoever put a message after the last look of the inbox is done, too.
	inbox.Each(ctx, nil)
	return nil
}

// ConnectedStatus is what a node shows that subscribes to something.
func ConnectedStatus(connected bool, label string) registry.Status {
	if connected {
		return registry.Status{Fill: "green", Shape: "dot", Text: strings.TrimSpace("connected " + label)}
	}
	return registry.Status{Fill: "yellow", Shape: "dot", Text: "connecting"}
}

// FailedStatus is what it shows if the broker refused that with err.
func FailedStatus(broker mqttbroker.Broker, err error) registry.Status {
	switch {
	case errors.Is(err, hostguard.ErrTargetNotReleased):
		return base.NotReleased
	case broker.Refused() != nil:
		return registry.Status{Fill: "red", Shape: "ring", Text: "cannot connect"}
	}
	return registry.Status{Fill: "red", Shape: "ring", Text: "not subscribed"}
}
