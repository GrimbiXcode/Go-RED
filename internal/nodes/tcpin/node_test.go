package tcpin

import (
	"context"
	"io"
	"net"
	"strconv"
	"testing"
	"time"

	"github.com/GrimbiXcode/Go-RED/internal/nodes/nodetest"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/tcputil"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

var raw = tcputil.Framing{Split: tcputil.SplitNone}

// chanOutput is a registry.Output that forwards every message to a channel.
type chanOutput chan registry.Msg

func (c chanOutput) Send(_ int, msg registry.Msg) { c <- msg }

func freePort(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp", ":0")
	require.NoError(t, err)
	port := ln.Addr().(*net.TCPAddr).Port
	require.NoError(t, ln.Close())
	return port
}

func TestNode_Validate(t *testing.T) {
	assert.Error(t, (&Node{}).Validate())
	assert.NoError(t, (&Node{Port: 1234, Server: true, Framing: raw}).Validate())
	assert.Error(t, (&Node{Port: 1234, Server: false, Framing: raw}).Validate(), "client mode requires host")
	assert.NoError(t, (&Node{Port: 1234, Server: false, Host: "localhost", Framing: raw}).Validate())
}

func TestNode_SetConfig(t *testing.T) {
	n := &Node{}
	require.NoError(t, n.SetConfig(map[string]interface{}{
		"host": "example.com", "port": float64(1234), "server": false, "split": "line", "datatype": "utf8",
	}))
	assert.Equal(t, "example.com", n.Host)
	assert.Equal(t, 1234, n.Port)
	assert.False(t, n.Server)
	assert.Equal(t, tcputil.SplitLine, n.Framing.Split)
	assert.Equal(t, "utf8", n.Datatype)
}

func TestNode_Start_ServerMode_RawChunks(t *testing.T) {
	port := freePort(t)
	n := &Node{Port: port, Server: true, Datatype: "utf8", Framing: raw}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	received := make(chanOutput, 1)
	go func() {
		_ = n.Start(ctx, received)
	}()

	var conn net.Conn
	require.Eventually(t, func() bool {
		var err error
		conn, err = net.Dial("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
		return err == nil
	}, 2*time.Second, 10*time.Millisecond)
	defer conn.Close()

	_, err := conn.Write([]byte("hello"))
	require.NoError(t, err)

	select {
	case msg := <-received:
		assert.Equal(t, "hello", msg["payload"])
		assert.NotEmpty(t, msg["ip"])
	case <-time.After(2 * time.Second):
		t.Fatal("server never received the data")
	}
}

func TestNode_Start_ServerMode_SplitLines(t *testing.T) {
	port := freePort(t)
	n := &Node{Port: port, Server: true, Framing: tcputil.Framing{Split: tcputil.SplitLine}, Datatype: "utf8"}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	received := make(chanOutput, 3)
	go func() {
		_ = n.Start(ctx, received)
	}()

	var conn net.Conn
	require.Eventually(t, func() bool {
		var err error
		conn, err = net.Dial("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
		return err == nil
	}, 2*time.Second, 10*time.Millisecond)
	defer conn.Close()

	_, err := conn.Write([]byte("line1\nline2\n"))
	require.NoError(t, err)

	var got []string
	for i := 0; i < 2; i++ {
		select {
		case msg := <-received:
			got = append(got, msg["payload"].(string))
		case <-time.After(2 * time.Second):
			t.Fatalf("only received %d of 2 lines", i)
		}
	}
	assert.Equal(t, []string{"line1", "line2"}, got)
}

func TestNode_Start_ClientMode(t *testing.T) {
	port := freePort(t)
	ln, err := net.Listen("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
	require.NoError(t, err)
	defer ln.Close()

	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		_, _ = conn.Write([]byte("greetings"))
	}()

	n := &Node{Host: "127.0.0.1", Port: port, Server: false, Datatype: "utf8", Framing: raw}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	received := make(chanOutput, 1)
	go func() {
		_ = n.Start(ctx, received)
	}()

	select {
	case msg := <-received:
		assert.Equal(t, "greetings", msg["payload"])
	case <-time.After(2 * time.Second):
		t.Fatal("client never received the data")
	}
}

func dial(t *testing.T, port int) net.Conn {
	t.Helper()
	var conn net.Conn
	require.Eventually(t, func() bool {
		var err error
		conn, err = net.Dial("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
		return err == nil
	}, 2*time.Second, 5*time.Millisecond)
	t.Cleanup(func() { _ = conn.Close() })
	return conn
}

func next[T any](t *testing.T, c <-chan T) (v T) {
	t.Helper()
	select {
	case v = <-c:
	case <-time.After(2 * time.Second):
		t.Fatal("nothing arrived")
	}
	return v
}

// errorsOf is a runtime whose errors go to a channel.
func errorsOf(flow string) (*registry.NodeRuntime, chan error) {
	errs := make(chan error, 10)
	return registry.NewNodeRuntime(registry.RuntimeOptions{FlowID: flow, NodeID: "n", Error: func(err error, _ registry.Msg) { errs <- err }}), errs
}

func TestNode_ReportsALostTelegram(t *testing.T) {
	port := freePort(t)
	rt, errs := errorsOf("lost")
	received := make(chanOutput, 4)
	start(t, rt, map[string]any{"server": true, "port": float64(port), "split": "length", "length": 4.0}, received)
	conn := dial(t, port)
	_, err := conn.Write([]byte("abcdef"))
	require.NoError(t, err)
	assert.Equal(t, []byte("abcd"), next(t, received)["payload"])
	require.NoError(t, conn.Close())
	assert.ErrorContains(t, next(t, errs), "the connection ended after 2 of 4 bytes")
}

// A client that is done sending still gets its answer, on the connection its
// message came from.
func TestNode_AnswerToASession(t *testing.T) {
	port := freePort(t)
	rt, _ := errorsOf("answer")
	received := make(chanOutput, 4)
	defer tcputil.Answering("answer")()
	start(t, rt, map[string]any{"server": true, "port": float64(port), "split": "whole", "datatype": "utf8"}, received)
	other, conn := dial(t, port), dial(t, port)
	_, _ = conn.Write([]byte("ask"))
	require.NoError(t, conn.(*net.TCPConn).CloseWrite())
	msg := next(t, received)
	assert.Equal(t, "ask", msg["payload"])

	session, err := tcputil.Find(msg)
	require.NoError(t, err)
	require.NoError(t, session.Write(context.Background(), []byte("answer")))
	session.Close()
	answer, err := io.ReadAll(conn)
	require.NoError(t, err)
	assert.Equal(t, "answer", string(answer))
	assert.Len(t, tcputil.OfFlow("answer"), 1)
	_ = other.Close()
}

func TestNode_ClientConnectsAgain(t *testing.T) {
	port := freePort(t)
	rt, errs := errorsOf("again")
	received := make(chanOutput, 4)
	n := &Node{pause: 10 * time.Millisecond}
	require.NoError(t, n.SetConfig(map[string]any{"server": false, "host": "127.0.0.1", "port": float64(port), "split": "line", "datatype": "utf8"}))
	stop := nodetest.Start(t, n, rt, received)
	assert.ErrorContains(t, next(t, errs), "tcp in: dial tcp")

	ln, err := net.Listen("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
	require.NoError(t, err)
	defer ln.Close()
	for _, line := range []string{"one", "two"} {
		conn, err := ln.Accept()
		require.NoError(t, err)
		_, _ = conn.Write([]byte(line + "\n"))
		assert.Equal(t, line, next(t, received)["payload"])
		_ = conn.Close()
	}
	conn, err := ln.Accept()
	require.NoError(t, err)
	defer conn.Close()
	stop()
	assert.Empty(t, errs, "the same error is told once, an end not at all")
	assert.Empty(t, tcputil.OfFlow("again"))
}
