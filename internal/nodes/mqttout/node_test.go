package mqttout

import (
	"context"
	"testing"

	"github.com/GrimbiXcode/Go-RED/internal/nodes/mqttbroker"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/nodetest"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// fakeBroker records the last message.
type fakeBroker struct {
	got *mqttbroker.Publication
	err error
	// wait makes Publish wait for the end of the context.
	wait bool
}

func (b *fakeBroker) Publish(ctx context.Context, p mqttbroker.Publication, sent func()) error {
	b.got = &p
	sent()
	if b.wait {
		<-ctx.Done()
		return ctx.Err()
	}
	return b.err
}
func (b *fakeBroker) Refused() error                           { return nil }
func (b *fakeBroker) Subscribe(mqttbroker.Subscription) func() { return func() {} }
func (b *fakeBroker) SetConfig(map[string]any) error           { return nil }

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

func publish(t *testing.T, n *Node, msg registry.Msg) (*mqttbroker.Publication, registry.Msg) {
	t.Helper()
	broker := &fakeBroker{}
	out, err := nodetest.Single(t, runtimeWithBroker(broker), n, msg)
	require.NoError(t, err)
	return broker.got, out
}

func TestNode_Receive(t *testing.T) {
	got, out := publish(t, &Node{Broker: "b1", Topic: "out/topic", QoS: 1, Retain: true}, registry.Msg{"payload": "hello", "topic": "ignored"})
	assert.Equal(t, "hello", out["payload"])
	assert.Equal(t, &mqttbroker.Publication{Topic: "out/topic", Payload: []byte("hello"), QoS: 1, Retain: true}, got)

	got, _ = publish(t, &Node{Broker: "b1"}, registry.Msg{"payload": "x", "topic": "from-msg"})
	assert.Equal(t, "from-msg", got.Topic)

	got, _ = publish(t, &Node{Broker: "b1", Topic: "t"}, registry.Msg{"payload": map[string]any{"a": 1.0}})
	assert.JSONEq(t, `{"a":1}`, string(got.Payload))
}

func TestNode_Receive_Properties(t *testing.T) {
	expiry := uint32(60)
	got, _ := publish(t, &Node{Broker: "b1", Topic: "t"}, registry.Msg{"payload": "x", "contentType": "text/plain", "responseTopic": "answers",
		"correlationData": []byte{1}, "messageExpiryInterval": 60.0, "userProperties": map[string]any{"b": []any{"1", "2"}, "a": 3.0}})
	assert.Equal(t, &mqttbroker.Properties{ContentType: "text/plain", ResponseTopic: "answers", CorrelationData: []byte{1}, Expiry: &expiry,
		User: []mqttbroker.UserProperty{{Name: "a", Value: "3"}, {Name: "b", Value: "1"}, {Name: "b", Value: "2"}}}, got.Properties)

	broker := &fakeBroker{}
	_, err := nodetest.Single(t, runtimeWithBroker(broker), &Node{Broker: "b1", Topic: "t"}, registry.Msg{"messageExpiryInterval": "soon"})
	assert.ErrorContains(t, err, "messageExpiryInterval")
	assert.Nil(t, broker.got)
}

func TestNode_Receive_Errors(t *testing.T) {
	for name, c := range map[string]struct {
		ctx context.Context
		n   *Node
	}{
		"no topic":        {runtimeWithBroker(&fakeBroker{}), &Node{Broker: "b1"}},
		"no runtime":      {context.Background(), &Node{Broker: "b1", Topic: "t"}},
		"unknown broker":  {runtimeWithBroker(nil), &Node{Broker: "wrong-id", Topic: "t"}},
		"not a broker":    {registry.WithRuntime(context.Background(), nodetest.Nodes(map[string]registry.Node{"b1": &Node{}})), &Node{Broker: "b1", Topic: "t"}},
		"nothing is sent": {runtimeWithBroker(&fakeBroker{err: mqttbroker.ErrNotConnected}), &Node{Broker: "b1", Topic: "t"}},
	} {
		msg, err := nodetest.Single(t, c.ctx, c.n, registry.Msg{"payload": "x"})
		assert.Error(t, err, name)
		assert.Nil(t, msg, name)
	}
}

func TestNode_Buffer(t *testing.T) {
	assert.ErrorContains(t, (&Node{}).SetConfig(map[string]any{"broker": "b1", "buffer": true}), "QoS 1 or 2")
	send := func(topic string, msg registry.Msg, broker *fakeBroker) error {
		n := &Node{}
		require.NoError(t, n.SetConfig(map[string]any{"broker": "b1", "topic": topic, "qos": 1.0, "buffer": true}))
		_, err := nodetest.Single(t, runtimeWithBroker(broker), n, msg)
		return err
	}
	broker := &fakeBroker{}
	require.NoError(t, send("t", registry.Msg{}, broker))
	assert.True(t, broker.got.AtOnce, "the buffer waits, not the node")
	for name, msg := range map[string]registry.Msg{
		"no topic": {}, "wildcard": {"topic": "a/#"}, "zero": {"topic": "a\x00"}, "payload": {"topic": "a", "payload": func() {}}, "property": {"topic": "a", "messageExpiryInterval": "soon"},
	} {
		err := send("", msg, &fakeBroker{})
		require.Error(t, err, name)
		assert.True(t, registry.IsPermanent(err), name)
	}
	for _, err := range []error{send("a/+", registry.Msg{}, &fakeBroker{}), send("t", registry.Msg{}, &fakeBroker{err: mqttbroker.ErrNotConnected})} {
		require.Error(t, err)
		assert.False(t, registry.IsPermanent(err), err)
	}
}

func TestNode_Receive_Trace(t *testing.T) {
	const trace, old = "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01", "00-4bf92f3577b34da6a3ce929d0e0e4736-1111111111111111-01"
	got, _ := publish(t, &Node{Broker: "b1", Topic: "t"}, registry.Msg{"payload": "x", registry.KeyTrace: trace, "userProperties": map[string]any{"a": "b", "traceparent": old}})
	assert.Equal(t, []mqttbroker.UserProperty{{Name: "a", Value: "b"}, {Name: "traceparent", Value: trace}}, got.Properties.User)
	got, _ = publish(t, &Node{Broker: "b1", Topic: "t"}, registry.Msg{"payload": "x", registry.KeyTrace: "nonsense"})
	assert.Nil(t, got.Properties)
}
