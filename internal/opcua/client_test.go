package opcua

import (
	"context"
	"crypto/tls"
	"errors"
	"net"
	"sync"
	"testing"
	"time"

	"github.com/gopcua/opcua/ua"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/GrimbiXcode/Go-RED/internal/appcert"
	"github.com/GrimbiXcode/Go-RED/internal/opcua/opcuatest"
)

// connect returns a client; change may alter its settings.
func connect(t *testing.T, url string, change func(*Settings)) *Client {
	set := Settings{URL: url, Mode: ModeNone, Policy: PolicyBest, Login: LoginNone, Name: "test", Timeout: 3 * time.Second,
		Dialer: func() (*net.Dialer, error) { return &net.Dialer{}, nil }}
	if change != nil {
		change(&set)
	}
	c := New(set)
	t.Cleanup(c.Close)
	return c
}

func at(t *testing.T, names ...string) []Address {
	out := make([]Address, len(names))
	for i, name := range names {
		var err error
		out[i], err = ParseAddress("nsu=" + opcuatest.Namespace + ";s=" + name)
		require.NoError(t, err)
	}
	return out
}

func TestRead(t *testing.T) {
	c := connect(t, opcuatest.New(t, nil).URL(), nil)
	names := []string{"Speed", "Count", "Big", "On", "Text", "Raw", "List", "Fixed", "Fault", "Nothing"}
	values, err := c.Read(context.Background(), at(t, names...))
	require.NoError(t, err)
	want := []any{1.5, 7.0, int64(1 << 60), true, "hello", []byte{1, 2}, []any{1.0, 2.5}, 3.0, nil, nil}
	for i, v := range values {
		assert.Equal(t, want[i], v.Value, names[i])
	}
	assert.Equal(t, "good", values[0].Status.Quality())
	assert.WithinDuration(t, time.Now(), values[0].Time, time.Minute)
	assert.Equal(t, "BadSensorFailure", values[8].Status.Name())
	assert.Equal(t, "BadNodeIdUnknown", values[9].Status.Name())

	other, err := ParseAddress("nsu=urn:nobody;s=Speed")
	require.NoError(t, err)
	values, err = c.Read(context.Background(), []Address{other})
	require.NoError(t, err)
	assert.Equal(t, "BadNodeIdUnknown", values[0].Status.Name())
}

func TestWrite(t *testing.T) {
	s := opcuatest.New(t, nil)
	c := connect(t, s.URL(), nil)
	write := func(pairs ...any) error {
		var writes []Write
		for i := 0; i < len(pairs); i += 2 {
			name := pairs[i].(string)
			writes = append(writes, Write{Name: name, Address: at(t, name)[0], Value: pairs[i+1]})
		}
		return c.Write(context.Background(), writes)
	}
	require.NoError(t, write("Speed", 0.1, "Count", "12", "List", []any{3.0}, "Raw", []byte{9}, "Big", int64(1<<60+1)))
	assert.Equal(t, float32(0.1), s.Get("Speed"))
	assert.Equal(t, int32(12), s.Get("Count"))
	assert.Equal(t, []float64{3}, s.Get("List"))
	assert.Equal(t, []byte{9}, s.Get("Raw"))
	assert.Equal(t, int64(1<<60+1), s.Get("Big"))

	// One that does not fit keeps all from being written.
	assert.EqualError(t, write("Speed", 5.0, "Count", 1.5), "Count: needs a whole number")
	assert.Equal(t, float32(0.1), s.Get("Speed"))

	// What only the server refuses does not keep it from taking the rest.
	err := write("Speed", 5.0, "Fixed", 4.0)
	var status Status
	require.ErrorAs(t, err, &status)
	assert.Equal(t, "BadNotWritable", status.Name())
	assert.ErrorContains(t, err, "Fixed: ")
	assert.Equal(t, float32(5), s.Get("Speed"))
	assert.ErrorAs(t, write("Nothing", 1.0), &status)
}

func TestBrowse(t *testing.T) {
	c := connect(t, opcuatest.New(t, nil).URL(), nil)
	top, more, err := c.Browse(context.Background(), RootAddress)
	require.NoError(t, err)
	assert.False(t, more)
	assert.Contains(t, top, Node{Address: at(t, "Line")[0], Name: "Line", Class: ClassObject})

	nodes, _, err := c.Browse(context.Background(), at(t, "Line")[0])
	require.NoError(t, err)
	var names []string
	byName := map[string]Node{}
	for _, n := range nodes {
		names = append(names, n.Name)
		byName[n.Name] = n
	}
	assert.Equal(t, []string{"Add", "Big", "Count", "Fault", "Fixed", "List", "On", "Raw", "Speed", "Text"}, names)
	assert.Equal(t, ClassMethod, byName["Add"].Class)
	assert.Equal(t, Node{Address: at(t, "Speed")[0], Name: "Speed", Class: ClassVariable, Type: "Float", Writable: true}, byName["Speed"])
	assert.Equal(t, "Double[]", byName["List"].Type)
	assert.False(t, byName["Fixed"].Writable)

	_, _, err = c.Browse(context.Background(), at(t, "Nothing")[0])
	assert.Error(t, err)
}

func TestCall(t *testing.T) {
	s := opcuatest.New(t, nil)
	c := connect(t, s.URL(), nil)
	add := at(t, "Add")[0]
	for _, input := range []any{[]any{1.0, 2.0}, map[string]any{"b": "2", "a": 1.0}} {
		out, err := c.Call(context.Background(), Address{}, add, input)
		require.NoError(t, err)
		assert.Equal(t, []any{3.0}, out)
	}
	for text, input := range map[string]any{
		"the method takes 2 arguments: a, b":                         5.0,
		"argument b is missing":                                      map[string]any{"a": 1.0},
		"there is no argument c; the method takes 2 arguments: a, b": map[string]any{"a": 1.0, "b": 2.0, "c": 3.0},
		"argument a: needs a number":                                 []any{"x", 2.0},
	} {
		_, err := c.Call(context.Background(), Address{}, add, input)
		assert.EqualError(t, err, text)
	}
	s.OnCall(func(float64, float64) (float64, ua.StatusCode) { return 0, ua.StatusBadOutOfRange })
	_, err := c.Call(context.Background(), Address{}, add, []any{1.0, 2.0})
	var status Status
	require.ErrorAs(t, err, &status)
	assert.Equal(t, "BadOutOfRange", status.Name())
}

// changes collects what a subscription reports.
type changes struct {
	mu     sync.Mutex
	values []Change
	states []error
}

func subscribe(t *testing.T, c *Client, sub Subscription) *changes {
	out := &changes{}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		c.Subscribe(ctx, sub, func(c Change) {
			out.mu.Lock()
			defer out.mu.Unlock()
			out.values = append(out.values, c)
		}, func(err error) {
			out.mu.Lock()
			defer out.mu.Unlock()
			out.states = append(out.states, err)
		})
	}()
	t.Cleanup(func() {
		cancel()
		<-done
	})
	return out
}

func (c *changes) of(index int) []any {
	c.mu.Lock()
	defer c.mu.Unlock()
	var out []any
	for _, v := range c.values {
		if v.Index == index {
			out = append(out, v.Value.Value)
		}
	}
	return out
}

func (c *changes) state() (last error, n int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.states) == 0 {
		return nil, 0
	}
	return c.states[len(c.states)-1], len(c.states)
}

func watched(t *testing.T, names ...string) []Watched {
	out := make([]Watched, len(names))
	for i, a := range at(t, names...) {
		out[i] = Watched{Name: names[i], Address: a}
	}
	return out
}

func TestSubscribe(t *testing.T) {
	s := opcuatest.New(t, nil)
	c := connect(t, s.URL(), nil)
	got := subscribe(t, c, Subscription{Values: watched(t, "Speed", "Text", "Nothing"), Publish: 50 * time.Millisecond, Queue: 10})
	require.Eventually(t, func() bool { return len(got.of(0)) == 1 && len(got.of(1)) == 1 }, 5*time.Second, 10*time.Millisecond)
	assert.Equal(t, []any{1.5}, got.of(0))
	assert.Equal(t, []any{"hello"}, got.of(1))
	// Other servers refuse a node they do not know; this one watches it.
	require.Eventually(t, func() bool { return len(got.of(2)) == 1 }, 5*time.Second, 10*time.Millisecond)

	s.Set("Speed", float32(2.5))
	require.Eventually(t, func() bool { return len(got.of(0)) == 2 }, 5*time.Second, 10*time.Millisecond)
	assert.Equal(t, []any{1.5, 2.5}, got.of(0))
	assert.Len(t, got.of(1), 1)
}

// After a restart everything begins anew, also if the namespace has another
// number then.
func TestReconnect(t *testing.T) {
	s := opcuatest.New(t, nil)
	c := connect(t, s.URL(), nil)
	got := subscribe(t, c, Subscription{Values: watched(t, "Speed"), Publish: 50 * time.Millisecond, Queue: 10})
	require.Eventually(t, func() bool { return len(got.of(0)) == 1 }, 5*time.Second, 10*time.Millisecond)

	s.Stop()
	require.Eventually(t, func() bool { _, err := c.Read(context.Background(), at(t, "Speed")); return err != nil }, 5*time.Second, 10*time.Millisecond)
	require.Eventually(t, func() bool { err, _ := got.state(); return err != nil }, 5*time.Second, 10*time.Millisecond)
	s.Move()
	s.Start()
	require.Eventually(t, func() bool { return len(got.of(0)) >= 2 }, 30*time.Second, 20*time.Millisecond)
	values, err := c.Read(context.Background(), at(t, "Speed"))
	require.NoError(t, err)
	assert.Equal(t, 1.5, values[0].Value)
}

func TestSecureConnection(t *testing.T) {
	server := issue(t)
	s := opcuatest.New(t, server)
	fingerprint := appcert.Fingerprint(server.Certificate[0])
	secure := func(trust Trust) func(*Settings) {
		return func(set *Settings) { set.Mode, set.Trust, set.Own = ModeEncrypt, trust, appcert.Get }
	}
	var untrusted *UntrustedError
	c := connect(t, s.URL(), secure(Trust{}))
	_, err := c.Read(context.Background(), at(t, "Speed"))
	require.ErrorAs(t, err, &untrusted)
	assert.Equal(t, fingerprint, untrusted.Fingerprint)
	assert.True(t, Lasting(err))

	offers, cert, err := c.Discover(context.Background())
	require.NoError(t, err, "nobody has to be trusted for that")
	assert.Equal(t, "encrypted with Basic256Sha256", offers[0].String())
	assert.Equal(t, fingerprint, cert.SHA256)

	values, err := connect(t, s.URL(), secure(Trust{Fingerprints: []string{fingerprint}})).Read(context.Background(), at(t, "Speed"))
	require.NoError(t, err)
	assert.Equal(t, 1.5, values[0].Value)

	_, err = connect(t, s.URL(), nil).Read(context.Background(), at(t, "Speed"))
	assert.EqualError(t, err, "the server does not offer the security that is set; it offers: encrypted with Basic256Sha256")
}

func TestNobodyThere(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	address := l.Addr().String()
	require.NoError(t, l.Close())
	c := connect(t, "opc.tcp://"+address, nil)
	_, err = c.Read(context.Background(), at(t, "Speed"))
	assert.ErrorContains(t, err, "refused")
	assert.False(t, Lasting(err), "it may come back")

	refused := errors.New("not released")
	_, err = connect(t, "opc.tcp://"+address, func(set *Settings) { set.Dialer = func() (*net.Dialer, error) { return nil, refused } }).Read(context.Background(), at(t, "Speed"))
	assert.ErrorIs(t, err, refused)
}

// A server that accepts connections and says nothing must not hold up a node
// that is stopped, or the end of the connection.
func TestCancel(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	defer l.Close()
	c := connect(t, "opc.tcp://"+l.Addr().String(), func(set *Settings) { set.Timeout = time.Minute })
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, err = c.Read(ctx, at(t, "Speed"))
	assert.ErrorIs(t, err, context.DeadlineExceeded)
	c.Close()
	assert.Less(t, time.Since(start), 5*time.Second)
	_, err = c.Read(context.Background(), at(t, "Speed"))
	assert.Error(t, err, "closed")
}

// issue makes a certificate for a server.
func issue(t *testing.T) *tls.Certificate {
	appcert.Use(t.TempDir())
	cert, err := appcert.Get()
	require.NoError(t, err)
	appcert.Use(t.TempDir())
	return cert
}
