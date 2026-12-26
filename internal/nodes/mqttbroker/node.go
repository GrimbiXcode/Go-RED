// Package mqttbroker provides the "mqtt-broker" config node - a single
// shared connection, referenced by ID from mqtt in/mqtt
// out nodes rather than each opening its own connection (see
// docs/NODE_PALETTE_PLAN.md, Phase 6's config-node concept).
//
// SetConfig creates the client, Open connects it. Both happen before the
// Start of any node, so that "mqtt in" and "mqtt out" find the client. It
// keeps trying to connect in the background; a broker that is not there does
// not fail the deploy. Nodes subscribe through the config node, which shares
// the subscriptions among them (subscriptions.go). There is one link for
// each version of MQTT (link3.go, link5.go).
package mqttbroker

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/GrimbiXcode/Go-RED/internal/nodes/base"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

// Broker is implemented by mqtt-broker nodes (this package's Node), for
// "mqtt in" and "mqtt out".
type Broker interface {
	// Publish sends a message and waits until the broker has confirmed it,
	// or with QoS 0 until it is out. Without a connection it waits for one,
	// but not longer than an outage lasts maxOutage. sent is called once the
	// message is on its way: later ones will not overtake it.
	Publish(ctx context.Context, p Publication, sent func()) error
	// Subscribe delivers messages until the returned function is called,
	// across reconnects.
	Subscribe(sub Subscription) (cancel func())
	// Refused is why there is no connection and will be none until somebody
	// changes something: flows may not connect to the broker, the two sides
	// do not agree on TLS, or the broker refuses the login. Otherwise nil.
	Refused() error
}

// Find returns the mqtt-broker node with this ID.
func Find(rt *registry.NodeRuntime, id string) (Broker, error) {
	node, ok := rt.GetNode(id)
	if !ok {
		return nil, fmt.Errorf("broker config node %q not found", id)
	}
	broker, ok := node.(Broker)
	if !ok {
		return nil, fmt.Errorf("node %q is not an mqtt-broker", id)
	}
	return broker, nil
}

const (
	// maxUnconfirmed is how many messages with QoS 2 are under way at a
	// time. Brokers limit them, Mosquitto to 20 unless configured otherwise,
	// and stop answering when there are more; the library for MQTT 3.1.1 does
	// not hold back.
	maxUnconfirmed = 10
	// maxOutage is how long Publish waits for a lost connection to come back,
	// counted from the loss: later messages fail at once.
	maxOutage = 10 * time.Second
	// publishTimeout bounds how long the broker may take to confirm a message.
	publishTimeout = 10 * time.Second
	// farewell bounds the message that announces the end of the connection.
	farewell = time.Second
	// With a kept session the connection starts when no more subscribers came
	// for quietTime, but after patience at the latest. The broker sends what
	// it has kept at once, and every node should be there to get it.
	quietTime = 500 * time.Millisecond
	patience  = 5 * time.Second

	filtersKey = "mqtt filters"
)

// ErrNotConnected is returned by Publish.
var ErrNotConnected = errors.New("not connected to the broker")

// Node holds an MQTT-broker node's configuration and shared connection.
type Node struct {
	URL                string
	Version            string // Version3 or Version5
	ClientID           string
	Username           string
	Password           string
	CleanSession       bool
	SessionExpiry      uint32 // seconds, MQTT 5
	KeepAliveSec       int
	UseTLS             bool
	InsecureSkipVerify bool
	// TLS is the ID of a tls-config node, used with UseTLS. It decides about
	// the check of the certificate instead of InsecureSkipVerify.
	TLS string
	// Announcements are the messages about the connection itself.
	Announcements map[string]Publication

	rt *registry.NodeRuntime
	// unnamed: the session should be kept, but there is no client ID for it.
	unnamed bool
	// unconfirmed has an entry for each message with QoS 2 under way.
	unconfirmed chan struct{}
	link        link
	subs        subscriptions
	closing     context.Context
	close       context.CancelFunc

	mu   sync.Mutex
	down time.Time // since when there is no connection
}

// Publish implements Broker.
func (n *Node) Publish(ctx context.Context, p Publication, sent func()) error {
	if p.AtOnce && n.link != nil && !n.link.isOpen() && n.Refused() == nil {
		return ErrNotConnected
	}
	if err := n.ready(ctx); err != nil {
		return err
	}
	release, err := n.reserve(ctx, p.QoS)
	if err != nil {
		return err
	}
	defer release()
	ctx, cancel := context.WithTimeoutCause(ctx, publishTimeout, fmt.Errorf("timed out after %s", publishTimeout))
	defer cancel()
	t := n.link.publish(ctx, p)
	if sent != nil {
		sent()
	}
	select {
	case <-t.Done():
		if err := t.Error(); err != nil && ctx.Err() != nil {
			return context.Cause(ctx)
		} else {
			return err
		}
	case <-ctx.Done():
		return context.Cause(ctx)
	}
}

// ready waits for a connection. Without one nothing may be published: a
// client library reports messages with QoS 0 as sent although they are lost,
// and sends the others later, after their sender was told that they failed.
func (n *Node) ready(ctx context.Context) error {
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		if n.closing != nil && n.closing.Err() != nil {
			return ErrNotConnected
		}
		if err := n.Refused(); err != nil {
			return err
		}
		if n.link != nil && n.link.isOpen() {
			return nil
		}
		n.mu.Lock()
		down := n.down
		n.mu.Unlock()
		if n.link == nil || time.Since(down) > maxOutage {
			return ErrNotConnected
		}
		select {
		case <-time.After(20 * time.Millisecond):
		case <-ctx.Done():
		}
	}
}

// reserve waits until another message may be published with qos; release is
// for when the broker has confirmed it.
func (n *Node) reserve(ctx context.Context, qos byte) (release func(), err error) {
	if qos < 2 {
		return func() {}, nil
	}
	select {
	case n.unconfirmed <- struct{}{}:
		return func() { <-n.unconfirmed }, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// Subscribe implements Broker.
func (n *Node) Subscribe(sub Subscription) (cancel func()) { return n.subs.add(sub) }

// Refused implements Broker.
func (n *Node) Refused() error { return n.subs.refusal() }

// up is called on every new connection.
func (n *Node) up() {
	if p := n.announcement(whenConnected); p != nil {
		n.link.publish(n.closing, *p)
	}
	n.subs.connected(n.link)
}

// lost is called when the connection ends without disconnect.
func (n *Node) lost() {
	n.mu.Lock()
	n.down = time.Now()
	n.mu.Unlock()
	n.subs.lost()
}

// notConnected is called after an attempt to connect that failed.
func (n *Node) notConnected(err error) {
	if lasting(err) {
		if n.subs.refuse(err) {
			slog.Warn("mqtt-broker: cannot connect", "broker", n.address(), "err", err)
		}
		return
	}
	n.subs.absent()
	slog.Debug("mqtt-broker: cannot connect", "broker", n.address(), "err", err)
}

func (n *Node) keepAlive() time.Duration {
	if n.KeepAliveSec <= 0 {
		return time.Minute
	}
	return time.Duration(n.KeepAliveSec) * time.Second
}

// Open implements registry.Opener: it starts to connect in the background.
// This is not done in SetConfig, because a deploy that replaces the node
// configures the new one while the old one is still connected, and a broker
// allows each client ID once.
func (n *Node) Open(rt *registry.NodeRuntime) error {
	n.rt = rt
	if n.unnamed {
		rt.Error(errors.New("mqtt-broker: the broker can only keep the session of a client with an ID of its own: enter a client ID"), nil)
	}
	if !n.subs.keep {
		n.link.connect()
		return nil
	}
	n.subs.lose = rt.Lost
	store := rt.Context(registry.ContextScopeNode, "")
	base.LoadState(store, filtersKey, &n.subs.former)
	if store != nil {
		n.subs.remember = func(filters []string) { base.KeepState(store, filtersKey, filters) }
	}
	go n.connectWhenQuiet()
	return nil
}

func (n *Node) connectWhenQuiet() {
	deadline := time.After(patience)
	ticker := time.NewTicker(quietTime / 10)
	defer ticker.Stop()
	for {
		select {
		case <-n.closing.Done():
			return
		case <-deadline:
			n.link.connect()
			return
		case <-ticker.C:
			if last := n.subs.lastAdded(); !last.IsZero() && time.Since(last) > quietTime {
				n.link.connect()
				return
			}
		}
	}
}

// Close ends the shared connection in an orderly way.
func (n *Node) Close() error {
	if n.link == nil {
		return nil
	}
	n.subs.close()
	if p := n.announcement(whenClosed); p != nil && n.link.isOpen() {
		ctx, cancel := context.WithTimeout(context.Background(), farewell)
		defer cancel()
		select {
		case <-n.link.publish(ctx, *p).Done():
		case <-ctx.Done():
		}
	}
	n.close()
	n.link.disconnect()
	return nil
}

// Validate checks the configuration; SetConfig calls it.
func (n *Node) Validate() error {
	if n.URL == "" {
		return fmt.Errorf("mqtt-broker: url is required")
	}
	if n.Version != "" && n.Version != Version3 && n.Version != Version5 {
		return fmt.Errorf("mqtt-broker: unknown version %q of MQTT", n.Version)
	}
	for when, p := range n.Announcements {
		if p.QoS > 2 {
			return fmt.Errorf("mqtt-broker: qos must be 0, 1, or 2")
		}
		if strings.ContainsAny(p.Topic, "+#") {
			return fmt.Errorf("mqtt-broker: the topic of the message %q must have no wildcards", when)
		}
	}
	return nil
}

// prepare creates the connection from the configuration; Open starts it.
func (n *Node) prepare() {
	n.unconfirmed = make(chan struct{}, maxUnconfirmed)
	n.closing, n.close = context.WithCancel(context.Background())
	n.down = time.Now()
	n.subs.keep = !n.CleanSession
	if n.Version == Version5 {
		n.link = newLink5(n)
	} else {
		n.link = newLink3(n)
	}
}
