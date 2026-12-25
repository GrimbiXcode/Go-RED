package mqttbroker

import (
	"context"
	"fmt"
	"net"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/eclipse/paho.golang/packets"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

// broker5 notes what a client sends and answers it.
type broker5 struct {
	url    string
	code   byte // of CONNACK
	refuse byte // of SUBACK and PUBACK, if set
	// largest is the maximum packet size the broker tells, if set.
	largest *uint32

	mu    sync.Mutex
	hello []*packets.Connect
	log   []string
	conn  net.Conn
	acked []uint16
}

func start5(t *testing.T) *broker5 {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { _ = ln.Close() })
	b := &broker5{url: "tcp://" + ln.Addr().String()}
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go b.serve(conn)
		}
	}()
	return b
}

func (b *broker5) serve(conn net.Conn) {
	defer conn.Close()
	for {
		p, err := packets.ReadPacket(conn)
		if err != nil {
			return
		}
		b.mu.Lock()
		var answer packets.Packet
		switch c := p.Content.(type) {
		case *packets.Connect:
			b.hello, b.conn = append(b.hello, c), conn
			answer = &packets.Connack{ReasonCode: b.code, SessionPresent: !c.CleanStart, Properties: &packets.Properties{MaximumPacketSize: b.largest}}
		case *packets.Subscribe:
			b.log = append(b.log, "+"+c.Subscriptions[0].Topic)
			answer = &packets.Suback{PacketID: c.PacketID, Reasons: []byte{max(c.Subscriptions[0].QoS, b.refuse)}, Properties: &packets.Properties{}}
		case *packets.Unsubscribe:
			b.log = append(b.log, "-"+c.Topics[0])
			answer = &packets.Unsuback{PacketID: c.PacketID, Reasons: []byte{0}, Properties: &packets.Properties{}}
		case *packets.Publish:
			b.log = append(b.log, c.Topic+"="+string(c.Payload))
			if c.QoS == 1 {
				answer = &packets.Puback{PacketID: c.PacketID, ReasonCode: b.refuse, Properties: &packets.Properties{}}
			}
		case *packets.Puback:
			b.acked = append(b.acked, c.PacketID)
		case *packets.Pingreq:
			answer = &packets.Pingresp{}
		case *packets.Disconnect:
			b.log = append(b.log, "bye")
		}
		b.mu.Unlock()
		if answer != nil {
			if _, err := answer.WriteTo(conn); err != nil {
				return
			}
		}
	}
}

func (b *broker5) seen() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return strings.Join(b.log, " ")
}

func (b *broker5) send(t *testing.T, p *packets.Publish) {
	t.Helper()
	b.mu.Lock()
	conn := b.conn
	b.mu.Unlock()
	_, err := p.WriteTo(conn)
	require.NoError(t, err)
}

func eventually(t *testing.T, what func() bool) {
	t.Helper()
	require.Eventually(t, what, 5*time.Second, 2*time.Millisecond)
}

func config5(url string, more map[string]any) map[string]any {
	c := map[string]any{"url": url, "protocolVersion": "5"}
	for k, v := range more {
		c[k] = v
	}
	return c
}

func rt5() *registry.NodeRuntime { return registry.NewNodeRuntime(registry.RuntimeOptions{}) }

func TestLink5_SaysHelloAndGoodbye(t *testing.T) {
	b := start5(t)
	n := &Node{}
	require.NoError(t, n.SetConfig(config5(b.url, map[string]any{
		"clientId": "line1", "cleanSession": false, "sessionExpirySec": 60.0, "keepAliveSec": 30.0, "username": "u", "password": "p",
		"birthTopic": "state", "birthPayload": "on", "birthQos": 1.0, "closeTopic": "state",
		"willTopic": "state", "willPayload": "lost", "willQos": 1.0, "willRetain": true,
	})))
	defer n.Subscribe(Subscription{Filter: "a", Message: func(m *Message) { m.Ack() }, Connected: func(bool) {}, Failed: func(error) {}})()
	require.NoError(t, n.Open(rt5()))
	eventually(t, func() bool { return b.seen() == "state=on +a" })
	require.NoError(t, n.Close())
	eventually(t, func() bool { return b.seen() == "state=on +a state=offline bye" })

	hello := b.hello[0]
	assert.Equal(t, []any{"line1", false, uint16(30), "u", "p"}, []any{hello.ClientID, hello.CleanStart, hello.KeepAlive, hello.Username, string(hello.Password)})
	assert.Equal(t, uint32(60), *hello.Properties.SessionExpiryInterval)
	assert.Equal(t, []any{true, "state", "lost", byte(1), true}, []any{hello.WillFlag, hello.WillTopic, string(hello.WillMessage), hello.WillQOS, hello.WillRetain})
	assert.ErrorIs(t, n.Publish(context.Background(), Publication{}, nil), ErrNotConnected, "closed")
}

func TestLink5_Messages(t *testing.T) {
	b := start5(t)
	n := &Node{}
	require.NoError(t, n.SetConfig(config5(b.url, nil)))
	defer n.Close()
	got := make(chan *Message, 10)
	cancel := n.Subscribe(Subscription{Filter: "in", QoS: 1, Message: func(m *Message) { got <- m }, Connected: func(bool) {}, Failed: func(error) {}})
	require.NoError(t, n.Open(rt5()))
	eventually(t, func() bool { return b.seen() == "+in" })
	assert.True(t, b.hello[0].CleanStart)

	expiry := uint32(9)
	b.send(t, &packets.Publish{Topic: "in", PacketID: 7, QoS: 1, Payload: []byte("x"), Properties: &packets.Properties{
		ContentType: "text/plain", ResponseTopic: "r", CorrelationData: []byte{1}, MessageExpiry: &expiry, User: []packets.User{{Key: "k", Value: "v"}}}})
	b.send(t, &packets.Publish{Topic: "in", PacketID: 8, QoS: 1, Payload: []byte("y"), Properties: &packets.Properties{}})
	first, second := <-got, <-got
	assert.Equal(t, Publication{Topic: "in", Payload: []byte("x"), QoS: 1, Properties: &Properties{ContentType: "text/plain", ResponseTopic: "r",
		CorrelationData: []byte{1}, Expiry: &expiry, User: []UserProperty{{"k", "v"}}}}, first.Publication)
	assert.Nil(t, second.Properties)
	b.mu.Lock()
	assert.Empty(t, b.acked)
	b.mu.Unlock()
	first.Ack()
	second.Ack()
	eventually(t, func() bool { b.mu.Lock(); defer b.mu.Unlock(); return fmt.Sprint(b.acked) == "[7 8]" })

	want := "+in"
	for i := range 50 { // in the order they were handed over
		sent, done := make(chan struct{}), make(chan error, 1)
		go func() {
			done <- n.Publish(context.Background(), Publication{Topic: "out", Payload: fmt.Append(nil, i), QoS: byte(i % 2)}, func() { close(sent) })
		}()
		<-sent
		t.Cleanup(func() { assert.NoError(t, <-done) })
		want += fmt.Sprintf(" out=%d", i)
	}
	cancel()
	eventually(t, func() bool { return b.seen() == want+" -in" })
}

func TestLink5_ComesBack(t *testing.T) {
	b := start5(t)
	n, h := openWith(t, rt5(), config5(b.url, map[string]any{"birthTopic": "s", "birthPayload": ""}))
	eventually(t, func() bool { return b.seen() == "s= +greeting" })
	b.mu.Lock()
	b.conn.Close()
	b.mu.Unlock()
	eventually(t, func() bool { c, _ := h.state(); return !c })
	require.NoError(t, n.Publish(context.Background(), Publication{Topic: "after", QoS: 1}, nil), "waits for the connection")
	eventually(t, func() bool {
		return strings.HasPrefix(b.seen(), "s= +greeting s= ") && strings.Contains(b.seen(), "after=")
	})
}

func TestLink5_Refusals(t *testing.T) {
	b := start5(t)
	b.refuse = 0x87
	n, h := openWith(t, rt5(), config5(b.url, nil))
	eventually(t, func() bool { _, f := h.state(); return len(f) == 1 })
	assert.ErrorIs(t, h.failed[0], errRefusedSubscription)
	assert.NoError(t, n.Refused(), "the connection is fine")
	assert.ErrorContains(t, n.Publish(context.Background(), Publication{Topic: "x", QoS: 1}, nil), "refused")
	assert.NoError(t, n.Publish(context.Background(), Publication{Topic: "x"}, nil), "nobody answers QoS 0")

	b = start5(t)
	b.code = packets.ConnackNotAuthorized
	n, h = openWith(t, rt5(), config5(b.url, nil))
	eventually(t, func() bool { _, f := h.state(); return len(f) == 1 })
	assert.ErrorContains(t, n.Refused(), "does not allow this login (reason 0x87)")

	b = start5(t)
	b.code = packets.ConnackServerBusy
	n, _ = openWith(t, rt5(), config5(b.url, nil))
	eventually(t, func() bool { b.mu.Lock(); defer b.mu.Unlock(); return len(b.hello) == 1 })
	assert.NoError(t, n.Refused(), "that passes")
}

// What the broker will never take must not come again from a buffer.
func TestLink5_TheMessagesFault(t *testing.T) {
	publish := func(b *broker5, p Publication) error {
		n, _ := openWith(t, rt5(), config5(b.url, nil))
		return n.Publish(context.Background(), p, nil)
	}
	for code, permanent := range map[byte]bool{packets.PubackTopicNameInvalid: true, packets.PubackPayloadFormatInvalid: true,
		packets.PubackNotAuthorized: false, packets.PubackQuotaExceeded: false} {
		b := start5(t)
		b.refuse = code
		err := publish(b, Publication{Topic: "x", QoS: 1})
		require.Error(t, err)
		assert.Equal(t, permanent, registry.IsPermanent(err), "0x%02X", code)
	}

	b := start5(t)
	b.largest = new(uint32)
	*b.largest = 100
	// Header 2, topic 2+1, packet ID 2, properties 1.
	require.NoError(t, publish(b, Publication{Topic: "x", QoS: 1, Payload: make([]byte, 92)}))
	err := publish(b, Publication{Topic: "x", QoS: 1, Payload: make([]byte, 93)})
	assert.ErrorContains(t, err, "101 bytes, the broker takes 100")
	assert.True(t, registry.IsPermanent(err))
}

func TestLink5_BrokerKnowsOnlyTheOldVersion(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	defer ln.Close()
	go func() {
		if conn, err := ln.Accept(); err == nil {
			_, _ = packets.ReadPacket(conn)
			_, _ = conn.Write([]byte{0x20, 2, 0, 1})
			_ = conn.Close()
		}
	}()
	n, h := openWith(t, rt5(), config5("tcp://"+ln.Addr().String(), nil))
	eventually(t, func() bool { _, f := h.state(); return len(f) == 1 })
	assert.ErrorContains(t, n.Refused(), "does not know MQTT 5")
}

// A stop does not wait for a broker that does not answer.
func TestLink5_ClosesWhileConnecting(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	defer ln.Close()
	n, _ := openWith(t, rt5(), config5("tcp://"+ln.Addr().String(), nil))
	conn, err := ln.Accept()
	require.NoError(t, err)
	defer conn.Close()
	start := time.Now()
	require.NoError(t, n.Close())
	assert.Less(t, time.Since(start), time.Second)
	assert.False(t, n.link.isOpen())
}

func TestSetConfig_SessionNeedsAClientID(t *testing.T) {
	n := &Node{}
	require.NoError(t, n.SetConfig(map[string]any{"url": "tcp://127.0.0.1:1", "cleanSession": false}))
	assert.True(t, n.CleanSession, "nobody could find it again")
	var told []error
	require.NoError(t, n.Open(registry.NewNodeRuntime(registry.RuntimeOptions{Error: func(err error, _ registry.Msg) { told = append(told, err) }})))
	defer n.Close()
	require.Len(t, told, 1)
	assert.ErrorContains(t, told[0], "client ID")
	assert.NotEmpty(t, n.ClientID)

	for _, bad := range []map[string]any{{}, {"url": "x", "protocolVersion": "4"}, {"url": "x", "willTopic": "a/#"}, {"url": "x", "birthTopic": "a", "birthQos": 3.0}} {
		assert.Error(t, (&Node{}).SetConfig(bad), "%v", bad)
	}
}

func TestUserObject(t *testing.T) {
	list := []UserProperty{{"a", "1"}, {"b", "2"}, {"b", "3"}, {"b", "4"}}
	object := UserObject(list)
	assert.Equal(t, map[string]any{"a": "1", "b": []any{"2", "3", "4"}}, object)
	assert.Equal(t, list, UserProperties(object))
}
