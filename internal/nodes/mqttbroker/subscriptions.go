package mqttbroker

import (
	"cmp"
	"context"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"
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
	// graceTime is how long a kept session waits for a subscriber to come
	// back, in a deploy for example.
	graceTime = 30 * time.Second
	// maxHeld is how many messages wait for one meanwhile. An inbox of
	// "mqtt in" has room for more.
	maxHeld = receiveMaximum
)

// Subscription is what an "mqtt in" wants from the broker.
type Subscription struct {
	Filter string
	QoS    byte
	// Message gets every message that matches. It must not wait. The receiver
	// ends every message (Message.Ack, Message.Return), maybe later.
	Message func(*Message)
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

	// In a kept session a subscriber that is gone (since when) stays for a
	// while, with the messages for it, until heir takes both over.
	gone time.Time
	held []*delivery
	heir *subscriber
}

// delivery is a message from the broker on its way to the nodes. It is
// acknowledged when all of them have it.
type delivery struct {
	arrival
	number uint64 // in the order of arrival
	epoch  uint64 // the connection it came by
	open   atomic.Int32
}

func (d *delivery) taken() {
	if d.open.Add(-1) == 0 {
		d.ack()
	}
}

// subscriptions shares one connection among the nodes that subscribe on it,
// also of different flows. MQTT knows one subscription per filter and
// client, and a broker may send a message once per matching filter. So the
// broker is asked for each filter once, not at all for one that another
// covers ("a/b" next to "a/#"), and every message is handed to all nodes it
// matches.
//
// If the broker keeps the session, it also keeps the messages that come
// while the server is off, but only for filters that are still subscribed
// and only until they are acknowledged. So a stop ends no subscription, and
// a message nobody is there for is held a while instead of acknowledged.
type subscriptions struct {
	keep bool // the broker keeps the session; set before the first use
	// lose counts messages that nobody came for.
	lose func(n int)
	// remember stores the filters the broker has for a kept session, so that
	// those a deploy leaves out can be ended.
	remember func(filters []string)

	// syncMu orders the calls to the broker; it is taken before the others.
	syncMu sync.Mutex
	// handMu keeps the messages in order while they are handed over; it is
	// taken before mu.
	handMu sync.Mutex

	mu     sync.Mutex
	list   []*subscriber
	link   link // nil while not connected
	active map[string]byte
	// refused is why there is no connection until somebody changes something.
	refused error

	// The rest is for a kept session.
	former  []string    // filters of before that may have to be ended
	strays  []*delivery // messages for which there never was a subscriber
	strayed time.Time   // since when they wait
	numbers uint64
	epoch   uint64
	timer   *time.Timer
	added   time.Time // the last call of add
	warned  time.Time // when a loss was logged
	closed  bool
}

// add starts a subscription; it lasts until the returned function is called.
func (s *subscriptions) add(sub Subscription) (cancel func()) {
	n := &subscriber{Subscription: sub}
	s.syncMu.Lock()
	s.handMu.Lock()
	s.mu.Lock()
	waiting := s.claimLocked(n)
	s.list = append(s.list, n)
	s.added = time.Now()
	connected, refused := s.link != nil, s.refused
	s.mu.Unlock()
	n.Connected(connected)
	if refused != nil {
		n.Failed(refused)
	}
	for _, d := range waiting {
		n.Message(s.message(n, d))
	}
	s.handMu.Unlock()
	s.sync(n)
	s.syncMu.Unlock()

	var once sync.Once
	return func() { once.Do(func() { s.remove(n) }) }
}

// claimLocked returns the messages that wait for n: those of a subscriber
// with the same filter that is gone, and those nobody was there for.
func (s *subscriptions) claimLocked(n *subscriber) []*delivery {
	var waiting []*delivery
	for i, old := range s.list {
		if !old.gone.IsZero() && old.Filter == n.Filter {
			s.list = slices.Delete(s.list, i, i+1)
			old.heir, waiting, old.held = n, old.held, nil
			break
		}
	}
	s.strays = slices.DeleteFunc(s.strays, func(d *delivery) bool {
		ours := matches(n.Filter, d.Topic)
		if ours {
			waiting = append(waiting, d)
		}
		return ours
	})
	slices.SortFunc(waiting, func(a, b *delivery) int { return cmp.Compare(a.number, b.number) })
	return waiting
}

func (s *subscriptions) remove(n *subscriber) {
	s.syncMu.Lock()
	s.mu.Lock()
	if s.keep {
		n.gone = time.Now()
		s.planLocked()
	} else {
		s.dropLocked(n)
	}
	s.mu.Unlock()
	tokens := s.sync(nil)
	s.syncMu.Unlock()
	await(tokens)
}

func (s *subscriptions) dropLocked(n *subscriber) {
	if i := slices.Index(s.list, n); i >= 0 {
		s.list = slices.Delete(s.list, i, i+1)
	}
}

// await gives the broker a moment to confirm.
func await(tokens []token) {
	deadline := time.After(unsubscribeTimeout)
	for _, t := range tokens {
		select {
		case <-t.Done():
		case <-deadline:
			return
		}
	}
}

// planLocked looks again after the grace time.
func (s *subscriptions) planLocked() {
	if s.timer == nil && !s.closed {
		s.timer = time.AfterFunc(graceTime, func() { s.expire(time.Now()) })
	}
}

// expire gives up on subscribers that did not come back in time, and ends
// their subscriptions.
func (s *subscriptions) expire(now time.Time) {
	s.syncMu.Lock()
	s.mu.Lock()
	s.timer = nil
	if s.closed {
		s.mu.Unlock()
		s.syncMu.Unlock()
		return
	}
	var over []*delivery
	more := false
	s.list = slices.DeleteFunc(s.list, func(n *subscriber) bool {
		if n.gone.IsZero() {
			return false
		}
		if now.Sub(n.gone) < graceTime-time.Second {
			more = true
			return false
		}
		over, n.held = append(over, n.held...), nil
		return true
	})
	if len(s.strays) > 0 {
		if now.Sub(s.strayed) < graceTime-time.Second {
			more = true
		} else {
			over, s.strays = append(over, s.strays...), nil
		}
	}
	if more {
		s.planLocked()
	}
	s.mu.Unlock()
	tokens := s.end()
	s.syncMu.Unlock()
	await(tokens)
	s.giveUp(over)
}

// giveUp acknowledges messages for which nobody came.
func (s *subscriptions) giveUp(list []*delivery) {
	if len(list) == 0 {
		return
	}
	for _, d := range list {
		d.taken()
	}
	s.mu.Lock()
	quiet := time.Since(s.warned) < graceTime
	if !quiet {
		s.warned = time.Now()
	}
	s.mu.Unlock()
	level := slog.LevelWarn
	if quiet {
		level = slog.LevelDebug
	}
	slog.Log(context.Background(), level, "mqtt-broker: messages of a kept session are lost, no flow subscribes to them", "messages", len(list), "topic", list[0].Topic)
	if s.lose != nil {
		s.lose(len(list))
	}
}

// close ends the work for good. A kept session leaves the messages that wait
// to the broker.
func (s *subscriptions) close() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.closed = true
	if s.timer != nil {
		s.timer.Stop()
	}
}

// connected subscribes everything on a new connection.
func (s *subscriptions) connected(l link) {
	s.syncMu.Lock()
	defer s.syncMu.Unlock()
	s.mu.Lock()
	s.link, s.active, s.refused = l, map[string]byte{}, nil
	s.epoch++
	list := slices.Clone(s.list)
	for _, n := range list {
		n.since, n.seen, n.settled = time.Time{}, nil, false
	}
	if len(s.former) > 0 {
		s.planLocked()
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
	list := slices.Clone(s.list)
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
	list := slices.Clone(s.list)
	s.mu.Unlock()
	if before != nil {
		for _, n := range list {
			n.Connected(false)
		}
	}
}

func (s *subscriptions) lastAdded() time.Time {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.added
}

func (s *subscriptions) refusal() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.refused
}

func (s *subscriptions) lost() {
	s.mu.Lock()
	s.link = nil
	s.epoch++
	// The broker sends again what was not acknowledged.
	again := func(d *delivery) bool { return d.QoS > 0 }
	s.strays = slices.DeleteFunc(s.strays, again)
	for _, n := range s.list {
		n.held = slices.DeleteFunc(n.held, again)
	}
	list := slices.Clone(s.list)
	s.mu.Unlock()
	for _, n := range list {
		n.Connected(false)
	}
}

// sync asks the broker for what the nodes want now. newcomer, if any, needs
// the retained messages of its filter, so that one is subscribed again even
// if the connection has it. It returns the tokens of ended subscriptions.
// syncMu is held.
func (s *subscriptions) sync(newcomer *subscriber) []token {
	s.mu.Lock()
	link := s.link
	if link == nil {
		s.mu.Unlock()
		return nil
	}
	want := s.wantedLocked()
	subscribe := map[string]byte{}
	for f, qos := range want {
		if have, ok := s.active[f]; !ok || have < qos {
			subscribe[f] = qos
		}
	}
	if newcomer != nil {
		f := s.askedLocked(newcomer.Filter)
		subscribe[f] = want[f]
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
		go s.confirm(f, link.subscribe(f, qos))
	}
	return s.end()
}

// end ends the subscriptions nobody wants any more. Those of before this
// connection go after the grace time, when every flow had the time to
// start. syncMu is held.
func (s *subscriptions) end() []token {
	s.mu.Lock()
	link := s.link
	if link == nil {
		s.mu.Unlock()
		return nil
	}
	want := s.wantedLocked()
	var over []string
	unwanted := func(f string) bool {
		_, ok := want[f]
		return !ok
	}
	for f := range s.active {
		if unwanted(f) {
			over = append(over, f)
			delete(s.active, f)
		}
	}
	s.former = slices.DeleteFunc(s.former, func(f string) bool { return !unwanted(f) })
	if s.timer == nil {
		over = append(over, s.former...)
		s.former = nil
	}
	known := slices.Concat(slices.Collect(maps.Keys(s.active)), s.former)
	s.mu.Unlock()
	if s.keep && s.remember != nil {
		slices.Sort(known)
		s.remember(known)
	}
	var tokens []token
	for _, f := range over {
		tokens = append(tokens, link.unsubscribe(f))
	}
	return tokens
}

// wantedLocked are the filters the broker should have, with their QoS.
func (s *subscriptions) wantedLocked() map[string]byte {
	want := map[string]byte{}
	for _, n := range s.list {
		f := s.askedLocked(n.Filter)
		want[f] = max(want[f], n.QoS)
	}
	return want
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
func (s *subscriptions) confirm(filter string, t token) {
	if t == nil {
		return
	}
	timer := time.NewTimer(subscribeTimeout)
	defer timer.Stop()
	err := fmt.Errorf("no confirmation within %s", subscribeTimeout)
	select {
	case <-t.Done():
		err = t.Error()
	case <-timer.C:
	}
	if err == nil {
		return
	}
	s.mu.Lock()
	var list []*subscriber
	if s.link != nil { // else it is subscribed again on the next connection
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

// dispatch hands a message to every node it matches.
func (s *subscriptions) dispatch(a arrival) {
	s.handMu.Lock()
	defer s.handMu.Unlock()
	s.mu.Lock()
	s.numbers++
	d := &delivery{arrival: a, number: s.numbers, epoch: s.epoch}
	d.open.Store(1) // until all have it
	var to []*subscriber
	matched := 0
	var over []*delivery
	for _, n := range s.list {
		if !matches(n.Filter, d.Topic) {
			continue
		}
		matched++
		if d.Retain {
			// Whoever takes over from one that is gone subscribes again.
			if !n.gone.IsZero() || n.settled || n.seen[d.Topic] {
				continue
			}
			if n.seen == nil {
				n.seen = map[string]bool{}
			}
			n.seen[d.Topic] = true
		}
		d.open.Add(1)
		switch {
		case n.gone.IsZero():
			to = append(to, n)
		case len(n.held) < maxHeld:
			n.held = append(n.held, d)
		default:
			over = append(over, d)
		}
	}
	if matched == 0 && s.keep && !d.Retain {
		d.open.Add(1)
		if len(s.strays) < maxHeld {
			if len(s.strays) == 0 {
				s.strayed = time.Now()
			}
			s.strays = append(s.strays, d)
			s.planLocked()
		} else {
			over = append(over, d)
		}
	}
	s.mu.Unlock()
	for _, n := range to {
		n.Message(s.message(n, d))
	}
	d.taken()
	s.giveUp(over)
}

// message is a delivery for one of its nodes.
func (s *subscriptions) message(n *subscriber, d *delivery) *Message {
	return NewMessage(d.Publication, func(taken bool) (kept bool) {
		if taken {
			d.taken()
			return false
		}
		return s.returned(n, d)
	})
}

// returned takes a message back from a node that stopped before it was
// through with it. Only a kept session has a use for it.
func (s *subscriptions) returned(n *subscriber, d *delivery) (kept bool) {
	s.mu.Lock()
	if !s.keep || d.QoS == 0 {
		s.mu.Unlock()
		d.taken()
		return false
	}
	if s.closed || d.epoch != s.epoch {
		s.mu.Unlock()
		return true // the broker sends it again
	}
	stopping := n
	for n.heir != nil {
		n = n.heir
	}
	here := slices.Contains(s.list, n)
	if here && (n == stopping || !n.gone.IsZero()) {
		n.held = append(n.held, d)
		s.mu.Unlock()
		return true
	}
	s.mu.Unlock()
	if !here { // its time was up
		d.taken()
		return false
	}
	n.Message(s.message(n, d))
	return true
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
