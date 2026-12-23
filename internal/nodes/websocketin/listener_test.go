package websocketin

import (
	"os"
	"strings"
	"testing"
	"time"

	"github.com/GrimbiXcode/Go-RED/internal/nodes/httpserver"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/nodetest"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/websocketlistener"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
	"github.com/gorilla/websocket"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestMain(m *testing.M) {
	os.Setenv("GORED_HTTP_NODE_PORT", "0")
	_ = httpserver.SetPolicy(httpserver.Policy{AllowAnonymous: []string{"*"}})
	os.Exit(m.Run())
}

func TestNode_WithAListener(t *testing.T) {
	l := &websocketlistener.Node{}
	require.NoError(t, l.SetConfig(map[string]interface{}{"path": "/in"}))
	require.NoError(t, l.Open(nil))
	defer l.Close()
	dial := func() *websocket.Conn {
		conn, _, err := websocket.DefaultDialer.Dial("ws://"+strings.Replace(httpserver.DefaultAddr(), "0.0.0.0", "127.0.0.1", 1)+"/in", nil)
		require.NoError(t, err)
		return conn
	}
	first := dial()
	defer first.Close()
	require.Eventually(t, func() bool { return l.Count() == 1 }, 2*time.Second, time.Millisecond)

	rt := nodetest.Nodes(map[string]registry.Node{"l": l})
	messages, clients := &nodetest.Recorder{}, &nodetest.Recorder{}
	in, who := &Node{}, &Node{}
	require.NoError(t, in.SetConfig(map[string]interface{}{"server": "l"}))
	require.NoError(t, who.SetConfig(map[string]interface{}{"server": "l", "output": "connections"}))
	stop := nodetest.Start(t, in, rt, messages)
	nodetest.Start(t, who, rt, clients)
	clients.WaitFor(t, 1, 2*time.Second) // the one that was there before

	second := dial()
	clients.WaitFor(t, 2, 2*time.Second)
	require.NoError(t, second.WriteMessage(websocket.TextMessage, []byte("hi")))
	messages.WaitFor(t, 1, 2*time.Second)
	msg := messages.Last()
	assert.Equal(t, "hi", msg["payload"])
	assert.Equal(t, "/in", msg["req"].(map[string]interface{})["url"])
	assert.NotContains(t, msg, "auth", "nobody was asked who they are")
	require.NoError(t, second.WriteMessage(websocket.CloseMessage, websocket.FormatCloseMessage(websocket.CloseNormalClosure, "")))
	defer second.Close()
	got := clients.WaitFor(t, 3, 2*time.Second)

	assert.Equal(t, 1, messages.Len(), "messages only")
	assert.Equal(t, []interface{}{"connected", 1}, []interface{}{got[0].Msg["payload"], got[0].Msg["clients"]})
	assert.Equal(t, []interface{}{"connected", 2}, []interface{}{got[1].Msg["payload"], got[1].Msg["clients"]})
	assert.Equal(t, []interface{}{"disconnected", 1, "closed by the client"}, []interface{}{got[2].Msg["payload"], got[2].Msg["clients"], got[2].Msg["reason"]})
	assert.Equal(t, msg["_session"], got[2].Msg["_session"])

	stop()
	require.NoError(t, first.WriteMessage(websocket.TextMessage, []byte("late")))
	time.Sleep(30 * time.Millisecond)
	assert.Equal(t, 1, messages.Len(), "the listener lives on without the node")
}

func TestNode_ConnectionsNeedAListener(t *testing.T) {
	n := &Node{}
	assert.Error(t, n.SetConfig(map[string]interface{}{"server": "s1", "output": "nonsense"}))
	require.NoError(t, n.SetConfig(map[string]interface{}{"server": "s1", "output": "connections"}))
	rt := runtimeWith(&fakeServer{})
	assert.ErrorContains(t, n.Start(nodetest.Context(rt), &nodetest.Recorder{}), "only a websocket-listener")
}
