package mqttin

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

// fakeBroker implements mqttbroker.Broker without a connection: it keeps
// the subscription for the test to drive.
type fakeBroker struct {
	mu    sync.Mutex
	sub   *mqttbroker.Subscription
	ended bool
}

func (b *fakeBroker) Client() mqtt.Client { return nil }

func (b *fakeBroker) Refused() error                                { return nil }
func (b *fakeBroker) Ready(context.Context) error                   { return nil }
func (b *fakeBroker) Reserve(context.Context, byte) (func(), error) { return func() {}, nil }
func (b *fakeBroker) Subscribe(sub mqttbroker.Subscription) func() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.sub = &sub
	return func() {
		b.mu.Lock()
		defer b.mu.Unlock()
		b.ended = true
	}
}

func (b *fakeBroker) wait(t *testing.T) *mqttbroker.Subscription {
	t.Helper()
	require.Eventually(t, func() bool {
		b.mu.Lock()
		defer b.mu.Unlock()
		return b.sub != nil
	}, time.Second, time.Millisecond)
	return b.sub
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
	broker := &fakeBroker{}
	rec := &nodetest.Recorder{}
	n := &Node{Broker: "b1", Topic: "sensors/temp", QoS: 1}
	nodetest.Start(t, n, runtimeWith("b1", broker), rec)

	sub := broker.wait(t)
	assert.Equal(t, "sensors/temp", sub.Filter)
	assert.Equal(t, byte(1), sub.QoS)
	sub.Message(fakeMessage{topic: "sensors/temp", payload: []byte("21.5"), qos: 1, retained: true})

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
	broker := &fakeBroker{}
	flow := nodetest.NewFullFlow()
	n := &Node{Broker: "b1", Topic: "t", QoS: 1}
	nodetest.Start(t, n, runtimeWith("b1", broker), flow)
	sub := broker.wait(t)

	msg := ackMessage{fakeMessage{topic: "t", qos: 1}, make(chan struct{})}
	sub.Message(msg) // returns although the flow is full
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
