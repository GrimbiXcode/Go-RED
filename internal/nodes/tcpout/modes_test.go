package tcpout

import (
	"bufio"
	"context"
	"io"
	"net"
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/GrimbiXcode/Go-RED/internal/nodes/nodetest"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/tcputil"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

func configured(t *testing.T, config map[string]any) *Node {
	t.Helper()
	n := &Node{}
	require.NoError(t, n.SetConfig(config))
	return n
}

// listener hands over the connections that it gets.
func listener(t *testing.T) (map[string]any, <-chan net.Conn) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	conns := make(chan net.Conn, 10)
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			conns <- conn
		}
	}()
	t.Cleanup(func() { _ = ln.Close() })
	return map[string]any{"host": "127.0.0.1", "port": float64(ln.Addr().(*net.TCPAddr).Port)}, conns
}

func line1(t *testing.T, r *bufio.Reader) string {
	t.Helper()
	s, err := r.ReadString('\n')
	require.NoError(t, err)
	return s
}

func TestKeepOpen(t *testing.T) {
	config, conns := listener(t)
	config["keepOpen"] = true
	n := configured(t, config)
	send := func(msg registry.Msg) {
		t.Helper()
		_, err := nodetest.Single(t, context.Background(), n, msg)
		require.NoError(t, err)
	}
	send(registry.Msg{"payload": "a\n"})
	send(registry.Msg{"payload": "b\n"})
	conn := <-conns
	r := bufio.NewReader(conn)
	assert.Equal(t, "a\nb\n", line1(t, r)+line1(t, r))
	assert.Empty(t, conns, "the same connection")

	// The other side goes: the next message has a new connection.
	_ = conn.Close()
	require.Eventually(t, func() bool {
		select {
		case <-n.line.ended:
			return true
		default:
			return false
		}
	}, time.Second, time.Millisecond)
	send(registry.Msg{"payload": "c\n"})
	conn = <-conns
	assert.Equal(t, "c\n", line1(t, bufio.NewReader(conn)))

	send(registry.Msg{"payload": "no", "reset": true})
	rest, err := io.ReadAll(conn)
	require.NoError(t, err)
	assert.Empty(t, rest, "closed, and nothing sent")

	send(registry.Msg{"payload": "d\n"})
	conn = <-conns
	require.NoError(t, n.Close())
	rest, err = io.ReadAll(conn)
	require.NoError(t, err)
	assert.Equal(t, "d\n", string(rest))
	_, err = nodetest.Run(context.Background(), n, registry.Msg{"payload": "e"})
	assert.ErrorIs(t, err, errStopped)
}

// A receiver that does not read holds a message up only as long as the
// message has.
func TestKeepOpen_ReceiverThatDoesNotRead(t *testing.T) {
	config, conns := listener(t)
	config["keepOpen"] = true
	n := configured(t, config)
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	begin := time.Now()
	_, err := nodetest.Run(ctx, n, registry.Msg{"payload": make([]byte, 64<<20)})
	assert.ErrorIs(t, err, context.DeadlineExceeded)
	assert.Less(t, time.Since(begin), 2*time.Second)
	<-conns
	assert.Nil(t, n.line.conn, "the rest of the message must not follow")
}

func session(t *testing.T, flow string) (*tcputil.Conn, *bufio.Reader, net.Conn) {
	t.Helper()
	config, conns := listener(t)
	far, err := net.Dial("tcp", net.JoinHostPort("127.0.0.1", portOf(config)))
	require.NoError(t, err)
	c := tcputil.Add(flow, <-conns)
	t.Cleanup(func() { c.Close(); _ = far.Close() })
	return c, bufio.NewReader(far), far
}

func TestReply(t *testing.T) {
	c, far, _ := session(t, "f")
	_, other, _ := session(t, "f")
	n := configured(t, map[string]any{"mode": "reply"})
	send := func(msg registry.Msg) error {
		_, err := nodetest.Run(context.Background(), n, msg)
		return err
	}
	require.NoError(t, send(registry.Msg{"payload": "x\n", "_session": c.Session()}))
	assert.Equal(t, "x\n", line1(t, far))
	assert.Zero(t, other.Buffered())
	assert.ErrorContains(t, send(registry.Msg{"payload": "x"}), "not from a tcp in node")

	n.CloseAfter = true
	require.NoError(t, send(registry.Msg{"payload": "y", "_session": c.Session()}))
	rest, err := io.ReadAll(far)
	require.NoError(t, err)
	assert.Equal(t, "y", string(rest))
	assert.ErrorIs(t, send(registry.Msg{"payload": "z", "_session": c.Session()}), tcputil.ErrGone)
}

func TestAll(t *testing.T) {
	_, a, _ := session(t, "all")
	_, b, _ := session(t, "all")
	_, other, otherConn := session(t, "other")
	n := configured(t, map[string]any{"mode": "all"})
	ctx := nodetest.Context(registry.NewNodeRuntime(registry.RuntimeOptions{FlowID: "all"}))
	send := func(msg registry.Msg) {
		t.Helper()
		_, err := nodetest.Run(ctx, n, msg)
		require.NoError(t, err)
	}
	send(registry.Msg{"payload": "x\n"})
	assert.Equal(t, "x\nx\n", line1(t, a)+line1(t, b))
	send(registry.Msg{"reset": true})
	for _, r := range []*bufio.Reader{a, b} {
		rest, err := io.ReadAll(r)
		require.NoError(t, err)
		assert.Empty(t, rest)
	}
	send(registry.Msg{"payload": "nobody is there"})
	_ = otherConn.SetReadDeadline(time.Now().Add(20 * time.Millisecond))
	_, err := other.Peek(1)
	assert.Error(t, err, "of another flow")
}

func portOf(config map[string]any) string {
	return strconv.Itoa(int(config["port"].(float64)))
}
