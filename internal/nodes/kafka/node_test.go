package kafka

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/twmb/franz-go/pkg/kerr"
	"github.com/twmb/franz-go/pkg/kfake"
	"github.com/twmb/franz-go/pkg/kgo"
	"github.com/twmb/franz-go/pkg/kmsg"

	"github.com/GrimbiXcode/Go-RED/internal/hostguard"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/base"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/nodetest"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/tlsconfig"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
	"github.com/GrimbiXcode/Go-RED/internal/typedvalue"
)

func fake(t *testing.T, options ...kfake.Opt) *kfake.Cluster {
	t.Helper()
	c, err := kfake.NewCluster(append([]kfake.Opt{kfake.NumBrokers(1), kfake.SeedTopics(1, "one"), kfake.SeedTopics(4, "four")}, options...)...)
	require.NoError(t, err)
	t.Cleanup(c.Close)
	return c
}

func list(texts ...string) []any {
	l := []any{}
	for _, s := range texts {
		l = append(l, s)
	}
	return l
}

func cluster(t *testing.T, brokers []string, change map[string]any) *Cluster {
	t.Helper()
	config := map[string]any{"brokers": list(brokers...), "timeoutMs": 2000.0}
	for k, v := range change {
		config[k] = v
	}
	n := &Cluster{}
	require.NoError(t, n.SetConfig(config))
	require.NoError(t, n.Open(nil))
	t.Cleanup(func() { _ = n.Close() })
	return n
}

func nodes(c *Cluster) func(string) (registry.Node, bool) {
	return func(id string) (registry.Node, bool) { return c, id == "c" }
}

func write(t *testing.T, c *Cluster, config map[string]any, msg registry.Msg) (registry.Msg, error) {
	t.Helper()
	n := &Out{}
	config["cluster"] = "c"
	require.NoError(t, n.SetConfig(config))
	return nodetest.Single(t, nodetest.Context(nodetest.Runtime(&nodetest.Recorder{}, registry.RuntimeOptions{GetNode: nodes(c)})), n, msg)
}

func soon(t *testing.T, ok func() bool, what string) {
	t.Helper()
	require.Eventually(t, ok, 15*time.Second, 10*time.Millisecond, what)
}

// flow is a "kafka in" with what is behind it.
type flow struct {
	cluster *Cluster
	handle  func(registry.Msg) error // in a goroutine of its own; nil: done at once
	events  *registry.EventBus

	mu     sync.Mutex
	got    []registry.Msg
	errs   []error
	status string
}

func (f *flow) run(t *testing.T, config map[string]any) (stop func()) {
	t.Helper()
	config["cluster"] = "c"
	if config["group"] == nil {
		config["group"] = "g"
	}
	f.events = registry.NewEventBus()
	f.events.OnStatus(func(e registry.NodeStatusEvent) { f.mu.Lock(); f.status = e.Status.Text; f.mu.Unlock() })
	rt := registry.NewNodeRuntime(registry.RuntimeOptions{FlowID: "f", NodeID: "in", Events: f.events, GetNode: nodes(f.cluster),
		Error: func(err error, _ registry.Msg) { f.mu.Lock(); f.errs = append(f.errs, err); f.mu.Unlock() },
		SendTracked: func(ctx context.Context, _ int, msg registry.Msg, tr registry.Tracking) error {
			f.mu.Lock()
			f.got = append(f.got, msg)
			f.mu.Unlock()
			if f.handle == nil {
				tr.Done(nil)
				return nil
			}
			go func() { tr.Done(f.handle(msg)) }()
			return nil
		},
	})
	n := &In{}
	require.NoError(t, n.SetConfig(config))
	require.NoError(t, n.Open(rt))
	ctx, cancel := context.WithCancel(registry.WithRuntime(context.Background(), rt))
	done := make(chan struct{})
	go func() { defer close(done); assert.NoError(t, n.Start(ctx, &nodetest.Recorder{})) }()
	stop = sync.OnceFunc(func() { cancel(); <-done })
	t.Cleanup(stop)
	return stop
}

func (f *flow) payloads() (all []string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, m := range f.got {
		all = append(all, fmt.Sprint(m["payload"]))
	}
	return all
}

func (f *flow) problems() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return errors.Join(f.errs...).Error()
}

func (f *flow) shows() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.status
}

func TestThereAndBack(t *testing.T) {
	c := cluster(t, fake(t).ListenAddrs(), nil)
	sent := []registry.Msg{
		{"payload": "ä", "key": "m1", "headers": map[string]any{"a": "x", "b": []any{"1", []byte{0xff}}, "c": nil}},
		{"payload": map[string]any{"n": 1000000.0}, "key": 7.0},
		{"payload": 1000000.0},
		{"payload": nil, "key": "m1"},
		{"payload": "", "key": ""},
		{"payload": []byte{0xff, 0}},
	}
	for _, msg := range sent {
		out, err := write(t, c, map[string]any{"topic": "one"}, msg)
		require.NoError(t, err)
		assert.Equal(t, msg, out)
	}
	f := &flow{cluster: c}
	f.run(t, map[string]any{"topics": list("one"), "start": startAll})
	soon(t, func() bool { return len(f.payloads()) == len(sent) }, "all")
	for i, want := range []registry.Msg{
		{"payload": "ä", "key": "m1", "headers": map[string]any{"a": "x", "b": []any{"1", []byte{0xff}}, "c": nil}},
		{"payload": `{"n":1000000}`, "key": "7"},
		{"payload": "1000000"},
		{"payload": nil, "key": "m1"},
		{"payload": "", "key": ""},
		{"payload": []byte{0xff, 0}},
	} {
		got := f.got[i]
		assert.InDelta(t, time.Now().UnixMilli(), got["timestamp"], 60000)
		delete(got, "timestamp")
		want["topic"], want["partition"], want["offset"] = "one", 0.0, float64(i)
		assert.Equal(t, want, got)
	}
	soon(t, func() bool { return f.shows() == "connected, 1 partition" }, "status")
	assert.Empty(t, f.errs)
}

func TestOut_Errors(t *testing.T) {
	c := cluster(t, fake(t).ListenAddrs(), nil)
	for name, tc := range map[string]struct {
		msg       registry.Msg
		permanent bool
		text      string
	}{
		"no topic":    {registry.Msg{"payload": ""}, true, "msg.topic is empty"},
		"wrong topic": {registry.Msg{"payload": "", "topic": "a/b"}, true, `"a/b"`},
		"no payload":  {registry.Msg{"topic": "one"}, true, "no msg.payload"},
		"headers":     {registry.Msg{"payload": "", "topic": "one", "headers": "x"}, true, "msg.headers"},
		"too large":   {registry.Msg{"payload": strings.Repeat("x", 3<<20), "topic": "one"}, true, "MESSAGE_TOO_LARGE"},
		"missing":     {registry.Msg{"payload": "", "topic": "nothing"}, false, `the topic "nothing" does not exist`},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := write(t, c, map[string]any{}, tc.msg)
			require.Error(t, err)
			assert.Equal(t, tc.permanent, registry.IsPermanent(err))
			assert.ErrorContains(t, err, tc.text)
		})
	}
	_, err := write(t, c, map[string]any{"key": map[string]any{"type": "msg", "path": "machine"}}, registry.Msg{"payload": "x", "machine": "m", "topic": "four"})
	assert.NoError(t, err)
}

func TestOut_CreatesTopics(t *testing.T) {
	c := cluster(t, fake(t, kfake.AllowAutoTopicCreation()).ListenAddrs(), map[string]any{"createTopics": true})
	_, err := write(t, c, map[string]any{}, registry.Msg{"payload": "x", "topic": "new"})
	assert.NoError(t, err)
}

func TestOut_NoBroker(t *testing.T) {
	c := cluster(t, []string{"127.0.0.1:1"}, nil)
	_, err := write(t, c, map[string]any{}, registry.Msg{"payload": "x", "topic": "one"})
	assert.ErrorContains(t, err, "connection refused")
	assert.False(t, registry.IsPermanent(err))

	before, err := hostguard.SetPolicy(hostguard.Policy{Network: []string{"10.0.0.1"}})
	require.NoError(t, err)
	t.Cleanup(func() { _, _ = hostguard.SetPolicy(before) })
	_, err = write(t, cluster(t, fake(t).ListenAddrs(), nil), map[string]any{}, registry.Msg{"payload": "x", "topic": "one"})
	assert.ErrorIs(t, err, hostguard.ErrTargetNotReleased)
}

func TestLoginAndTLS(t *testing.T) {
	ca := nodetest.NewAuthority(t, time.Time{})
	server := ca.Issue(t, "broker", time.Time{})
	k := fake(t, kfake.EnableSASL(), kfake.Superuser("SCRAM-SHA-512", "u", "p"), kfake.Superuser("SCRAM-SHA-256", "u", "p"), kfake.Superuser("PLAIN", "u", "p"),
		kfake.TLS(&tls.Config{Certificates: []tls.Certificate{server.Pair}}))
	secure := &tlsconfig.Node{}
	require.NoError(t, secure.SetConfig(map[string]any{"certType": "pem", "ca": ca.PEM, "verifyServerCert": true}))
	rt := registry.NewNodeRuntime(registry.RuntimeOptions{GetNode: func(string) (registry.Node, bool) { return secure, true }})
	for _, login := range []string{loginPlain, loginSHA256, loginSHA512} {
		for _, password := range []string{"p", "wrong"} {
			c := cluster(t, k.ListenAddrs(), map[string]any{"login": login, "user": "u", "password": password, "tls": "t"})
			c.rt = rt
			_, err := write(t, c, map[string]any{}, registry.Msg{"payload": "x", "topic": "one"})
			if password == "p" {
				assert.NoError(t, err, login)
				continue
			}
			assert.ErrorContains(t, err, "SASL_AUTHENTICATION_FAILED", login)
			f := &flow{cluster: c}
			stop := f.run(t, map[string]any{"topics": list("one")})
			soon(t, func() bool { return f.shows() == "not connected" }, "status")
			assert.Contains(t, f.problems(), "SASL_AUTHENTICATION_FAILED")
			stop()
		}
	}
}

// A message is done only when those before it are, or a crash would lose them.
func TestIn_OrderOfWhatIsDone(t *testing.T) {
	c := cluster(t, fake(t).ListenAddrs(), nil)
	for i := range 5 {
		_, err := write(t, c, map[string]any{"topic": "one"}, registry.Msg{"payload": fmt.Sprint(i)})
		require.NoError(t, err)
	}
	config := func() map[string]any { return map[string]any{"topics": list("one"), "start": startAll} }
	hold := make(chan struct{})
	first := &flow{cluster: c, handle: func(m registry.Msg) error {
		switch m["payload"] {
		case "1":
			return errors.New("it failed") // is done, too
		case "2":
			<-hold
		}
		return nil
	}}
	stop := first.run(t, config())
	soon(t, func() bool { return len(first.payloads()) == 5 }, "all")
	stop()
	close(hold)

	second := &flow{cluster: c}
	stop = second.run(t, config())
	soon(t, func() bool { return len(second.payloads()) == 3 }, "the rest")
	assert.Equal(t, []string{"2", "3", "4"}, second.payloads())
	stop()

	third := &flow{cluster: c}
	third.run(t, config())
	soon(t, func() bool { return third.shows() == "connected, 1 partition" }, "joined")
	_, err := write(t, c, map[string]any{"topic": "one"}, registry.Msg{"payload": "5"})
	require.NoError(t, err)
	soon(t, func() bool { return len(third.payloads()) > 0 }, "the new one")
	assert.Equal(t, []string{"5"}, third.payloads())
}

func TestIn_ChosenNode(t *testing.T) {
	c := cluster(t, fake(t).ListenAddrs(), nil)
	_, err := write(t, c, map[string]any{"topic": "one"}, registry.Msg{"payload": "a"})
	require.NoError(t, err)
	config := func() map[string]any {
		return map[string]any{"topics": list("one"), "start": startAll, "confirm": base.ConfirmNodes, "nodes": list("db")}
	}
	for _, confirmed := range []bool{false, true} {
		f := &flow{cluster: c}
		stop := f.run(t, config())
		soon(t, func() bool { return len(f.payloads()) == 1 }, "it comes until it is confirmed")
		if confirmed {
			f.events.PublishComplete(registry.NodeCompleteEvent{NodeID: "db", Msg: f.got[0]})
		}
		stop()
	}
	f := &flow{cluster: c}
	f.run(t, config())
	soon(t, func() bool { return f.shows() == "connected, 1 partition" }, "joined")
	_, err = write(t, c, map[string]any{"topic": "one"}, registry.Msg{"payload": "b"})
	require.NoError(t, err)
	soon(t, func() bool { return len(f.payloads()) > 0 }, "b")
	assert.Equal(t, []string{"b"}, f.payloads())
}

// Two members share the partitions; what one works on while the other joins
// does not come twice.
func TestIn_Share(t *testing.T) {
	c := cluster(t, fake(t).ListenAddrs(), nil)
	slow := func(registry.Msg) error { time.Sleep(20 * time.Millisecond); return nil }
	a, b := &flow{cluster: c, handle: slow}, &flow{cluster: c, handle: slow}
	config := func() map[string]any { return map[string]any{"topics": list("four"), "start": startAll} }
	stopA := a.run(t, config())
	soon(t, func() bool { return a.shows() == "connected, 4 partitions" }, "a has all")
	const total = 400
	written := make(chan struct{})
	go func() {
		defer close(written)
		for i := range total {
			_, err := write(t, c, map[string]any{"topic": "four"}, registry.Msg{"payload": fmt.Sprint(i), "key": fmt.Sprint(i % 20)})
			assert.NoError(t, err)
		}
	}()
	b.run(t, config())
	soon(t, func() bool { return a.shows() == "connected, 2 partitions" && b.shows() == "connected, 2 partitions" }, "shared")
	<-written
	stopA()
	soon(t, func() bool { return b.shows() == "connected, 4 partitions" }, "b has all")
	soon(t, func() bool { return len(a.payloads())+len(b.payloads()) >= total }, "all")
	count := map[string]int{}
	for _, p := range append(a.payloads(), b.payloads()...) {
		count[p]++
	}
	assert.Len(t, count, total)
	for p, n := range count {
		assert.Equal(t, 1, n, p)
	}
}

func TestIn_Troubles(t *testing.T) {
	k := fake(t)
	c := cluster(t, k.ListenAddrs(), nil)
	missing := &flow{cluster: c}
	missing.run(t, map[string]any{"topics": list("nothing")})
	soon(t, func() bool { return missing.shows() == "topic missing" }, "status")
	assert.Contains(t, missing.problems(), `"nothing" does not exist`)

	k.ControlKey(int16(kmsg.JoinGroup), func(req kmsg.Request) (kmsg.Response, error, bool) {
		k.KeepControl()
		if req.(*kmsg.JoinGroupRequest).Group != "refused" {
			return nil, nil, false
		}
		resp := req.ResponseKind().(*kmsg.JoinGroupResponse)
		resp.ErrorCode = kerr.GroupAuthorizationFailed.Code
		return resp, nil, true
	})
	refused := &flow{cluster: c}
	stop := refused.run(t, map[string]any{"topics": list("one"), "group": "refused"})
	soon(t, func() bool { return refused.shows() == "error, see the message" }, "status")
	assert.Contains(t, refused.problems(), "GROUP_AUTHORIZATION_FAILED")
	stop()
	refused.mu.Lock()
	assert.Len(t, refused.errs, 1, "said once")
	refused.mu.Unlock()

	broken := &flow{cluster: c}
	broken.run(t, map[string]any{"topics": list("one"), "start": startAll, "datatype": base.DataJSON})
	for _, p := range []string{"{", `{"a":1}`} {
		_, err := write(t, c, map[string]any{"topic": "one"}, registry.Msg{"payload": p})
		require.NoError(t, err)
	}
	soon(t, func() bool { return len(broken.payloads()) == 1 }, "the good one")
	assert.Equal(t, map[string]any{"a": 1.0}, broken.got[0]["payload"])
	assert.Contains(t, broken.problems(), "message 0 of one/0")
}

func TestSetConfig(t *testing.T) {
	for _, config := range []map[string]any{
		{}, {"brokers": list("kafka://a:1")}, {"brokers": list("a:")}, {"brokers": list("a"), "login": "plain"}, {"brokers": list("a"), "login": "x"}, {"brokers": list("a"), "timeoutMs": 1.0},
	} {
		assert.Error(t, (&Cluster{}).SetConfig(config), config)
	}
	n := &Cluster{}
	require.NoError(t, n.SetConfig(map[string]any{"brokers": list(" a ", "b:1", "::1", "[::1]:5", "")}))
	assert.Equal(t, []string{"a:9092", "b:1", "[::1]:9092", "[::1]:5"}, n.Brokers)
	for _, config := range []map[string]any{
		{}, {"cluster": "c", "group": "g"}, {"cluster": "c", "topics": list("a")}, {"cluster": "c", "topics": list("a b"), "group": "g"},
		{"cluster": "c", "topics": list("a"), "group": "g", "start": "x"}, {"cluster": "c", "topics": list("a"), "group": "g", "confirm": "nodes"},
	} {
		assert.Error(t, (&In{}).SetConfig(config), config)
	}
	assert.Error(t, (&Out{}).SetConfig(map[string]any{}))
	assert.Error(t, (&Out{}).SetConfig(map[string]any{"cluster": "c", "topic": "ä"}))
}

// TestRealKafka runs against brokers without a login: GORED_TEST_KAFKA is one
// address or several with commas. It uses the topics gored-test-*, which the
// brokers must create when they are written to.
func TestRealKafka(t *testing.T) {
	address := os.Getenv("GORED_TEST_KAFKA")
	if address == "" {
		t.Skip("GORED_TEST_KAFKA is not set")
	}
	c := cluster(t, strings.Split(address, ","), map[string]any{"createTopics": true, "timeoutMs": 10000.0})
	topic := fmt.Sprintf("gored-test-%d", time.Now().UnixNano())
	for i := range 200 {
		_, err := write(t, c, map[string]any{"topic": topic}, registry.Msg{"payload": fmt.Sprint(i), "key": "k", "headers": map[string]any{"n": float64(i)}})
		require.NoError(t, err)
	}
	_, err := write(t, c, map[string]any{"topic": topic}, registry.Msg{"payload": strings.Repeat("x", 3<<20)})
	assert.True(t, registry.IsPermanent(err), "%v", err)
	seen := 0
	for seen < 200 {
		f := &flow{cluster: c}
		stop := f.run(t, map[string]any{"topics": list(topic), "start": startAll, "group": topic})
		soon(t, func() bool { return len(f.payloads()) == 200-seen }, "the rest")
		assert.Equal(t, fmt.Sprint(seen), f.payloads()[0])
		assert.Equal(t, map[string]any{"n": fmt.Sprint(seen)}, f.got[0]["headers"])
		stop()
		seen = 200
	}
	f := &flow{cluster: c}
	f.run(t, map[string]any{"topics": list(topic), "start": startAll, "group": topic})
	soon(t, func() bool { return strings.HasPrefix(f.shows(), "connected") }, "joined")
	_, err = write(t, c, map[string]any{"topic": topic}, registry.Msg{"payload": "last"})
	require.NoError(t, err)
	soon(t, func() bool { return len(f.payloads()) > 0 }, "last")
	assert.Equal(t, []string{"last"}, f.payloads())
}

func TestTrace(t *testing.T) {
	const trace, old = "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01", "00-4bf92f3577b34da6a3ce929d0e0e4736-1111111111111111-01"
	r, err := (&Out{Topic: "t", Key: typedvalue.Value{Type: typedvalue.TypeString}}).record(t.Context(), registry.Msg{"payload": "x", registry.KeyTrace: trace, "headers": map[string]any{"a": "b", "traceparent": old}})
	require.NoError(t, err)
	assert.Equal(t, []kgo.RecordHeader{{Key: "a", Value: []byte("b")}, {Key: "traceparent", Value: []byte(trace)}}, r.Headers)
	msg, err := (&In{}).message(r)
	require.NoError(t, err)
	assert.Equal(t, registry.RemoteTrace(trace), msg[registry.KeyTrace])
}
