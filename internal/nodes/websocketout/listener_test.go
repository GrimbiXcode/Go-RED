package websocketout

import (
	"os"
	"strings"
	"testing"
	"time"

	"github.com/GrimbiXcode/Go-RED/internal/nodes/httpauth"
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
	os.Exit(m.Run())
}

func TestNode_Receive_ChoosesTheClient(t *testing.T) {
	profile, l := &httpauth.Node{}, &websocketlistener.Node{}
	require.NoError(t, profile.SetConfig(map[string]interface{}{"method": "basic", "users": "anna:a\nbert:b"}))
	rt := nodetest.Nodes(map[string]registry.Node{"p": profile, "l": l})
	require.NoError(t, l.SetConfig(map[string]interface{}{"path": "/out", "auth": "p"}))
	require.NoError(t, l.Open(rt))
	defer l.Close()
	sessions := make(chan registry.Msg, 1)
	defer l.OnMessage(func(c *websocketlistener.Client, _ []byte, _ bool) { sessions <- c.Msg() })()

	conns := map[string]*websocket.Conn{}
	for name, login := range map[string]string{"anna": "YW5uYTph", "bert": "YmVydDpi"} {
		conn, _, err := websocket.DefaultDialer.Dial("ws://"+strings.Replace(httpserver.DefaultAddr(), "0.0.0.0", "127.0.0.1", 1)+"/out", map[string][]string{"Authorization": {"Basic " + login}})
		require.NoError(t, err)
		defer conn.Close()
		conns[name] = conn
	}
	require.NoError(t, conns["anna"].WriteMessage(websocket.TextMessage, nil))
	fromAnna := <-sessions
	require.Eventually(t, func() bool { return l.Count() == 2 }, 2*time.Second, time.Millisecond)
	gone := registry.CloneValue(map[string]interface{}(fromAnna)).(map[string]interface{})
	gone["_session"].(map[string]interface{})["id"] = "left"
	nameless := registry.CloneValue(map[string]interface{}(fromAnna)).(map[string]interface{})
	delete(nameless["_session"].(map[string]interface{}), "id")

	for name, c := range map[string]struct {
		config map[string]interface{}
		msg    registry.Msg
		to     []string
		err    string
	}{
		"answer":                      {nil, fromAnna, []string{"anna"}, ""},
		"news":                        {nil, registry.Msg{}, []string{"anna", "bert"}, ""},
		"answer to nobody":            {nil, gone, nil, "no longer connected"},
		"answer without an ID":        {nil, nameless, nil, "no longer connected"},
		"sender":                      {map[string]interface{}{"to": "sender"}, fromAnna, []string{"anna"}, ""},
		"no sender":                   {map[string]interface{}{"to": "sender"}, registry.Msg{}, nil, "does not come from a client"},
		"all, though there is one":    {map[string]interface{}{"to": "all"}, fromAnna, []string{"anna", "bert"}, ""},
		"by name":                     {map[string]interface{}{"to": "subject", "subject": map[string]interface{}{"type": "str", "value": "bert"}}, fromAnna, []string{"bert"}, ""},
		"by msg.auth.subject":         {map[string]interface{}{"to": "subject"}, fromAnna, []string{"anna"}, ""},
		"by a name nobody has":        {map[string]interface{}{"to": "subject", "subject": map[string]interface{}{"type": "str", "value": "carl"}}, fromAnna, nil, `"carl"`},
		"by a name that is not there": {map[string]interface{}{"to": "subject"}, registry.Msg{}, nil, "empty"},
	} {
		t.Run(name, func(t *testing.T) {
			n := &Node{}
			config := map[string]interface{}{"server": "l"}
			for k, v := range c.config {
				config[k] = v
			}
			require.NoError(t, n.SetConfig(config))
			c.msg["payload"] = name
			_, err := nodetest.Run(nodetest.Context(rt), n, c.msg)
			if c.err != "" {
				require.ErrorContains(t, err, c.err)
			} else {
				require.NoError(t, err)
			}
			// What reaches everybody afterwards shows who got more.
			require.NoError(t, l.Send([]byte("end"), true))
			for who, conn := range conns {
				var got []string
				for {
					require.NoError(t, conn.SetReadDeadline(time.Now().Add(2*time.Second)))
					_, data, err := conn.ReadMessage()
					require.NoError(t, err)
					if string(data) == "end" {
						break
					}
					got = append(got, string(data))
				}
				if want := contains(c.to, who); want {
					assert.Equal(t, []string{name}, got, who)
				} else {
					assert.Empty(t, got, who)
				}
			}
		})
	}
	assert.Error(t, (&Node{}).SetConfig(map[string]interface{}{"server": "l", "to": "somebody"}))
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}
