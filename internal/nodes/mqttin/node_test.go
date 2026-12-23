package mqttin

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/GrimbiXcode/Go-RED/internal/nodes/nodetest"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
	mqtt "github.com/eclipse/paho.mqtt.golang"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// fakeToken is a mqtt.Token that is always already complete/successful.
type fakeToken struct{}

func (fakeToken) Wait() bool                     { return true }
func (fakeToken) WaitTimeout(time.Duration) bool { return true }
func (fakeToken) Done() <-chan struct{}          { ch := make(chan struct{}); close(ch); return ch }
func (fakeToken) Error() error                   { return nil }

// fakeClient records the last Subscribe call so a test can drive the
// stored MessageHandler directly, simulating an incoming publish without a
// real broker. Mutex-protected since Start's OnConnect callback runs in a
// goroutine the test doesn't otherwise synchronize with.
type fakeClient struct {
	mu              sync.Mutex
	subscribedTopic string
	subscribedQoS   byte
	handler         mqtt.MessageHandler
}

func (c *fakeClient) IsConnected() bool                                  { return true }
func (c *fakeClient) IsConnectionOpen() bool                             { return true }
func (c *fakeClient) Connect() mqtt.Token                                { return fakeToken{} }
func (c *fakeClient) Disconnect(quiesce uint)                            {}
func (c *fakeClient) Publish(string, byte, bool, interface{}) mqtt.Token { return fakeToken{} }
func (c *fakeClient) Subscribe(topic string, qos byte, callback mqtt.MessageHandler) mqtt.Token {
	c.mu.Lock()
	c.subscribedTopic = topic
	c.subscribedQoS = qos
	c.handler = callback
	c.mu.Unlock()
	return fakeToken{}
}
func (c *fakeClient) SubscribeMultiple(map[string]byte, mqtt.MessageHandler) mqtt.Token {
	return fakeToken{}
}
func (c *fakeClient) Unsubscribe(...string) mqtt.Token        { return fakeToken{} }
func (c *fakeClient) AddRoute(string, mqtt.MessageHandler)    {}
func (c *fakeClient) OptionsReader() mqtt.ClientOptionsReader { return mqtt.ClientOptionsReader{} }

func (c *fakeClient) snapshot() (topic string, qos byte, handler mqtt.MessageHandler) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.subscribedTopic, c.subscribedQoS, c.handler
}

// fakeBroker implements mqttbroker.Broker without any real network
// connection - OnConnect fires the handler immediately with a fakeClient.
type fakeBroker struct {
	client *fakeClient
}

func (b *fakeBroker) Client() mqtt.Client { return b.client }
func (b *fakeBroker) OnConnect(handler func(mqtt.Client)) {
	handler(b.client)
}

// SetConfig only exists to satisfy registry.Node, since NodeRuntime.GetNode
// returns that interface - mqttin type-asserts the result to
// mqttbroker.Broker and never calls it.
func (b *fakeBroker) SetConfig(map[string]any) error { return nil }

// runtimeWith builds a NodeRuntime whose GetNode resolves id to node.
func runtimeWith(id string, node registry.Node) *registry.NodeRuntime {
	return registry.NewNodeRuntime(registry.RuntimeOptions{
		FlowID: "f1", NodeID: "mqttin-1", NodeType: "mqtt in",
		GetNode: func(nodeID string) (registry.Node, bool) {
			if node != nil && nodeID == id {
				return node, true
			}
			return nil, false
		},
	})
}

// fakeMessage implements mqtt.Message for driving a subscription's
// callback directly in tests.
type fakeMessage struct {
	topic    string
	payload  []byte
	qos      byte
	retained bool
}

func (m fakeMessage) Duplicate() bool   { return false }
func (m fakeMessage) Qos() byte         { return m.qos }
func (m fakeMessage) Retained() bool    { return m.retained }
func (m fakeMessage) Topic() string     { return m.topic }
func (m fakeMessage) MessageID() uint16 { return 0 }
func (m fakeMessage) Payload() []byte   { return m.payload }
func (m fakeMessage) Ack()              {}

func TestNode_SetConfig(t *testing.T) {
	n := &Node{}
	require.NoError(t, n.SetConfig(map[string]interface{}{"broker": "b1", "topic": "sensors/#", "qos": float64(1)}))
	assert.Equal(t, "b1", n.Broker)
	assert.Equal(t, "sensors/#", n.Topic)
	assert.Equal(t, byte(1), n.QoS)
}

func TestNode_Validate(t *testing.T) {
	assert.Error(t, (&Node{}).Validate())
	assert.Error(t, (&Node{Broker: "b1"}).Validate())
	assert.Error(t, (&Node{Broker: "b1", Topic: "t", QoS: 5}).Validate())
	assert.NoError(t, (&Node{Broker: "b1", Topic: "t"}).Validate())
}

func TestNode_Start_SubscribesAndEmitsOnMessage(t *testing.T) {
	fc := &fakeClient{}
	broker := &fakeBroker{client: fc}
	rec := &nodetest.Recorder{}
	n := &Node{Broker: "b1", Topic: "sensors/temp", QoS: 1}
	nodetest.Start(t, n, runtimeWith("b1", broker), rec)

	var topic string
	var qos byte
	var handler mqtt.MessageHandler
	require.Eventually(t, func() bool {
		topic, qos, handler = fc.snapshot()
		return handler != nil
	}, time.Second, 5*time.Millisecond)
	assert.Equal(t, "sensors/temp", topic)
	assert.Equal(t, byte(1), qos)

	handler(fc, fakeMessage{topic: "sensors/temp", payload: []byte("21.5"), qos: 1, retained: true})

	sent := rec.WaitFor(t, 1, time.Second)
	assert.Equal(t, 0, sent[0].Port)
	received := sent[0].Msg
	assert.Equal(t, "sensors/temp", received["topic"])
	assert.Equal(t, "21.5", received["payload"])
	assert.Equal(t, float64(1), received["qos"])
	assert.Equal(t, true, received["retain"])
}

func TestNode_Start_NoRuntime_Errors(t *testing.T) {
	n := &Node{Broker: "b1", Topic: "t"}
	err := n.Start(context.Background(), &nodetest.Recorder{})
	assert.Error(t, err)
}

func TestNode_Start_UnknownBroker_Errors(t *testing.T) {
	ctx := nodetest.Context(runtimeWith("b1", nil))
	n := &Node{Broker: "missing", Topic: "t"}
	err := n.Start(ctx, &nodetest.Recorder{})
	assert.Error(t, err)
}

type ackMessage struct {
	fakeMessage
	acked chan struct{}
}

func (m ackMessage) Ack() { close(m.acked) }

// The broker sends no more than a few unacknowledged messages, so
// acknowledging late is what slows it down.
func TestNode_AcknowledgesOnceTheFlowTookTheMessage(t *testing.T) {
	fc := &fakeClient{}
	flow := nodetest.NewFullFlow()
	n := &Node{Broker: "b1", Topic: "t", QoS: 1}
	nodetest.Start(t, n, runtimeWith("b1", &fakeBroker{client: fc}), flow)
	var handler mqtt.MessageHandler
	require.Eventually(t, func() bool { _, _, handler = fc.snapshot(); return handler != nil }, time.Second, time.Millisecond)

	msg := ackMessage{fakeMessage{topic: "t", qos: 1}, make(chan struct{})}
	handler(fc, msg) // returns although the flow is full
	select {
	case <-msg.acked:
		t.Fatal("acknowledged before the flow took it")
	case <-time.After(30 * time.Millisecond):
	}
	flow.Open()
	select {
	case <-msg.acked:
	case <-time.After(time.Second):
		t.Fatal("not acknowledged")
	}
	assert.Equal(t, 1, flow.Len())
}
