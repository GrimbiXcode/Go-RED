package kafka

import (
	"context"
	"net"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/GrimbiXcode/Go-RED/internal/nodes/nodetest"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

// silent is a broker that takes connections and says nothing.
func silent(t *testing.T) string {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { _ = l.Close() })
	go func() {
		for {
			conn, err := l.Accept()
			if err != nil {
				return
			}
			t.Cleanup(func() { _ = conn.Close() })
		}
	}()
	return l.Addr().String()
}

func TestOut_Stop(t *testing.T) {
	for name, address := range map[string]string{"silent": silent(t), "away": "127.0.0.1:1"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			c := cluster(t, []string{address}, map[string]any{"timeoutMs": 60000.0})
			n := &Out{}
			require.NoError(t, n.SetConfig(map[string]any{"cluster": "c", "topic": "one"}))
			ctx, cancel := context.WithCancel(nodetest.Context(nodetest.Runtime(&nodetest.Recorder{}, registry.RuntimeOptions{GetNode: nodes(c)})))
			time.AfterFunc(200*time.Millisecond, cancel)
			begin := time.Now()
			err := n.Receive(ctx, registry.Msg{"payload": "x"}, &nodetest.Recorder{})
			assert.ErrorIs(t, err, context.Canceled)
			require.NoError(t, c.Close())
			assert.Less(t, time.Since(begin), 2*time.Second)
		})
	}
}

// A broker that does not answer is an error after the time limit.
func TestOut_Silent(t *testing.T) {
	begin := time.Now()
	_, err := write(t, cluster(t, []string{silent(t)}, nil), map[string]any{}, registry.Msg{"payload": "x", "topic": "one"})
	assert.Error(t, err)
	assert.Less(t, time.Since(begin), 15*time.Second)
	t.Log(time.Since(begin), err)
}

func TestIn_Stop(t *testing.T) {
	k := fake(t)
	for name, address := range map[string]string{"silent": silent(t), "away": "127.0.0.1:1", "there": k.ListenAddrs()[0]} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := &flow{cluster: cluster(t, []string{address}, nil)}
			stop := f.run(t, map[string]any{"topics": list("one")})
			time.Sleep(300 * time.Millisecond)
			begin := time.Now()
			stop()
			assert.Less(t, time.Since(begin), leaveWait+3*time.Second)
			t.Log(time.Since(begin))
		})
	}
}
