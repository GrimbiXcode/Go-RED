package mqttbroker

import (
	"context"
	"fmt"
	"maps"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	mqtt "github.com/eclipse/paho.mqtt.golang"
)

const (
	// subscribeTimeout bounds how long the broker may take to confirm a
	// subscription before the nodes that want it are told.
	subscribeTimeout = 10 * time.Second
	// unsubscribeTimeout bounds how long ending a subscription waits for the
	// broker, so that a stop does not hang on a wedged one.
	unsubscribeTimeout = time.Second
	// settleTime is how long a subscription may still get retained messages
	// that another one asked for (see subscriber.settled).
	settleTime = 30 * time.Second
)

// Subscription is what an "mqtt in" wants from the broker.
type Subscription struct {
	Filter string
	QoS    byte
	// Message gets every message that matches. It must not wait, and calls
	// Ack once the flow has taken the message.
	Message func(mqtt.Message)
	// Connected is told the state of the connection, now and on changes.
	Connected func(bool)
	// Failed is told when the broker refuses the subscription, or when there
	// is no connection for a reason that stays (Broker.Refused).
	Failed func(error)
}

// subscriber is a Subscription and what the connection knows about it.
type subscriber struct {
	Subscription
	// The broker sends retained messages again whenever a filter is
	// subscribed again for the sake of another node. seen are the topics of
	// those this one got; since is when it subscribed on this connection, and
	// settled that it has got them all, so that later ones are not for it.
	since   time.Time
	seen    map[string]bool
	settled bool
}

// subscriptions shares one connection among the nodes that subscribe on it,
// also of different flows. MQTT knows one subscription per filter and
// client, and a broker may send a message once per matching filter. So the
// broker is asked for each filter once, not at all for one that another
// covers ("a/b" next to "a/#"), and every message is handed to all nodes it
// matches.
type subscriptions struct {
	// syncMu orders the calls to the broker; it is taken before mu.
	syncMu sync.Mutex

	mu     sync.Mutex
	list   []*subscriber
	client mqtt.Client // nil while not connected
	active map[string]byte
	// refused is why there is no connection until somebody changes something.
	refused error
}

// add starts a subscription; it lasts until the returned function is called.
func (s *subscriptions) add(sub Subscription) (cancel func()) {
	n := &subscriber{Subscription: sub}
	s.syncMu.Lock()
	s.mu.Lock()
	s.list = append(s.list, n)
	connected, refused := s.client != nil, s.refused
	s.mu.Unlock()
	n.Connected(connected)
	if refused != nil {
		n.Failed(refused)
	}
	s.sync(n)
	s.syncMu.Unlock()

	var once sync.Once
	return func() { once.Do(func() { s.remove(n) }) }
}

func (s *subscriptions) remove(n *subscriber) {
	s.syncMu.Lock()
	s.mu.Lock()
	for i, other := range s.list {
		if other == n {
			s.list = append(s.list[:i:i], s.list[i+1:]...)
			break
		}
	}
	s.mu.Unlock()
	tokens := s.sync(nil)
	s.syncMu.Unlock()
	deadline := time.Now().Add(unsubscribeTimeout)
	for _, token := range tokens {
		token.WaitTimeout(time.Until(deadline))
	}
}

// connected subscribes everything on a new connection.
func (s *subscriptions) connected(client mqtt.Client) {
	s.syncMu.Lock()
	defer s.syncMu.Unlock()
	s.mu.Lock()
	s.client, s.active, s.refused = client, map[string]byte{}, nil
	list := append([]*subscriber(nil), s.list...)
	for _, n := range list {
		n.since, n.seen, n.settled = time.Time{}, nil, false
	}
	s.mu.Unlock()
	for _, n := range list {
		n.Connected(true)
	}
	s.sync(nil)
}

// refuse tells the nodes why there will be no connection. It
// reports whether that is new: the client tries again and again.
func (s *subscriptions) refuse(err error) bool {
	s.syncMu.Lock()
	defer s.syncMu.Unlock()
	s.mu.Lock()
	first := s.refused == nil
	s.refused = err
	list := append([]*subscriber(nil), s.list...)
	s.mu.Unlock()
	if first {
		for _, n := range list {
			n.Failed(err)
		}
	}
	return first
}

// absent forgets a refusal: now the broker just is not there, as while it
// restarts.
func (s *subscriptions) absent() {
	s.syncMu.Lock()
	defer s.syncMu.Unlock()
	s.mu.Lock()
	before := s.refused
	s.refused = nil
	list := append([]*subscriber(nil), s.list...)
	s.mu.Unlock()
	if before != nil {
		for _, n := range list {
			n.Connected(false)
		}
	}
}

func (s *subscriptions) refusal() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.refused
}

func (s *subscriptions) lost() {
	s.mu.Lock()
	s.client = nil
	list := append([]*subscriber(nil), s.list...)
	s.mu.Unlock()
	for _, n := range list {
		n.Connected(false)
	}
}

// sync asks the broker for what the nodes want now. newcomer, if any, needs
// the retained messages of its filter, so that one is subscribed again even
// if the connection has it. It returns the tokens of ended subscriptions.
// syncMu is held.
func (s *subscriptions) sync(newcomer *subscriber) []mqtt.Token {
	s.mu.Lock()
	client := s.client
	if client == nil {
		s.mu.Unlock()
		return nil
	}
	want := map[string]byte{}
	for _, n := range s.list {
		f := s.askedLocked(n.Filter)
		want[f] = max(want[f], n.QoS)
	}
	subscribe, end := map[string]byte{}, []string{}
	for f, qos := range want {
		if have, ok := s.active[f]; !ok || have < qos {
			subscribe[f] = qos
		}
	}
	if newcomer != nil {
		f := s.askedLocked(newcomer.Filter)
		subscribe[f] = want[f]
	}
	for f := range s.active {
		if _, ok := want[f]; !ok {
			end = append(end, f)
			delete(s.active, f)
		}
	}
	maps.Copy(s.active, subscribe)
	now := time.Now()
	for _, n := range s.list {
		switch _, again := subscribe[s.askedLocked(n.Filter)]; {
		case n.since.IsZero():
			n.since = now
		case again && now.Sub(n.since) > settleTime:
			n.settled, n.seen = true, nil
		}
	}
	s.mu.Unlock()

	// First the new ones: a filter may take over from one that ends.
	for f, qos := range subscribe {
		go s.confirm(f, client.Subscribe(f, qos, nil))
	}
	var tokens []mqtt.Token
	for _, f := range end {
		tokens = append(tokens, client.Unsubscribe(f))
	}
	return tokens
}

// askedLocked is the filter the broker is asked for so that filter's
// messages arrive: itself, or the widest one that covers it.
func (s *subscriptions) askedLocked(filter string) string {
	for _, n := range s.list {
		if n.Filter != filter && covers(n.Filter, filter) {
			filter = n.Filter
		}
	}
	return filter
}

// confirm tells the nodes that use filter if the broker did not accept it.
func (s *subscriptions) confirm(filter string, token mqtt.Token) {
	if token == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), subscribeTimeout)
	defer cancel()
	err := fmt.Errorf("no confirmation within %s", subscribeTimeout)
	select {
	case <-token.Done():
		err = token.Error()
		if t, ok := token.(*mqtt.SubscribeToken); ok && err == nil {
			for _, code := range t.Result() {
				if code == 0x80 {
					err = fmt.Errorf("the broker refused it")
				}
			}
		}
	case <-ctx.Done():
	}
	if err == nil {
		return
	}
	s.mu.Lock()
	var list []*subscriber
	if s.client != nil { // else it is subscribed again on the next connection
		for _, n := range s.list {
			if s.askedLocked(n.Filter) == filter {
				list = append(list, n)
			}
		}
	}
	s.mu.Unlock()
	for _, n := range list {
		n.Failed(err)
	}
}

// dispatch hands a message to every node it matches. It is acknowledged when
// all of them did so.
func (s *subscriptions) dispatch(_ mqtt.Client, msg mqtt.Message) {
	s.mu.Lock()
	var to []*subscriber
	for _, n := range s.list {
		if !matches(n.Filter, msg.Topic()) {
			continue
		}
		if msg.Retained() {
			if n.settled || n.seen[msg.Topic()] {
				continue
			}
			if n.seen == nil {
				n.seen = map[string]bool{}
			}
			n.seen[msg.Topic()] = true
		}
		to = append(to, n)
	}
	s.mu.Unlock()
	if len(to) == 0 {
		msg.Ack()
		return
	}
	var open atomic.Int32
	open.Store(int32(len(to)))
	for _, n := range to {
		n.Message(&sharedMessage{Message: msg, open: &open})
	}
}

// sharedMessage is one node's view of a message that several get.
type sharedMessage struct {
	mqtt.Message
	open *atomic.Int32
	once sync.Once
}

func (m *sharedMessage) Ack() {
	m.once.Do(func() {
		if m.open.Add(-1) == 0 {
			m.Message.Ack()
		}
	})
}

// topicOf is the part of a filter that topics are compared with.
func topicOf(filter string) string {
	if strings.HasPrefix(filter, "$share/") {
		if parts := strings.SplitN(filter, "/", 3); len(parts) == 3 {
			return parts[2]
		}
	}
	return filter
}

// matches reports whether topic is one of filter's.
func matches(filter, topic string) bool {
	return covers(topicOf(filter), topic)
}

// covers reports whether every topic of filter other is one of filter's; a
// topic without wildcards is a filter, too. A shared subscription only
// covers itself: it gets a part of the messages.
func covers(filter, other string) bool {
	if strings.HasPrefix(filter, "$share/") || strings.HasPrefix(other, "$share/") {
		return filter == other
	}
	f, o := strings.Split(filter, "/"), strings.Split(other, "/")
	if strings.HasPrefix(o[0], "$") && f[0] != o[0] {
		return false // wildcards leave out the broker's own topics
	}
	for i, level := range f {
		switch {
		case level == "#":
			return true // also the level above: "a/#" holds "a"
		case i == len(o):
			return false
		case level == "+" && o[i] != "#":
		case level != o[i]:
			return false
		}
	}
	return len(o) == len(f)
}
