package mqttout

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/GrimbiXcode/Go-RED/internal/nodes/mqttbroker"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/nodetest"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
	mqtt "github.com/eclipse/paho.mqtt.golang"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type fakeToken struct{ err error }

func (t fakeToken) Wait() bool                     { return true }
func (t fakeToken) WaitTimeout(time.Duration) bool { return true }
func (t fakeToken) Done() <-chan struct{}          { ch := make(chan struct{}); close(ch); return ch }
func (t fakeToken) Error() error                   { return t.err }

// fakeClient records the last Publish call.
type fakeClient struct {
	mu              sync.Mutex
	publishedTopic  string
	publishedQoS    byte
	publishedRetain bool
	publishedData   interface{}
	publishErr      error
}

func (c *fakeClient) IsConnected() bool       { return true }
func (c *fakeClient) IsConnectionOpen() bool  { return true }
func (c *fakeClient) Connect() mqtt.Token     { return fakeToken{} }
func (c *fakeClient) Disconnect(quiesce uint) {}
func (c *fakeClient) Publish(topic string, qos byte, retained bool, payload interface{}) mqtt.Token {
	c.mu.Lock()
	c.publishedTopic = topic
	c.publishedQoS = qos
	c.publishedRetain = retained
	c.publishedData = payload
	c.mu.Unlock()
	return fakeToken{err: c.publishErr}
}
func (c *fakeClient) Subscribe(string, byte, mqtt.MessageHandler) mqtt.Token { return fakeToken{} }
func (c *fakeClient) SubscribeMultiple(map[string]byte, mqtt.MessageHandler) mqtt.Token {
	return fakeToken{}
}
func (c *fakeClient) Unsubscribe(...string) mqtt.Token        { return fakeToken{} }
func (c *fakeClient) AddRoute(string, mqtt.MessageHandler)    {}
func (c *fakeClient) OptionsReader() mqtt.ClientOptionsReader { return mqtt.ClientOptionsReader{} }

type fakeBroker struct {
	client *fakeClient
	// slots limits what is under way, if set.
	slots chan struct{}
	down  error
}

func (b *fakeBroker) Reserve(ctx context.Context, _ byte) (func(), error) {
	if b.slots == nil {
		return func() {}, nil
	}
	select {
	case b.slots <- struct{}{}:
		return func() { <-b.slots }, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (b *fakeBroker) Client() mqtt.Client                      { return b.client }
func (b *fakeBroker) Refused() error                           { return nil }
func (b *fakeBroker) Ready(context.Context) error              { return b.down }
func (b *fakeBroker) Subscribe(mqttbroker.Subscription) func() { return func() {} }

func (b *fakeBroker) SetConfig(map[string]any) error { return nil }

func runtimeWithBroker(broker *fakeBroker) context.Context {
	rt := registry.NewNodeRuntime(registry.RuntimeOptions{FlowID: "f1", NodeID: "mqttout-1", NodeType: "mqtt out", GetNode: func(nodeID string) (registry.Node, bool) {
		if nodeID == "b1" {
			return broker, true
		}
		return nil, false
	}})
	return registry.WithRuntime(context.Background(), rt)
}

func TestNode_SetConfig(t *testing.T) {
	n := &Node{}
	require.NoError(t, n.SetConfig(map[string]interface{}{"broker": "b1", "topic": "out/topic", "qos": float64(2), "retain": true}))
	assert.Equal(t, "b1", n.Broker)
	assert.Equal(t, "out/topic", n.Topic)
	assert.Equal(t, byte(2), n.QoS)
	assert.True(t, n.Retain)
}

func TestNode_Validate(t *testing.T) {
	assert.Error(t, (&Node{}).Validate())
	assert.Error(t, (&Node{Broker: "b1", QoS: 5}).Validate())
	assert.NoError(t, (&Node{Broker: "b1"}).Validate())
}

func TestNode_Receive_PublishesConfiguredTopic(t *testing.T) {
	fc := &fakeClient{}
	ctx := runtimeWithBroker(&fakeBroker{client: fc})

	n := &Node{Broker: "b1", Topic: "out/topic", QoS: 1, Retain: true}
	out, err := nodetest.Single(t, ctx, n, registry.Msg{"payload": "hello", "topic": "ignored"})
	require.NoError(t, err)
	assert.Equal(t, "hello", out["payload"])

	fc.mu.Lock()
	defer fc.mu.Unlock()
	assert.Equal(t, "out/topic", fc.publishedTopic)
	assert.Equal(t, byte(1), fc.publishedQoS)
	assert.True(t, fc.publishedRetain)
	assert.Equal(t, []byte("hello"), fc.publishedData)
}

func TestNode_Receive_FallsBackToMsgTopic(t *testing.T) {
	fc := &fakeClient{}
	ctx := runtimeWithBroker(&fakeBroker{client: fc})

	n := &Node{Broker: "b1"}
	_, err := nodetest.Single(t, ctx, n, registry.Msg{"payload": "x", "topic": "from-msg"})
	require.NoError(t, err)

	fc.mu.Lock()
	defer fc.mu.Unlock()
	assert.Equal(t, "from-msg", fc.publishedTopic)
}

func TestNode_Receive_NoTopic_Errors(t *testing.T) {
	fc := &fakeClient{}
	ctx := runtimeWithBroker(&fakeBroker{client: fc})

	n := &Node{Broker: "b1"}
	_, err := nodetest.Single(t, ctx, n, registry.Msg{"payload": "x"})
	assert.Error(t, err)
}

func TestNode_Receive_JSONPayload(t *testing.T) {
	fc := &fakeClient{}
	ctx := runtimeWithBroker(&fakeBroker{client: fc})

	n := &Node{Broker: "b1", Topic: "t"}
	_, err := nodetest.Single(t, ctx, n, registry.Msg{"payload": map[string]interface{}{"a": float64(1)}})
	require.NoError(t, err)

	fc.mu.Lock()
	defer fc.mu.Unlock()
	assert.JSONEq(t, `{"a":1}`, string(fc.publishedData.([]byte)))
}

func TestNode_Receive_PublishError(t *testing.T) {
	fc := &fakeClient{publishErr: assertErr{}}
	ctx := runtimeWithBroker(&fakeBroker{client: fc})

	n := &Node{Broker: "b1", Topic: "t"}
	_, err := nodetest.Single(t, ctx, n, registry.Msg{"payload": "x"})
	assert.Error(t, err)
}

func TestNode_Receive_WithoutAConnectionNothingIsSent(t *testing.T) {
	fc := &fakeClient{}
	ctx := runtimeWithBroker(&fakeBroker{client: fc, down: mqttbroker.ErrNotConnected})

	msg, err := nodetest.Single(t, ctx, &Node{Broker: "b1", Topic: "t"}, registry.Msg{"payload": "x"})
	assert.ErrorIs(t, err, mqttbroker.ErrNotConnected)
	assert.Nil(t, msg)
	assert.Nil(t, fc.publishedData)
}

type assertErr struct{}

func (assertErr) Error() string { return "publish failed" }

func TestNode_Receive_NoRuntime_Errors(t *testing.T) {
	n := &Node{Broker: "b1", Topic: "t"}
	_, err := nodetest.Single(t, context.Background(), n, registry.Msg{"payload": "x"})
	assert.Error(t, err)
}

func TestNode_Receive_UnknownBroker_Errors(t *testing.T) {
	ctx := runtimeWithBroker(nil)
	n := &Node{Broker: "wrong-id", Topic: "t"}
	_, err := nodetest.Single(t, ctx, n, registry.Msg{"payload": "x"})
	assert.Error(t, err)
}

func TestNode_Receive_WaitsForItsTurn(t *testing.T) {
	broker := &fakeBroker{client: &fakeClient{}, slots: make(chan struct{}, 1)}
	n := &Node{Broker: "b1", Topic: "t", QoS: 2}
	for range 2 {
		require.NoError(t, n.Receive(runtimeWithBroker(broker), registry.Msg{"payload": "x"}, &nodetest.Recorder{}))
	}
	assert.Empty(t, broker.slots, "given back")

	broker.slots <- struct{}{}
	ctx, cancel := context.WithCancel(runtimeWithBroker(broker))
	time.AfterFunc(20*time.Millisecond, cancel)
	assert.ErrorIs(t, n.Receive(ctx, registry.Msg{"payload": "x"}, &nodetest.Recorder{}), context.Canceled)
}
