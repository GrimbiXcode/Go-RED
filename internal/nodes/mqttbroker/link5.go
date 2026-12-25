package mqttbroker

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/url"
	"sync"
	"time"

	"github.com/eclipse/paho.golang/packets"
	"github.com/eclipse/paho.golang/paho"
	"github.com/eclipse/paho.golang/paho/session"
	"github.com/eclipse/paho.golang/paho/session/state"
	mqtt "github.com/eclipse/paho.mqtt.golang"

	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

const (
	connectTimeout = 30 * time.Second
	// receiveMaximum is how many messages the broker may send before the
	// first of them is acknowledged; an inbox of "mqtt in" has room for more.
	receiveMaximum = 500
	ackInterval    = 10 * time.Millisecond
)

// link5 speaks MQTT 5. The library for it connects once; run does it again.
type link5 struct {
	node   *Node
	ctx    context.Context
	cancel context.CancelFunc
	start  sync.Once
	done   chan struct{}
	// session has what is under way across connections.
	session *watchedSession
	pinger  *watchedPinger
	// sending has room for the one request that is handed over right now.
	sending chan struct{}

	mu     sync.Mutex
	client *paho.Client // nil while not connected
	// largest is the size of a packet the broker takes; 0: any.
	largest uint32
}

func newLink5(n *Node) *link5 {
	l := &link5{node: n, done: make(chan struct{}), sending: make(chan struct{}, 1),
		session: &watchedSession{SessionManager: state.NewInMemory()}}
	l.ctx, l.cancel = context.WithCancel(context.Background())
	return l
}

func (l *link5) connect() { l.start.Do(func() { go l.run() }) }

func (l *link5) run() {
	defer close(l.done)
	defer func() { _ = l.session.Close() }()
	pause := time.Second
	for {
		client, err := l.dial()
		if err == nil {
			pause = time.Second
			l.set(client)
			l.node.up()
			<-client.Done()
			l.set(nil)
			if l.ctx.Err() != nil {
				return
			}
			l.node.lost()
		} else if l.ctx.Err() == nil {
			l.node.notConnected(err)
		}
		select {
		case <-time.After(pause):
			pause = min(2*pause, maxReconnect)
		case <-l.ctx.Done():
			return
		}
	}
}

func (l *link5) set(client *paho.Client) {
	l.mu.Lock()
	l.client = client
	l.mu.Unlock()
}

func (l *link5) current() *paho.Client {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.client
}

func (l *link5) isOpen() bool { return l.current() != nil }

func (l *link5) dial() (*paho.Client, error) {
	n := l.node
	broker, err := url.Parse(n.URL)
	if err != nil {
		return nil, err
	}
	conn, err := n.open(broker, mqtt.ClientOptions{ConnectTimeout: connectTimeout})
	if err != nil {
		return nil, err
	}
	if err := l.ctx.Err(); err != nil { // this login would end the one of a successor
		_ = conn.Close()
		return nil, err
	}
	peek := &peeked{Conn: conn}
	pinger := &watchedPinger{DefaultPinger: paho.NewDefaultPinger(), sent: make(chan struct{}, 1)}
	client := paho.NewClient(paho.ClientConfig{
		Conn:                       packets.NewThreadSafeConn(peek),
		Session:                    l.session,
		PingHandler:                pinger,
		PacketTimeout:              publishTimeout,
		EnableManualAcknowledgment: true,
		SendAcksInterval:           ackInterval,
		OnPublishReceived: []func(paho.PublishReceived) (bool, error){func(r paho.PublishReceived) (bool, error) {
			n.subs.dispatch(arrival{fromPacket(r.Packet), func() { _ = r.Client.Ack(r.Packet) }})
			return true, nil
		}},
		OnClientError: func(err error) { slog.Debug("mqtt-broker: connection lost", "broker", n.address(), "err", err) },
		OnServerDisconnect: func(d *paho.Disconnect) {
			reason := fmt.Sprintf("reason 0x%02X", d.ReasonCode)
			if d.ReasonCode == packets.DisconnectSessionTakenOver {
				reason = "another client has connected with the same client ID"
			}
			slog.Warn("mqtt-broker: the broker ended the connection", "broker", n.address(), "reason", reason)
		},
	})
	maximum, expiry := uint16(receiveMaximum), uint32(0)
	if !n.CleanSession {
		expiry = n.SessionExpiry
	}
	username, password := n.Username, n.Password
	if broker.User != nil { // as the library for MQTT 3.1.1 does
		username = broker.User.Username()
		password, _ = broker.User.Password()
	}
	hello := &paho.Connect{
		ClientID: n.ClientID, KeepAlive: uint16(min(n.keepAlive()/time.Second, 65535)), CleanStart: n.CleanSession,
		Username: username, UsernameFlag: username != "", Password: []byte(password), PasswordFlag: password != "",
		Properties: &paho.ConnectProperties{ReceiveMaximum: &maximum, SessionExpiryInterval: &expiry},
	}
	if will := n.announcement(whenLost); will != nil {
		hello.WillMessage = &paho.WillMessage{Topic: will.Topic, Payload: will.Payload, QoS: will.QoS, Retain: will.Retain}
		hello.WillProperties = &paho.WillProperties{}
	}
	answer, err := client.Connect(l.ctx, hello)
	if err != nil {
		if answer != nil && answer.ReasonCode >= 0x80 {
			return nil, &refused5{answer.ReasonCode, answer.Properties}
		}
		if peek.old() {
			return nil, &refused5{packets.ConnackUnsupportedProtocolVersion, nil}
		}
		return nil, err
	}
	l.mu.Lock()
	l.pinger, l.largest = pinger, 0
	if answer.Properties != nil && answer.Properties.MaximumPacketSize != nil {
		l.largest = *answer.Properties.MaximumPacketSize
	}
	l.mu.Unlock()
	return client, nil
}

// disconnect gives the last acknowledgements a moment to go out. It does not
// wait for an attempt to connect.
func (l *link5) disconnect() {
	client := l.current()
	if client != nil {
		time.Sleep(3 * ackInterval)
	}
	l.cancel()
	if client != nil {
		_ = client.Disconnect(&paho.Disconnect{})
		<-l.done
	}
}

// begin waits for the turn to hand a request over.
func (l *link5) begin(ctx context.Context) (*paho.Client, error) {
	select {
	case l.sending <- struct{}{}:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	if client := l.current(); client != nil {
		return client, nil
	}
	<-l.sending
	return nil, ErrNotConnected
}

func (l *link5) publish(ctx context.Context, p Publication) token {
	client, err := l.begin(ctx)
	if err != nil {
		return failed(err)
	}
	defer func() { <-l.sending }()
	packet := toPacket(p)
	if err := l.fits(packet); err != nil {
		return failed(err)
	}
	// The library either waits for the broker's answer or never tells it. So
	// it does not wait, and the answer is taken from the session.
	l.session.response = nil
	if _, err := client.PublishWithOptions(ctx, packet, paho.PublishOptions{Method: paho.PublishMethod_AsyncSend}); err != nil && l.session.response == nil {
		return failed(err)
	}
	if p.QoS == 0 {
		return failed(nil)
	}
	r, response := newResult(), l.session.response
	go func() { r.finish(published(<-response)) }()
	return r
}

// fits refuses a message that is too large for the broker, which would end the
// connection.
func (l *link5) fits(p *paho.Publish) error {
	l.mu.Lock()
	largest := l.largest
	l.mu.Unlock()
	if largest == 0 {
		return nil
	}
	size, err := p.Packet().WriteTo(io.Discard)
	if err != nil {
		return registry.Permanent(err)
	}
	if size > int64(largest) {
		return registry.Permanent(fmt.Errorf("the message is too large: %d bytes, the broker takes %d", size, largest))
	}
	return nil
}

// published is what an answer to a message with QoS 1 or 2 means.
func published(answer packets.ControlPacket) error {
	code, reason := byte(0), ""
	switch p := answer.Content.(type) {
	case *packets.Puback:
		code, reason = p.ReasonCode, p.Reason()
	case *packets.Pubrec:
		code, reason = p.ReasonCode, p.Reason()
	case *packets.Pubcomp: // the broker has had it since its PUBREC
	default:
		return errors.New("the connection was lost before the broker confirmed it")
	}
	if code >= 0x80 {
		err := fmt.Errorf("the broker refused it: %s", reason)
		if code == packets.PubackTopicNameInvalid || code == packets.PubackPayloadFormatInvalid {
			return registry.Permanent(err)
		}
		return err
	}
	return nil
}

func (l *link5) subscribe(filter string, qos byte) token {
	return l.request(func(ctx context.Context, client *paho.Client) error {
		answer, err := client.Subscribe(ctx, &paho.Subscribe{Subscriptions: []paho.SubscribeOptions{{Topic: filter, QoS: qos}}})
		if answer != nil && len(answer.Reasons) > 0 && answer.Reasons[0] >= 0x80 {
			return fmt.Errorf("%w (reason 0x%02X)", errRefusedSubscription, answer.Reasons[0])
		}
		return err
	})
}

func (l *link5) unsubscribe(filter string) token {
	return l.request(func(ctx context.Context, client *paho.Client) error {
		_, err := client.Unsubscribe(ctx, &paho.Unsubscribe{Topics: []string{filter}})
		return err
	})
}

// request runs do, which waits for the broker's answer, and returns when the
// request is on its way.
func (l *link5) request(do func(context.Context, *paho.Client) error) token {
	client, err := l.begin(l.ctx)
	if err != nil {
		return failed(err)
	}
	defer func() { <-l.sending }()
	l.mu.Lock()
	sent := l.pinger.sent
	l.mu.Unlock()
	select {
	case <-sent: // of an earlier packet
	default:
	}
	r := newResult()
	go func() { r.finish(do(l.ctx, client)) }()
	select {
	case <-sent:
	case <-r.done:
	}
	return r
}

// watchedPinger is told by the library about every packet that is out.
type watchedPinger struct {
	*paho.DefaultPinger
	sent chan struct{}
}

func (p *watchedPinger) PacketSent() {
	p.DefaultPinger.PacketSent()
	select {
	case p.sent <- struct{}{}:
	default:
	}
}

// watchedSession notes where the answer to the last message goes. Only the
// one who holds link5.sending publishes and reads it.
type watchedSession struct {
	session.SessionManager
	response <-chan packets.ControlPacket
}

func (s *watchedSession) AddToSession(ctx context.Context, p session.Packet) (<-chan packets.ControlPacket, error) {
	response, err := s.SessionManager.AddToSession(ctx, p)
	if p.Type() == packets.PUBLISH && err == nil {
		s.response = response
	}
	return response, err
}

// peeked notes the first bytes from the broker. One that does not know MQTT 5
// answers in the older form, which the library cannot read.
type peeked struct {
	net.Conn
	mu   sync.Mutex
	head []byte
}

func (c *peeked) Read(p []byte) (int, error) {
	n, err := c.Conn.Read(p)
	c.mu.Lock()
	defer c.mu.Unlock()
	if missing := 2 - len(c.head); missing > 0 {
		c.head = append(c.head, p[:min(n, missing)]...)
	}
	return n, err
}

// old reports whether the answer is a CONNACK of two bytes; with MQTT 5 it
// has three at least.
func (c *peeked) old() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return bytes.Equal(c.head, []byte{0x20, 2})
}

// refused5 is a broker's answer to CONNECT.
type refused5 struct {
	code       byte
	properties *paho.ConnackProperties
}

func (e *refused5) Error() string {
	text := map[byte]string{
		packets.ConnackUnsupportedProtocolVersion: "the broker does not know MQTT 5",
		packets.ConnackInvalidClientID:            "the broker refuses the client ID",
		packets.ConnackBadUsernameOrPassword:      "the user name or the password is wrong",
		packets.ConnackNotAuthorized:              "the broker does not allow this login",
		packets.ConnackBanned:                     "the broker has banned this client",
		packets.ConnackServerUnavailable:          "the broker is not available",
		packets.ConnackQoSNotSupported:            "the broker does not take the QoS of the message for a lost connection",
		packets.ConnackRetainNotSupported:         "the broker keeps no messages, as asked for a lost connection",
	}[e.code]
	if text == "" {
		text = "the broker refuses the connection"
	}
	text = fmt.Sprintf("%s (reason 0x%02X)", text, e.code)
	if e.properties != nil && e.properties.ReasonString != "" {
		text += ": " + e.properties.ReasonString
	}
	return text
}

func (e *refused5) lasting() bool {
	switch e.code {
	case packets.ConnackUnsupportedProtocolVersion, packets.ConnackInvalidClientID, packets.ConnackBadUsernameOrPassword,
		packets.ConnackNotAuthorized, packets.ConnackBanned, packets.ConnackQoSNotSupported, packets.ConnackRetainNotSupported:
		return true
	}
	return false
}

func fromPacket(p *paho.Publish) Publication {
	out := Publication{Topic: p.Topic, Payload: p.Payload, QoS: p.QoS, Retain: p.Retain}
	if q := p.Properties; q != nil && (q.ContentType != "" || q.ResponseTopic != "" || q.CorrelationData != nil || q.MessageExpiry != nil || len(q.User) > 0) {
		out.Properties = &Properties{ContentType: q.ContentType, ResponseTopic: q.ResponseTopic, CorrelationData: q.CorrelationData, Expiry: q.MessageExpiry}
		for _, u := range q.User {
			out.Properties.User = append(out.Properties.User, UserProperty{u.Key, u.Value})
		}
	}
	return out
}

func toPacket(p Publication) *paho.Publish {
	out := &paho.Publish{Topic: p.Topic, Payload: p.Payload, QoS: p.QoS, Retain: p.Retain}
	if q := p.Properties; q != nil {
		out.Properties = &paho.PublishProperties{ContentType: q.ContentType, ResponseTopic: q.ResponseTopic, CorrelationData: q.CorrelationData, MessageExpiry: q.Expiry}
		for _, u := range q.User {
			out.Properties.User.Add(u.Name, u.Value)
		}
	}
	return out
}
