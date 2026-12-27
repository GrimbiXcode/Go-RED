package mqttin

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/GrimbiXcode/Go-RED/internal/hostguard"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/base"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/mqttbroker"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

// keyToken is the property that finds a message again for base.Tracker.
const keyToken = "_mqtt"

// ConfirmHelp says in the settings what base.Confirmation is about.
const ConfirmHelp = "From QoS 1. Until then the broker keeps it"

// Source passes messages from a broker to a flow. "mqtt in" is one with its
// settings; other nodes that receive over a broker use it, too.
type Source struct {
	Name    string // of the node type, for errors
	Broker  string // ID of the mqtt-broker node
	Filters []string
	QoS     byte
	Label   string // what the status shows behind "connected"
	base.Confirmation
	// Decode makes a message for the flow; receipt is told what became of
	// it, usually msg itself. Without a message Decode has dealt with msg.
	// With an error the message goes to catch nodes and is acknowledged.
	Decode func(msg *mqttbroker.Message) (out registry.Msg, receipt base.Receipt, err error)

	tracker *base.Tracker // nil with base.ConfirmTaken
}

// Open has to be called in registry.Opener.Open, before other nodes run.
func (s *Source) Open(rt *registry.NodeRuntime) {
	if s.Confirm == base.ConfirmNext || s.Confirm == base.ConfirmNodes {
		s.tracker = base.NewTracker(s.Name, keyToken, s.Confirmation, rt)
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
		inbox.Each(ctx, func(msg registry.Msg, r base.Receipt) { s.tracker.Send(ctx, msg, r) })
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
		s.tracker.End()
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
