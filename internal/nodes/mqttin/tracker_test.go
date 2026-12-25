package mqttin

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/GrimbiXcode/Go-RED/internal/nodes/mqttbroker"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/nodetest"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// flow is what is behind the node: the test ends its messages.
type flow struct {
	broker *fakeBroker
	events *registry.EventBus
	mu     sync.Mutex
	msgs   []registry.Msg
	ends   []func(error)
	errs   []error
	lost   int
	refuse error
}

func (f *flow) start(t *testing.T, config map[string]any) (stop func()) {
	t.Helper()
	f.broker, f.events = &fakeBroker{}, registry.NewEventBus()
	rt := registry.NewNodeRuntime(registry.RuntimeOptions{FlowID: "f", NodeID: "in", Events: f.events,
		GetNode: func(string) (registry.Node, bool) { return f.broker, true },
		Lost:    func(n int) { f.lost += n },
		Error:   func(err error, _ registry.Msg) { f.mu.Lock(); f.errs = append(f.errs, err); f.mu.Unlock() },
		SendTracked: func(_ context.Context, _ int, msg registry.Msg, how registry.Handling, done func(error)) error {
			assert.Equal(t, registry.Unhandled, how, "catch nodes hear of a failure")
			f.mu.Lock()
			defer f.mu.Unlock()
			if f.refuse == nil {
				f.msgs, f.ends = append(f.msgs, msg), append(f.ends, done)
			}
			return f.refuse
		},
	})
	n := &Node{}
	config["broker"], config["topic"], config["qos"] = "b", "t", 1.0
	require.NoError(t, n.SetConfig(config))
	require.NoError(t, n.Open(rt))
	ctx, cancel := context.WithCancel(registry.WithRuntime(context.Background(), rt))
	done := make(chan struct{})
	go func() { defer close(done); assert.NoError(t, n.Start(ctx, &nodetest.Recorder{})) }()
	stop = sync.OnceFunc(func() { cancel(); <-done })
	t.Cleanup(stop)
	return stop
}

func (f *flow) deliver(t *testing.T) (registry.Msg, func(error), chan string) {
	t.Helper()
	f.mu.Lock()
	before := len(f.msgs)
	f.mu.Unlock()
	msg, end := message(mqttbroker.Publication{Topic: "t", Payload: []byte("x"), QoS: 1})
	f.broker.wait(t).Message(msg)
	require.Eventually(t, func() bool { f.mu.Lock(); defer f.mu.Unlock(); return len(f.msgs) > before }, time.Second, time.Millisecond)
	assert.Empty(t, end)
	return f.msgs[before], f.ends[before], end
}

func TestConfirm_NextNode(t *testing.T) {
	f := &flow{}
	stop := f.start(t, map[string]any{"confirm": "next"})
	_, done, end := f.deliver(t)
	done(nil)
	assert.Equal(t, "ack", soon(t, end))
	_, done, end = f.deliver(t)
	done(errors.New("broken"))
	assert.Equal(t, "ack", soon(t, end), "it would fail again")

	_, finished, ended := f.deliver(t)
	_, interrupted, back := f.deliver(t)
	go stop()
	require.Eventually(t, func() bool { f.broker.mu.Lock(); defer f.broker.mu.Unlock(); return f.broker.ended }, time.Second, time.Millisecond)
	time.Sleep(20 * time.Millisecond)
	finished(nil)
	interrupted(errors.New("stopped"))
	assert.Equal(t, "ack", soon(t, ended))
	assert.Equal(t, "back", soon(t, back))
}

func TestConfirm_ChosenNode(t *testing.T) {
	f := &flow{}
	stop := f.start(t, map[string]any{"confirm": "nodes", "nodes": []any{"db"}, "timeoutMs": 1000.0})
	msg, done, end := f.deliver(t)
	done(nil)
	f.events.PublishComplete(registry.NodeCompleteEvent{NodeID: "between", Msg: msg})
	f.events.PublishComplete(registry.NodeCompleteEvent{NodeID: "db", Msg: registry.Msg{keyToken: "other/1"}})
	assert.Empty(t, end)
	f.events.PublishComplete(registry.NodeCompleteEvent{NodeID: "db", Msg: msg})
	assert.Equal(t, "ack", soon(t, end))

	msg, _, end = f.deliver(t)
	f.events.PublishFailure(registry.NodeErrorEvent{NodeID: "between", Msg: msg, Err: errors.New("broken")})
	assert.Equal(t, "ack", soon(t, end))
	assert.Empty(t, f.errs)

	_, _, end = f.deliver(t)
	assert.Equal(t, "ack", soon(t, end), "in the end")
	require.Eventually(t, func() bool { f.mu.Lock(); defer f.mu.Unlock(); return len(f.errs) == 1 }, time.Second, time.Millisecond)
	assert.ErrorContains(t, f.errs[0], "within 1s")

	_, _, end = f.deliver(t)
	stop()
	assert.Equal(t, "back", soon(t, end), "nobody was through with it")
	assert.Zero(t, f.lost)
}

func TestConfirm_NobodyToWaitFor(t *testing.T) {
	for want, refuse := range map[int]error{0: registry.ErrNotWired, 1: registry.ErrFlowFull} {
		f := &flow{refuse: refuse}
		stop := f.start(t, map[string]any{"confirm": "next"})
		msg, end := message(mqttbroker.Publication{Topic: "t", QoS: 1})
		f.broker.wait(t).Message(msg)
		assert.Equal(t, "ack", soon(t, end))
		stop()
		assert.Equal(t, want, f.lost)
	}
}

func TestConfirm_Config(t *testing.T) {
	for _, c := range []map[string]any{{"confirm": "later"}, {"confirm": "nodes"}, {"confirm": "nodes", "nodes": []any{"a"}, "timeoutMs": 1.0}} {
		c["broker"], c["topic"] = "b", "t"
		assert.Error(t, (&Node{}).SetConfig(c))
	}
}

func TestDecode_Properties(t *testing.T) {
	expiry := uint32(5)
	msg, _ := message(mqttbroker.Publication{Topic: "t", Payload: []byte("x"), Properties: &mqttbroker.Properties{ContentType: "c", ResponseTopic: "r",
		CorrelationData: []byte{1}, Expiry: &expiry, User: []mqttbroker.UserProperty{{Name: "a", Value: "b"}}}})
	got, err := (&Node{Datatype: "auto"}).decode(msg)
	require.NoError(t, err)
	assert.Equal(t, registry.Msg{"topic": "t", "qos": 0.0, "retain": false, "payload": "x", "contentType": "c", "responseTopic": "r",
		"correlationData": []byte{1}, "messageExpiryInterval": 5.0, "userProperties": map[string]any{"a": "b"}}, got)
}
