package serialport

import (
	"context"
	"errors"
	"io"
	"net"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

// fakeDevice is one end of a pipe; the test holds the other.
type fakeDevice struct {
	net.Conn
	baud int
}

func (d *fakeDevice) SetBaud(baud int) error { d.baud = baud; return nil }
func (d *fakeDevice) Flush() error           { return nil }

// plug replaces the serial ports: every open gives the test the other end.
func plug(t *testing.T) (remote chan net.Conn, devices chan *fakeDevice) {
	t.Helper()
	remote, devices = make(chan net.Conn, 8), make(chan *fakeDevice, 8)
	before, delay := openDevice, reconnectDelay
	openDevice = func(s Settings) (device, error) {
		if s.Path == "missing" {
			return nil, errors.New("no such port")
		}
		a, b := net.Pipe()
		d := &fakeDevice{Conn: a}
		devices <- d
		remote <- b
		return d, nil
	}
	reconnectDelay = 20 * time.Millisecond
	t.Cleanup(func() { openDevice, reconnectDelay = before, delay })
	return remote, devices
}

func port(t *testing.T, config map[string]any) *Node {
	t.Helper()
	if config["serialport"] == nil {
		config["serialport"] = t.Name()
	}
	n := &Node{}
	require.NoError(t, n.SetConfig(config))
	t.Cleanup(func() { _ = n.Close() })
	return n
}

// listen collects what n receives and its last status, and returns when n
// listens.
func listen(t *testing.T, n *Node) (messages chan any, status func() string) {
	t.Helper()
	messages = make(chan any, 100)
	var mu sync.Mutex
	last := ""
	events := registry.NewEventBus()
	events.OnStatus(func(e registry.NodeStatusEvent) {
		mu.Lock()
		defer mu.Unlock()
		last = e.Status.Text
	})
	rt := registry.NewNodeRuntime(registry.RuntimeOptions{Events: events})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		n.Listen(ctx, rt, func(p any) { messages <- p })
	}()
	t.Cleanup(func() { cancel(); <-done })
	status = func() string {
		mu.Lock()
		defer mu.Unlock()
		return last
	}
	// The first status comes once n listens; what arrives before is lost.
	require.Eventually(t, func() bool { return status() != "" }, 5*time.Second, time.Millisecond)
	return messages, status
}

func next(t *testing.T, messages chan any) any {
	t.Helper()
	select {
	case m := <-messages:
		return m
	case <-time.After(5 * time.Second):
		t.Fatal("no message")
		return nil
	}
}

func TestFramer(t *testing.T) {
	frames := func(s Settings, chunks ...string) (out []string) {
		f := newFramer(s)
		for _, c := range chunks {
			for _, m := range f.feed([]byte(c)) {
				out = append(out, string(m))
			}
		}
		return append(out, "|"+string(f.flush()))
	}
	assert.Equal(t, []string{"ab\n", "c\n", "|d"}, frames(Settings{Split: SplitChar, End: `\n`}, "a", "b\nc\nd"))
	assert.Equal(t, []string{"a\r\n", "|b"}, frames(Settings{Split: SplitChar, End: `\r\n`}, "a\r", "\nb"))
	assert.Equal(t, []string{"a\x03", "|"}, frames(Settings{Split: SplitChar, End: "0x03"}, "a\x03"))
	assert.Equal(t, []string{"a", "b", "|"}, frames(Settings{Split: SplitChar}, "ab"))
	assert.Equal(t, []string{"abc", "|d"}, frames(Settings{Split: SplitCount, End: "3"}, "abcd"))
	assert.Equal(t, []string{"$a\n", "$b\n", "|"}, frames(Settings{Split: SplitChar, End: `\n`, WaitFor: "$"}, "x$a\nnoise\n$b\n"))
	assert.Equal(t, []string{"|abc"}, frames(Settings{Split: SplitTime, End: "50"}, "ab", "c"))
}

func TestReadWriteAndReconnect(t *testing.T) {
	remotes, devices := plug(t)
	n := port(t, map[string]any{"addchar": `\n`, "newline": `\n`})
	messages, status := listen(t, n)
	far := <-remotes
	require.Eventually(t, func() bool { return status() == "connected" }, 5*time.Second, time.Millisecond)

	_, err := far.Write([]byte("hello\nwor"))
	require.NoError(t, err)
	assert.Equal(t, "hello\n", next(t, messages))

	go func() { _ = n.Write(context.Background(), map[string]any{"a": 1.0}) }()
	buf := make([]byte, 64)
	count, err := io.ReadAtLeast(far, buf, 8)
	require.NoError(t, err)
	assert.Equal(t, "{\"a\":1}\n", string(buf[:count]))

	require.NoError(t, n.Control(registry.Msg{"baudrate": 9600.0, "flush": true}))
	assert.Equal(t, 9600, (<-devices).baud)
	assert.Error(t, n.Control(registry.Msg{"baudrate": "fast"}))

	far.Close() // unplugged
	far = <-remotes
	require.Eventually(t, func() bool { return status() == "connected" }, 5*time.Second, time.Millisecond)
	_, err = far.Write([]byte("again\n"))
	require.NoError(t, err)
	assert.Equal(t, "again\n", next(t, messages))
}

func TestMissingPort(t *testing.T) {
	plug(t)
	n := port(t, map[string]any{"serialport": "missing"})
	_, status := listen(t, n)
	require.Eventually(t, func() bool { return status() == "not connected: no such port" }, 5*time.Second, time.Millisecond)
	assert.ErrorContains(t, n.Write(context.Background(), "x"), "no such port")
}

// A state that changes while a node subscribes must not be overtaken by the
// one from before.
func TestSubscriberHearsTheLatestStateLast(t *testing.T) {
	l := &line{state: errConnecting, subs: map[*subscription]struct{}{}}
	var mu sync.Mutex
	var heard []error
	connected := make(chan struct{})
	first := true
	l.subscribe(&subscription{state: func(err error) {
		if first {
			first = false
			go func() { l.set(&fakeDevice{}, nil); close(connected) }()
			select { // the new state has to wait for this one
			case <-connected:
			case <-time.After(50 * time.Millisecond):
			}
		}
		mu.Lock()
		defer mu.Unlock()
		heard = append(heard, err)
	}})
	<-connected
	mu.Lock()
	defer mu.Unlock()
	assert.Equal(t, []error{errConnecting, nil}, heard)
}

func TestRequest(t *testing.T) {
	remotes, _ := plug(t)
	n := port(t, map[string]any{"newline": `\n`, "bin": "bin"})
	_, status := listen(t, n)
	far := <-remotes
	require.Eventually(t, func() bool { return status() == "connected" }, 5*time.Second, time.Millisecond)
	go func() {
		buf := make([]byte, 1)
		for {
			if _, err := far.Read(buf); err != nil {
				return
			}
			switch buf[0] {
			case 'a', 'b':
				_, _ = far.Write([]byte{buf[0], '\n'})
			case 'p':
				_, _ = far.Write([]byte("part"))
			}
		}
	}()
	var wg sync.WaitGroup
	for _, question := range []string{"a", "b", "a", "b"} { // each gets its own answer
		wg.Add(1)
		go func() {
			defer wg.Done()
			answer, ok, err := n.Request(context.Background(), question, 0)
			assert.NoError(t, err)
			assert.True(t, ok)
			assert.Equal(t, []byte(question+"\n"), answer)
		}()
	}
	wg.Wait()

	answer, ok, err := n.Request(context.Background(), "p", 50*time.Millisecond)
	require.NoError(t, err)
	assert.False(t, ok)
	assert.Equal(t, []byte("part"), answer)

	answer, ok, err = n.Request(context.Background(), "?", 20*time.Millisecond)
	require.NoError(t, err)
	assert.False(t, ok)
	assert.Nil(t, answer)

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	_, _, err = n.Request(ctx, "?", time.Minute)
	assert.ErrorIs(t, err, context.DeadlineExceeded)
}

func TestTimedSplit(t *testing.T) {
	remotes, _ := plug(t)
	n := port(t, map[string]any{"out": "interbyte", "newline": "40"})
	messages, _ := listen(t, n)
	far := <-remotes
	for _, part := range []string{"a", "b"} {
		_, err := far.Write([]byte(part))
		require.NoError(t, err)
	}
	assert.Equal(t, "ab", next(t, messages))
}

// A device that takes no data must hold up neither the message nor the
// undeploy.
func TestAStuckWriteCanBeCancelled(t *testing.T) {
	remotes, _ := plug(t)
	n := port(t, map[string]any{})
	_, status := listen(t, n)
	<-remotes // nobody reads
	require.Eventually(t, func() bool { return status() == "connected" }, 5*time.Second, time.Millisecond)
	for range 2 {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
		assert.ErrorIs(t, n.Write(ctx, "x"), context.DeadlineExceeded)
		cancel()
	}
	started := time.Now()
	require.NoError(t, n.Close())
	assert.Less(t, time.Since(started), time.Second)
}

func TestNodesWithEqualSettingsShareAPort(t *testing.T) {
	remotes, _ := plug(t)
	a, b := port(t, map[string]any{}), port(t, map[string]any{})
	assert.Same(t, a.line, b.line)
	messages, _ := listen(t, b)
	far := <-remotes
	require.NoError(t, a.Close())
	_, err := far.Write([]byte("still\n"))
	require.NoError(t, err)
	assert.Equal(t, "still\n", next(t, messages))
	assert.Empty(t, remotes, "opened once")
}

func TestConfig(t *testing.T) {
	plug(t)
	for _, bad := range []map[string]any{
		{}, {"serialport": "x", "parity": "?"}, {"serialport": "x", "databits": 9.0}, {"serialport": "x", "stopbits": "3"}, {"serialport": "x", "out": "?"}, {"serialport": "x", "serialbaud": 0.0},
	} {
		assert.Error(t, (&Node{}).SetConfig(bad), bad)
	}
	assert.Equal(t, 1, len(port(t, map[string]any{"addchar": "true", "newline": "0x0d", "stopbits": 1.0}).mustEncode(t, "")))
}

func (n *Node) mustEncode(t *testing.T, payload any) []byte {
	data, err := n.encode(payload)
	require.NoError(t, err)
	return data
}
