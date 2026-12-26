package tcpout

import (
	"net"
	"testing"
	"time"

	"github.com/GrimbiXcode/Go-RED/internal/nodes/nodetest"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestNode_Validate(t *testing.T) {
	assert.Error(t, (&Node{}).Validate())
	assert.Error(t, (&Node{Mode: ModeClient, Host: "localhost"}).Validate())
	assert.NoError(t, (&Node{Mode: ModeClient, Host: "localhost", Port: 1234}).Validate())
	assert.NoError(t, (&Node{}).SetConfig(map[string]any{"mode": "reply"}))
	assert.Error(t, (&Node{}).SetConfig(map[string]any{"mode": "x", "host": "localhost", "port": 1.0}))
}

func TestNode_SetConfig(t *testing.T) {
	n := &Node{}
	require.NoError(t, n.SetConfig(map[string]interface{}{"host": "example.com", "port": float64(1234)}))
	assert.Equal(t, "example.com", n.Host)
	assert.Equal(t, 1234, n.Port)
}

func TestNode_Receive_WritesPayload(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	defer ln.Close()
	port := ln.Addr().(*net.TCPAddr).Port

	received := make(chan []byte, 1)
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		buf := make([]byte, 1024)
		n, _ := conn.Read(buf)
		received <- buf[:n]
	}()

	n := &Node{Mode: ModeClient, Host: "127.0.0.1", Port: port}
	out, err := nodetest.Single(t, nil, n, registry.Msg{"payload": "hello"})
	require.NoError(t, err)
	assert.Equal(t, "hello", out["payload"])

	select {
	case data := <-received:
		assert.Equal(t, "hello", string(data))
	case <-time.After(2 * time.Second):
		t.Fatal("server never received the data")
	}
}

func TestNode_Receive_ConnectionRefused_Errors(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	port := ln.Addr().(*net.TCPAddr).Port
	require.NoError(t, ln.Close())

	n := &Node{Mode: ModeClient, Host: "127.0.0.1", Port: port}
	_, err = nodetest.Single(t, nil, n, registry.Msg{"payload": "x"})
	assert.Error(t, err)
}
