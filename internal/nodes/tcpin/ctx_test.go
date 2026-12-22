package tcpin

import (
	"bytes"
	"context"
	"errors"
	"net"
	"os"
	"strconv"
	"testing"
	"time"

	"github.com/GrimbiXcode/Go-RED/internal/nodes/nodetest"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// In client mode the outgoing dial is bound to the flow context: with a
// context that is already cancelled, Start must return promptly with an
// error wrapping context.Canceled instead of connecting.
func TestNode_Start_ClientMode_CancelledContext_ReturnsPromptly(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	defer ln.Close()
	port := ln.Addr().(*net.TCPAddr).Port

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	n := &Node{Host: "127.0.0.1", Port: port, Server: false, Datatype: "utf8"}
	done := make(chan error, 1)
	go func() {
		done <- n.Start(ctx, failOutput{t})
	}()

	select {
	case err := <-done:
		require.Error(t, err)
		assert.True(t, errors.Is(err, context.Canceled), "error should wrap context.Canceled, got: %v", err)
	case <-time.After(time.Second):
		t.Fatal("Start did not return within 1s for an already-cancelled context")
	}

	// Sanity: the listener really was reachable, so the early return was
	// due to the context, not a dial failure.
	conn, err := net.Dial("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
	require.NoError(t, err)
	conn.Close()
}

// failOutput fails the test for every message sent.
type failOutput struct{ t *testing.T }

func (f failOutput) Send(int, registry.Msg) { f.t.Error("nothing should be sent") }

// While the flow is full the node stops reading; cancelling frees it.
func TestNode_FullFlowStopsReading(t *testing.T) {
	flow := nodetest.NewFullFlow()
	n := &Node{Server: true, Port: freePort(t), Datatype: "utf8", SplitLines: true}
	stop := nodetest.Start(t, n, nil, flow)
	var conn net.Conn
	require.Eventually(t, func() bool {
		var err error
		conn, err = net.Dial("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(n.Port)))
		return err == nil
	}, time.Second, 5*time.Millisecond)
	defer conn.Close()

	// More than the socket buffers hold: the writer has to wait too.
	line := append(bytes.Repeat([]byte("x"), 1023), '\n')
	_ = conn.SetWriteDeadline(time.Now().Add(300 * time.Millisecond))
	var err error
	for i := 0; i < 64<<10 && err == nil; i++ {
		_, err = conn.Write(line)
	}
	assert.ErrorIs(t, err, os.ErrDeadlineExceeded)
	assert.Zero(t, flow.Len())
	stop()
}
