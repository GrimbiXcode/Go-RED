package remotelink_test

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/GrimbiXcode/Go-RED/internal/instance"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/mqttbroker"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/nodetest"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/remotelink"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/remotelinkcall"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/remotelinkin"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/remotelinkout"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

// broker is an MQTT broker in memory.
type broker struct {
	mu   sync.Mutex
	subs map[int]mqttbroker.Subscription
	next int
	sent []mqttbroker.Publication
	ends []string // what became of the messages: "ack" or "back"
	fail error
}

func (b *broker) SetConfig(map[string]any) error { return nil }
func (b *broker) Refused() error                 { return nil }

func (b *broker) Publish(_ context.Context, p mqttbroker.Publication, sent func()) error {
	b.mu.Lock()
	if b.fail != nil {
		defer b.mu.Unlock()
		return b.fail
	}
	b.sent = append(b.sent, p)
	var to []mqttbroker.Subscription
	for _, s := range b.subs {
		if s.Filter == p.Topic {
			to = append(to, s)
		}
	}
	b.mu.Unlock()
	if sent != nil {
		sent()
	}
	for _, s := range to {
		s.Message(mqttbroker.NewMessage(p, func(taken bool) bool {
			b.mu.Lock()
			defer b.mu.Unlock()
			if taken {
				b.ends = append(b.ends, "ack")
			} else {
				b.ends = append(b.ends, "back")
			}
			return !taken
		}))
	}
	return nil
}

func (b *broker) Subscribe(s mqttbroker.Subscription) func() {
	b.mu.Lock()
	b.next++
	id := b.next
	if b.subs == nil {
		b.subs = map[int]mqttbroker.Subscription{}
	}
	b.subs[id] = s
	b.mu.Unlock()
	s.Connected(true)
	return func() { b.mu.Lock(); delete(b.subs, id); b.mu.Unlock() }
}

func (b *broker) filters() []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	var list []string
	for _, s := range b.subs {
		list = append(list, s.Filter)
	}
	return list
}

func (b *broker) last() mqttbroker.Publication {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.sent[len(b.sent)-1]
}

func (b *broker) ended() []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([]string(nil), b.ends...)
}

type watch struct {
	mu       sync.Mutex
	errs     []registry.NodeErrorEvent
	warnings []string
}

func (w *watch) errors() []registry.NodeErrorEvent {
	w.mu.Lock()
	defer w.mu.Unlock()
	return append([]registry.NodeErrorEvent(nil), w.errs...)
}

func be(t *testing.T, id, name string) {
	t.Helper()
	before := instance.Current()
	t.Cleanup(func() { instance.Set(before) })
	instance.Set(instance.Identity{ID: id, Name: name})
}

func runtime(b *broker, id string) (*registry.NodeRuntime, *watch) {
	w := &watch{}
	events := registry.NewEventBus()
	rt := registry.NewNodeRuntime(registry.RuntimeOptions{
		FlowID: "f1", NodeID: id, Events: events,
		GetNode: func(id string) (registry.Node, bool) { return b, id == "b" },
		Debug: func(d registry.DebugOutput) {
			w.mu.Lock()
			w.warnings = append(w.warnings, d.Payload.(string))
			w.mu.Unlock()
		},
	})
	events.OnError(func(e registry.NodeErrorEvent) { w.mu.Lock(); w.errs = append(w.errs, e); w.mu.Unlock() })
	return rt, w
}

// receive starts a "remote link in" node.
func receive(t *testing.T, b *broker, config map[string]any) (*nodetest.Recorder, *watch) {
	t.Helper()
	n := &remotelinkin.Node{}
	config["broker"] = "b"
	require.NoError(t, n.SetConfig(config))
	rt, w := runtime(b, "in")
	require.NoError(t, n.Open(rt))
	rec := &nodetest.Recorder{}
	before := len(b.filters())
	t.Cleanup(nodetest.Start(t, n, rt, rec))
	require.Eventually(t, func() bool { return len(b.filters()) > before+1 }, time.Second, time.Millisecond)
	return rec, w
}

func outNode(t *testing.T, config map[string]any) *remotelinkout.Node {
	t.Helper()
	n := &remotelinkout.Node{}
	config["broker"] = "b"
	require.NoError(t, n.SetConfig(config))
	return n
}

func send(ctx context.Context, b *broker, n *remotelinkout.Node, msg registry.Msg) (*watch, error) {
	rt, w := runtime(b, "out")
	return w, n.Receive(registry.WithRuntime(ctx, rt), msg, nil)
}

func to(server string) map[string]any { return map[string]any{"type": "str", "value": server} }

func TestLink_BringsTheMessageAsItWas(t *testing.T) {
	b := &broker{}
	be(t, "id-b", "Line 2/west")
	rec, _ := receive(t, b, map[string]any{"link": "orders"})
	assert.ElementsMatch(t, []string{"gored/link/all/orders", "gored/link/to/id-b/orders", "gored/link/to/Line 2%2Fwest/orders"}, b.filters())

	be(t, "id-a", "Center")
	at := time.Date(2026, 1, 2, 3, 4, 5, 6, time.UTC)
	msg := registry.Msg{"payload": map[string]any{"raw": []byte{0, 255}, "at": at}, "topic": "x", "_msgid": "m1", "_session": "s", "remote": "old",
		"req": map[string]any{"headers": map[string]any{"authorization": "secret"}}, "res": func() {}, "queue": map[string]any{"at": 1.0}, "odd": make(chan int)}
	for i, server := range []string{"Line 2/west", "id-b"} {
		w, err := send(t.Context(), b, outNode(t, map[string]any{"link": "orders", "server": to(server)}), msg)
		require.NoError(t, err)
		assert.Equal(t, []string{"remote link out: msg.odd cannot be sent to another server"}, w.warnings)
		got := rec.WaitFor(t, i+1, time.Second)[i].Msg
		info := got["remote"].(map[string]any)
		assert.InDelta(t, float64(time.Now().UnixMilli()), info["at"], 5000)
		delete(info, "at")
		assert.Equal(t, registry.Msg{"payload": map[string]any{"raw": []byte{0, 255}, "at": at}, "topic": "x", "_msgid": "m1",
			"remote": map[string]any{"id": "id-a", "name": "Center", "link": "orders"}}, got)
	}
	assert.NotContains(t, string(b.last().Payload), "secret")
	assert.Equal(t, byte(1), b.last().QoS)

	_, err := send(t.Context(), b, outNode(t, map[string]any{"link": "orders", "server": to("other")}), registry.Msg{})
	require.NoError(t, err)
	_, err = send(t.Context(), b, outNode(t, map[string]any{"link": "orders", "mode": "all"}), registry.Msg{"payload": "all"})
	require.NoError(t, err)
	assert.Equal(t, "all", rec.WaitFor(t, 3, time.Second)[2].Msg["payload"])
}

// The server can come from the message: also as msg.remote of one that came.
func TestLink_ServerFromTheMessage(t *testing.T) {
	b := &broker{}
	n := outNode(t, map[string]any{"link": "l", "server": map[string]any{"type": "msg", "value": "remote"}})
	_, err := send(t.Context(), b, n, registry.Msg{"remote": map[string]any{"id": "id-9"}})
	require.NoError(t, err)
	assert.Equal(t, "gored/link/to/id-9/l", b.last().Topic)
	_, err = send(t.Context(), b, n, registry.Msg{})
	assert.ErrorContains(t, err, "name or ID")
	assert.True(t, registry.IsPermanent(err))

	b.fail = errors.New("away")
	_, err = send(t.Context(), b, n, registry.Msg{"remote": "x"})
	assert.ErrorIs(t, err, b.fail)
	assert.False(t, registry.IsPermanent(err))
}

// envelope is a message as another server sends it.
func envelope(change func(map[string]any)) []byte {
	e := map[string]any{"v": 1, "id": "e1", "from": map[string]any{"id": "id-a", "name": "A"}, "run": "other", "at": time.Now().UnixMilli(), "msg": map[string]any{"payload": 1}}
	if change != nil {
		change(e)
	}
	data, _ := json.Marshal(e)
	return data
}

func TestLink_LeavesOutItsOwnServerAndTellsOfATwin(t *testing.T) {
	b := &broker{}
	be(t, "id-a", "A")
	rec, w := receive(t, b, map[string]any{"link": "l"})
	publish := func(topic string, data []byte) {
		require.NoError(t, b.Publish(t.Context(), mqttbroker.Publication{Topic: topic, Payload: data, QoS: 1}, nil))
	}
	_, err := send(t.Context(), b, outNode(t, map[string]any{"link": "l", "mode": "all"}), registry.Msg{})
	require.NoError(t, err)
	publish("gored/link/all/l", envelope(func(e map[string]any) { e["at"] = 1 })) // of before a restart
	assert.Equal(t, []string{"ack", "ack"}, b.ended())

	// Another server that runs with the ID of this one, for example from a
	// copy of its data directory.
	time.Sleep(2 * time.Millisecond)
	publish("gored/link/all/l", envelope(nil))
	publish("gored/link/all/l", envelope(func(e map[string]any) { e["id"] = "e2" }))
	rec.WaitFor(t, 2, time.Second)
	require.Len(t, w.warnings, 1)
	assert.Contains(t, w.warnings[0], "instance.json")

	// To itself by name is what the user asked for.
	_, err = send(t.Context(), b, outNode(t, map[string]any{"link": "l", "server": to("A")}), registry.Msg{})
	require.NoError(t, err)
	rec.WaitFor(t, 3, time.Second)
}

func TestLink_RefusesWhatIsNoMessageOfALink(t *testing.T) {
	b := &broker{}
	be(t, "id-b", "B")
	rec, w := receive(t, b, map[string]any{"link": "l"})
	late := func(e map[string]any) {
		e["at"] = time.Now().Add(-time.Minute).UnixMilli()
		e["call"] = map[string]any{"flow": "f", "node": "n", "timeoutMs": 30000}
	}
	for _, c := range []struct {
		data []byte
		want string
	}{
		{[]byte("21.5"), "not a message of a remote link"},
		{[]byte(`{"payload":1}`), "not a message of a remote link"},
		{envelope(func(e map[string]any) { e["v"] = 2 }), "newer version"},
		{envelope(func(e map[string]any) { delete(e, "id") }), "where it is from"},
		{envelope(func(e map[string]any) { e["msg"] = map[string]any{"a": map[string]any{"$bytes": "%"}} }), "damaged"},
		{envelope(func(e map[string]any) { e["msg"] = nil }), ""},
		{envelope(func(e map[string]any) { e["id"] = "late"; late(e) }), "the call from A is 1m0s old, but it only waits 30s"},
	} {
		before := len(w.errors())
		require.NoError(t, b.Publish(t.Context(), mqttbroker.Publication{Topic: "gored/link/to/B/l", Payload: c.data, QoS: 1}, nil))
		if c.want == "" {
			rec.WaitFor(t, 1, time.Second)
			continue
		}
		errs := w.errors()
		require.Len(t, errs, before+1, c.want)
		assert.ErrorContains(t, errs[before].Err, c.want)
	}
	assert.Len(t, b.ended(), 7, "all are acknowledged: the broker would send them again and again")
	assert.Equal(t, 1, rec.Len())
}

// What only means something on one server cannot be planted by another one.
func TestLink_TakesNoInternalProperties(t *testing.T) {
	b := &broker{}
	be(t, "id-b", "B")
	rec, _ := receive(t, b, map[string]any{"link": "l"})
	data := envelope(func(e map[string]any) {
		e["msg"] = map[string]any{"_linkSource": []any{1}, "_session": "x", "_remoteCall": map[string]any{"server": "x"}, "req": 1, "res": 1, "payload": "p"}
	})
	require.NoError(t, b.Publish(t.Context(), mqttbroker.Publication{Topic: "gored/link/to/B/l", Payload: data}, nil))
	got := rec.WaitFor(t, 1, time.Second)[0].Msg
	delete(got, "remote")
	assert.Equal(t, registry.Msg{"payload": "p"}, got)
}

// A buffer that did not hear of the confirmation sends a message again.
func TestLink_PassesARepeatedMessageOnOnce(t *testing.T) {
	b := &broker{}
	be(t, "id-b", "B")
	rec, _ := receive(t, b, map[string]any{"link": "l"})
	n := outNode(t, map[string]any{"link": "l", "server": to("B")})
	at := time.Now().Add(-time.Hour)
	for _, id := range []int64{1, 1, 2, 1} {
		ctx := registry.WithExecution(t.Context(), registry.Execution{Entry: &registry.Entry{ID: id, At: at}})
		_, err := send(ctx, b, n, registry.Msg{"payload": id})
		require.NoError(t, err)
	}
	require.Eventually(t, func() bool { return len(b.ended()) == 4 }, time.Second, time.Millisecond)
	got := rec.All()
	require.Len(t, got, 2)
	assert.Equal(t, 2.0, got[1].Msg["payload"])
	assert.Equal(t, float64(at.UnixMilli()), got[0].Msg["remote"].(map[string]any)["at"])
}

// call starts a "remote link call" node and returns a function that calls.
func call(t *testing.T, b *broker, config map[string]any) (run func(context.Context, registry.Msg) (registry.Msg, error), node *remotelinkcall.Node) {
	t.Helper()
	n := &remotelinkcall.Node{}
	config["broker"], config["link"] = "b", "l"
	require.NoError(t, n.SetConfig(config))
	rt, _ := runtime(b, "sub/call")
	require.NoError(t, n.Open(rt))
	t.Cleanup(nodetest.Start(t, n, rt, nil))
	return func(ctx context.Context, msg registry.Msg) (registry.Msg, error) {
		rec := &nodetest.Recorder{}
		err := n.Receive(registry.WithRuntime(ctx, rt), msg, rec)
		return rec.Last(), err
	}, n
}

func TestCall_ReturnsTheAnswer(t *testing.T) {
	b := &broker{}
	be(t, "id-b", "B")
	rec, _ := receive(t, b, map[string]any{"link": "l"})
	back := outNode(t, map[string]any{"mode": "return"})
	go func() {
		for i := range 2 {
			msg := rec.WaitFor(t, i+1, 5*time.Second)[i].Msg
			msg["payload"] = msg["payload"].(float64) * 2
			msg["queue"] = "theirs"
			_, _ = send(context.Background(), b, back, msg)
			_, _ = send(context.Background(), b, back, msg) // nobody waits for a second one
		}
	}()

	be(t, "id-a", "A")
	run, _ := call(t, b, map[string]any{"server": to("B")})
	res := &struct{}{}
	for _, n := range []float64{4, 5} {
		got, err := run(t.Context(), registry.Msg{"payload": n, "res": res, "req": "r", "_mqtt": "t", "gone": 1, "odd": res})
		require.NoError(t, err)
		assert.Equal(t, n*2, got["payload"])
		assert.Same(t, res, got["res"], "the connection of an http in node")
		assert.Same(t, res, got["odd"])
		assert.Equal(t, "r", got["req"])
		assert.Equal(t, "t", got["_mqtt"])
		assert.Equal(t, "theirs", got["queue"])
		assert.NotContains(t, got, "_remoteCall")
		assert.Equal(t, "l", got["remote"].(map[string]any)["link"])
	}
}

func TestCall_WithoutAnAnswerFails(t *testing.T) {
	b := &broker{}
	run, n := call(t, b, map[string]any{"server": to("B"), "timeout": 1.0})
	assert.Equal(t, 2*time.Second, n.ReceiveTimeout())
	_, err := run(t.Context(), registry.Msg{})
	assert.ErrorIs(t, err, remotelinkcall.ErrTimeout)
	assert.ErrorContains(t, err, `no answer from "B" within 1s`)
	p := b.last()
	require.NotNil(t, p.Properties)
	assert.Equal(t, uint32(1), *p.Properties.Expiry)

	b.fail = context.DeadlineExceeded // the wait for a connection
	_, err = run(t.Context(), registry.Msg{})
	assert.ErrorIs(t, err, mqttbroker.ErrNotConnected)

	for _, s := range b.subs {
		s.Failed(errors.New("not allowed"))
	}
	_, err = run(t.Context(), registry.Msg{})
	assert.ErrorContains(t, err, "cannot receive answers: not allowed")
}

func TestReturn_WithoutACallWarns(t *testing.T) {
	b := &broker{}
	w, err := send(t.Context(), b, outNode(t, map[string]any{"mode": "return"}), registry.Msg{"_remoteCall": "?"})
	require.NoError(t, err)
	assert.Len(t, w.warnings, 1)
	assert.Empty(t, b.sent)
}

func TestSettings(t *testing.T) {
	in := func(c map[string]any) error { return (&remotelinkin.Node{}).SetConfig(c) }
	out := func(c map[string]any) error { return (&remotelinkout.Node{}).SetConfig(c) }
	calls := func(c map[string]any) error { return (&remotelinkcall.Node{}).SetConfig(c) }
	for name, c := range map[string]struct {
		set    func(map[string]any) error
		config map[string]any
		want   string
	}{
		"no broker":     {in, map[string]any{"link": "l"}, "broker"},
		"no link":       {in, map[string]any{"broker": "b", "link": " "}, "name of the link"},
		"long link":     {in, map[string]any{"broker": "b", "link": strings.Repeat("x", 201)}, "200"},
		"wildcard":      {in, map[string]any{"broker": "b", "link": "l", "prefix": "a/#"}, "topics"},
		"$":             {in, map[string]any{"broker": "b", "link": "l", "prefix": "$SYS"}, "topics"},
		"qos":           {in, map[string]any{"broker": "b", "link": "l", "qos": 3.0}, "qos"},
		"confirm":       {in, map[string]any{"broker": "b", "link": "l", "confirm": "nodes"}, "choose the node"},
		"no server":     {out, map[string]any{"broker": "b", "link": "l"}, "name or ID"},
		"mode":          {out, map[string]any{"broker": "b", "link": "l", "mode": "x"}, "mode"},
		"no link out":   {out, map[string]any{"broker": "b", "mode": "all"}, "name of the link"},
		"buffer":        {out, map[string]any{"broker": "b", "link": "l", "mode": "all", "qos": 0.0, "buffer": true}, "buffer needs QoS"},
		"call server":   {calls, map[string]any{"broker": "b", "link": "l"}, "name or ID"},
		"call timeout":  {calls, map[string]any{"broker": "b", "link": "l", "server": to("s"), "timeout": 0.0}, "timeout"},
		"call timeout2": {calls, map[string]any{"broker": "b", "link": "l", "server": to("s"), "timeout": math.NaN()}, "timeout"},
	} {
		assert.ErrorContains(t, c.set(c.config), c.want, name)
	}
	assert.NoError(t, in(map[string]any{"broker": "b", "link": "l", "prefix": " /plant/ "}))
	s := remotelink.Topics{Prefix: "plant"}
	assert.Equal(t, "plant/answer/a%25%2B%23/f/n%2Fm", s.Answer("a%+#", "f", "n/m"))
}

func TestLink_Trace(t *testing.T) {
	const trace = "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01"
	b := &broker{}
	be(t, "id-b", "Line 2")
	rec, _ := receive(t, b, map[string]any{"link": "orders"})
	be(t, "id-a", "Center")
	_, err := send(t.Context(), b, outNode(t, map[string]any{"link": "orders", "server": to("id-b")}), registry.Msg{"payload": 1.0, registry.KeyTrace: trace})
	require.NoError(t, err)
	assert.Equal(t, registry.RemoteTrace(trace), rec.WaitFor(t, 1, time.Second)[0].Msg[registry.KeyTrace])

	answer := registry.Msg{registry.KeyTrace: "of the other server"}
	remotelink.Restore(answer, registry.Msg{registry.KeyTrace: trace}, nil)
	assert.Equal(t, trace, answer[registry.KeyTrace])
	remotelink.Restore(answer, registry.Msg{}, nil)
	assert.NotContains(t, answer, registry.KeyTrace)
}
