package mqttbroker

import (
	"errors"
	"maps"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type answered struct{ err error }

func (t answered) Error() error          { return t.err }
func (t answered) Done() <-chan struct{} { c := make(chan struct{}); close(c); return c }

// brokerLink is a link together with a broker that, as MQTT 3.1.1
// allows, sends a message once per matching subscription and retained ones
// on every SUBSCRIBE.
type brokerLink struct {
	link
	subs     *subscriptions
	mu       sync.Mutex
	calls    []string
	filters  map[string]byte
	retained map[string]string
	refuse   error
}

func (c *brokerLink) subscribe(f string, qos byte) token {
	c.mu.Lock()
	c.calls = append(c.calls, "+"+f)
	c.filters[f] = qos
	c.mu.Unlock()
	for topic, payload := range c.retained {
		if matches(f, topic) {
			c.subs.dispatch(arrival{Publication{Topic: topic, Payload: []byte(payload), Retain: true}, func() {}})
		}
	}
	return answered{c.refuse}
}

func (c *brokerLink) unsubscribe(f string) token {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.calls = append(c.calls, "-"+f)
	delete(c.filters, f)
	return answered{}
}

// sent counts the acknowledgements of a message.
type sent struct{ acks int }

func (c *brokerLink) send(topic, payload string) *sent {
	c.mu.Lock()
	filters := maps.Clone(c.filters)
	c.mu.Unlock()
	msg := &sent{}
	for f := range filters {
		if matches(f, topic) {
			c.subs.dispatch(arrival{Publication{Topic: topic, Payload: []byte(payload), QoS: 1}, func() { msg.acks++ }})
		}
	}
	return msg
}

func (c *brokerLink) took() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	calls := c.calls
	c.calls = nil
	slices.Sort(calls)
	return calls
}

// reader is one "mqtt in".
type reader struct {
	got    []string
	open   []*Message
	states []bool
	failed chan error
	cancel func()
}

func read(s *subscriptions, filter string, qos byte) *reader {
	r := &reader{failed: make(chan error, 5)}
	r.cancel = s.add(Subscription{
		Filter: filter, QoS: qos,
		Message:   func(m *Message) { r.got = append(r.got, string(m.Payload)); r.open = append(r.open, m) },
		Connected: func(c bool) { r.states = append(r.states, c) },
		Failed:    func(err error) { r.failed <- err },
	})
	return r
}

func connect(retained map[string]string) (*subscriptions, *brokerLink) {
	s := &subscriptions{}
	return s, &brokerLink{subs: s, filters: map[string]byte{}, retained: retained}
}

func TestSubscriptions_NodesWithTheSameFilterAllGetTheMessage(t *testing.T) {
	s, c := connect(nil)
	a := read(s, "t", 0)
	s.connected(c)
	b := read(s, "t", 1)
	assert.Equal(t, byte(1), c.filters["t"], "the highest QoS")

	msg := c.send("t", "1")
	assert.Equal(t, []string{"1"}, a.got)
	assert.Equal(t, []string{"1"}, b.got)
	a.open[0].Ack()
	a.open[0].Ack()
	assert.Zero(t, msg.acks, "one node has not taken it yet")
	b.open[0].Ack()
	assert.Equal(t, 1, msg.acks)

	c.took()
	a.cancel()
	a.cancel()
	assert.Empty(t, c.took(), "the other still needs the subscription")
	c.send("t", "2")
	assert.Equal(t, []string{"1"}, a.got)
	assert.Equal(t, []string{"1", "2"}, b.got)
	b.cancel()
	assert.Equal(t, []string{"-t"}, c.took())
}

func TestSubscriptions_OverlappingFiltersDeliverOnce(t *testing.T) {
	s, c := connect(nil)
	s.connected(c)
	narrow := read(s, "plant/a/temp", 1)
	wide := read(s, "plant/#", 0)
	assert.Equal(t, map[string]byte{"plant/#": 1}, c.filters)
	c.send("plant/a/temp", "1")
	assert.Equal(t, []string{"1"}, narrow.got)
	assert.Equal(t, []string{"1"}, wide.got)

	c.took()
	wide.cancel()
	assert.Equal(t, []string{"+plant/a/temp", "-plant/#"}, c.took())
	c.send("plant/a/temp", "2")
	assert.Equal(t, []string{"1", "2"}, narrow.got)
}

func TestSubscriptions_RetainedMessagesOnlyForTheNewcomer(t *testing.T) {
	s, c := connect(map[string]string{"p/a": "old"})
	s.connected(c)
	first := read(s, "p/#", 0)
	second := read(s, "p/#", 0)
	third := read(s, "p/a", 0)
	for _, r := range []*reader{first, second, third} {
		assert.Equal(t, []string{"old"}, r.got)
	}

	// Long after it subscribed, a node knows newer values already.
	s.list[0].since = time.Now().Add(-time.Hour)
	c.retained["p/b"] = "new"
	fourth := read(s, "p/b", 0)
	assert.Equal(t, []string{"old"}, first.got)
	assert.Equal(t, []string{"new"}, fourth.got)

	s.lost()
	s.connected(c)
	assert.Len(t, first.got, 3, "after a reconnect everything is news again")
}

func TestSubscriptions_ReconnectSubscribesAgain(t *testing.T) {
	s, c := connect(nil)
	r := read(s, "t", 0)
	assert.Empty(t, c.took())
	s.connected(c)
	assert.Equal(t, []string{"+t"}, c.took())
	s.lost()
	other := read(s, "u", 0)
	assert.Empty(t, c.took(), "not connected")
	s.connected(c)
	assert.Equal(t, []string{"+t", "+u"}, c.took())
	assert.Equal(t, []bool{false, true, false, true}, r.states)
	assert.Equal(t, []bool{false, true}, other.states)
}

func TestSubscriptions_TellsWhoeverWantedARefusedFilter(t *testing.T) {
	s, c := connect(nil)
	s.connected(c)
	fine := read(s, "ok", 0)
	c.refuse = errors.New("not authorized")
	r := read(s, "t", 0)
	select {
	case err := <-r.failed:
		assert.ErrorContains(t, err, "not authorized")
	case <-time.After(time.Second):
		t.Fatal("not told")
	}
	assert.Empty(t, fine.failed)
}

func TestSubscriptions_AcknowledgesWhatNobodyWants(t *testing.T) {
	s, c := connect(nil)
	s.connected(c)
	acks := 0
	s.dispatch(arrival{Publication{Topic: "late", QoS: 1}, func() { acks++ }})
	assert.Equal(t, 1, acks)
}

// A session the broker keeps loses nothing while a flow is deployed anew.
func TestSubscriptions_KeptSessionBridgesADeploy(t *testing.T) {
	s, c := connect(nil)
	s.keep = true
	s.connected(c)
	old := read(s, "t", 1)
	c.took()
	first, second := c.send("t", "1"), c.send("t", "2")
	old.open[0].Ack()
	old.cancel()
	assert.Empty(t, c.took(), "the broker goes on")
	third := c.send("t", "3")
	assert.True(t, old.open[1].Return())
	assert.Equal(t, []int{1, 0, 0}, []int{first.acks, second.acks, third.acks})

	other := read(s, "t/#", 1)
	assert.Empty(t, other.got, "not what another one waits for")
	next := read(s, "t", 1)
	assert.Equal(t, []string{"2", "3"}, next.got, "in order")
	c.send("t", "4")
	assert.Equal(t, []string{"2", "3", "4"}, next.got)
	for _, m := range next.open {
		m.Ack()
	}
	assert.Equal(t, []int{1, 1, 1}, []int{first.acks, second.acks, third.acks})
}

// What an old node gives back late goes to the one that has taken over.
func TestSubscriptions_LateReturnGoesToTheHeir(t *testing.T) {
	s, c := connect(nil)
	s.keep = true
	s.connected(c)
	old := read(s, "t", 1)
	msg := c.send("t", "1")
	old.cancel()
	next := read(s, "t", 1)
	assert.True(t, old.open[0].Return())
	assert.Equal(t, []string{"1"}, next.got)
	assert.Zero(t, msg.acks)
	next.open[0].Ack()
	assert.Equal(t, 1, msg.acks)
}

func TestSubscriptions_KeptSessionEndsWhatNobodyWants(t *testing.T) {
	s, c := connect(nil)
	s.keep = true
	lost, known := 0, []string{}
	s.lose = func(n int) { lost += n }
	s.remember = func(f []string) { known = f }
	s.former = []string{"before", "t"}
	s.connected(c)
	stays, goes := read(s, "t", 1), read(s, "gone", 1)
	assert.Equal(t, []string{"before", "gone", "t"}, known)
	goes.cancel()
	msg := c.send("gone", "1")
	// Kept by the broker for a node that does not exist any more.
	stray := 0
	s.dispatch(arrival{Publication{Topic: "before", QoS: 1}, func() { stray++ }})
	c.took()

	s.expire(time.Now())
	assert.Empty(t, c.took(), "too early")
	assert.Zero(t, msg.acks+stray+lost)
	s.expire(time.Now().Add(graceTime))
	assert.Equal(t, []string{"-before", "-gone"}, c.took())
	assert.Equal(t, []string{"t"}, known)
	assert.Equal(t, []int{1, 1, 2}, []int{msg.acks, stray, lost})
	assert.Empty(t, stays.got)
	s.close()
}

// Messages that come before their nodes, right after the connection.
func TestSubscriptions_KeptSessionHoldsEarlyMessages(t *testing.T) {
	s, c := connect(nil)
	s.keep = true
	s.connected(c)
	acks := 0
	early := func(topic, payload string, qos byte) {
		s.dispatch(arrival{Publication{Topic: topic, Payload: []byte(payload), QoS: qos}, func() { acks++ }})
	}
	early("a/1", "1", 1)
	early("b", "2", 1)
	early("a/2", "3", 1)
	r := read(s, "a/+", 1)
	assert.Equal(t, []string{"1", "3"}, r.got)
	assert.Zero(t, acks)

	// Without a connection the broker sends them again; QoS 0 it does not.
	early("b", "4", 0)
	s.lost()
	assert.Equal(t, []string{"4"}, read(s, "b", 1).got)
	assert.True(t, r.open[0].Return(), "the broker has it")
	assert.Zero(t, acks)
}

func TestSubscriptions_KeptSessionHoldsNotMoreThanItsShare(t *testing.T) {
	s, c := connect(nil)
	s.keep = true
	lost := 0
	s.lose = func(n int) { lost += n }
	s.connected(c)
	read(s, "t", 1).cancel()
	for range maxHeld + 3 {
		c.send("t", "x")
		s.dispatch(arrival{Publication{Topic: "stray", QoS: 1}, func() {}})
	}
	assert.Equal(t, 6, lost)
	assert.Len(t, read(s, "t", 1).got, maxHeld)
	s.close()
}

func TestSubscriptions_ReturnWithoutAKeptSession(t *testing.T) {
	s, c := connect(nil)
	s.connected(c)
	r := read(s, "t", 1)
	msg := c.send("t", "1")
	assert.False(t, r.open[0].Return(), "nobody has it")
	assert.Equal(t, 1, msg.acks, "the connection does not carry it as open")
}

func TestCovers(t *testing.T) {
	for _, tc := range []struct {
		filter, other string
		want          bool
	}{
		{"a/b", "a/b", true}, {"a/b", "a/c", false}, {"a/b", "a", false}, {"a", "a/b", false},
		{"a/+", "a/b", true}, {"a/+", "a", false}, {"a/+", "a/b/c", false}, {"a/+", "a/#", false},
		{"a/#", "a", true}, {"a/#", "a/b/c", true}, {"a/#", "a/+/c", true}, {"a/#", "b", false},
		{"#", "a/b", true}, {"#", "$SYS/x", false}, {"+/x", "$SYS/x", false}, {"$SYS/#", "$SYS/x", true},
		{"#", "+/#", true}, {"+/#", "#", false},
		{"$share/g/a/#", "a/b", false}, {"a/#", "$share/g/a/b", false}, {"$share/g/a", "$share/g/a", true},
	} {
		assert.Equal(t, tc.want, covers(tc.filter, tc.other), "%s covers %s", tc.filter, tc.other)
	}
	assert.True(t, matches("$share/g/a/#", "a/b"))
}

func TestNode_ConnectsInOpen(t *testing.T) {
	n := &Node{}
	require.NoError(t, n.SetConfig(map[string]any{"url": "tcp://127.0.0.1:1"}))
	assert.False(t, n.link.(*link3).client.IsConnected())
	require.NoError(t, n.Open(nil))
	assert.True(t, n.link.(*link3).client.IsConnected(), "connecting counts, it goes on in the background")
	require.NoError(t, n.Close())
}
