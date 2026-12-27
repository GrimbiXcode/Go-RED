package mqttin

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/GrimbiXcode/Go-RED/internal/nodes/mqttbroker"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/nodetest"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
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

func (b *fakeBroker) Refused() error                                                { return nil }
func (b *fakeBroker) Publish(context.Context, mqttbroker.Publication, func()) error { return nil }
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

// message is one from the broker, with what became of it: "ack" or "back".
func message(p mqttbroker.Publication) (*mqttbroker.Message, chan string) {
	end := make(chan string, 1)
	return mqttbroker.NewMessage(p, func(taken bool) bool {
		if taken {
			end <- "ack"
		} else {
			end <- "back"
		}
		return !taken
	}), end
}

func soon(t *testing.T, end chan string) string {
	t.Helper()
	select {
	case got := <-end:
		return got
	case <-time.After(5 * time.Second):
		t.Fatal("nothing became of the message")
		return ""
	}
}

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
	msg, _ := message(mqttbroker.Publication{Topic: "sensors/temp", Payload: []byte("21.5"), QoS: 1, Retain: true})
	sub.Message(msg)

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

// The broker sends no more than a few unacknowledged messages, so
// acknowledging late is what slows it down.
func TestNode_AcknowledgesOnceTheFlowTookTheMessage(t *testing.T) {
	broker := &fakeBroker{}
	flow := nodetest.NewFullFlow()
	n := &Node{Broker: "b1", Topic: "t", QoS: 1}
	nodetest.Start(t, n, runtimeWith("b1", broker), flow)
	sub := broker.wait(t)

	msg, end := message(mqttbroker.Publication{Topic: "t", QoS: 1})
	sub.Message(msg) // returns although the flow is full
	select {
	case <-end:
		t.Fatal("acknowledged before the flow took it")
	case <-time.After(30 * time.Millisecond):
	}
	flow.Open()
	assert.Equal(t, "ack", soon(t, end))
	assert.Equal(t, 1, flow.Len())
}

func TestNode_PayloadTypes(t *testing.T) {
	receive := func(datatype string, payload []byte) (*nodetest.Recorder, []error) {
		broker := &fakeBroker{}
		rec := &nodetest.Recorder{}
		var failed []error
		n := &Node{Broker: "b1", Topic: "t", Datatype: datatype}
		rt := registry.NewNodeRuntime(registry.RuntimeOptions{
			FlowID: "f1", NodeID: "in",
			GetNode: func(string) (registry.Node, bool) { return broker, true },
			Error:   func(err error, _ registry.Msg) { failed = append(failed, err) },
		})
		nodetest.Start(t, n, rt, rec)
		msg, end := message(mqttbroker.Publication{Topic: "t", Payload: payload, QoS: 1})
		broker.wait(t).Message(msg)
		assert.Equal(t, "ack", soon(t, end))
		return rec, failed
	}
	for _, c := range []struct {
		datatype string
		payload  []byte
		want     any
	}{
		{"", []byte("on"), "on"},
		{"", []byte{0x08, 0xff}, []byte{0x08, 0xff}},
		{"json", []byte(`{"v":1}`), map[string]any{"v": 1.0}},
		{"buffer", []byte("on"), []byte("on")},
	} {
		rec, failed := receive(c.datatype, c.payload)
		assert.Empty(t, failed)
		assert.Equal(t, c.want, rec.WaitFor(t, 1, time.Second)[0].Msg["payload"])
	}

	// What cannot be read is an error, not sent again by the broker.
	rec, failed := receive("json", []byte("on"))
	require.Len(t, failed, 1)
	assert.ErrorContains(t, failed[0], "not JSON")
	assert.Zero(t, rec.Len())

	assert.Error(t, (&Node{}).SetConfig(map[string]any{"broker": "b", "topic": "t", "datatype": "xml"}))
}

func TestNode_Trace(t *testing.T) {
	const trace = "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01"
	for value, want := range map[string]any{trace: registry.RemoteTrace(trace), "nonsense": nil} {
		m := mqttbroker.NewMessage(mqttbroker.Publication{Topic: "t", Properties: &mqttbroker.Properties{User: []mqttbroker.UserProperty{{Name: "traceparent", Value: value}}}}, nil)
		msg, err := (&Node{}).decode(m)
		require.NoError(t, err)
		assert.Equal(t, want, msg[registry.KeyTrace])
	}
}
