package tcprequest

import (
	"bufio"
	"context"
	"fmt"
	"net"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/GrimbiXcode/Go-RED/internal/nodes/nodetest"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

// device answers every line it gets with what answer writes, and counts the
// connections. It ends a connection when answer returns false.
func device(t *testing.T, config map[string]any, answer func(conn net.Conn, line string) bool) (*Node, *atomic.Int64) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { _ = ln.Close() })
	count := &atomic.Int64{}
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			count.Add(1)
			go func() {
				defer conn.Close()
				for lines := bufio.NewScanner(conn); lines.Scan(); {
					if !answer(conn, lines.Text()) {
						return
					}
				}
			}()
		}
	}()
	config["host"], config["port"], config["datatype"] = "127.0.0.1", float64(ln.Addr().(*net.TCPAddr).Port), "utf8"
	if config["timeoutMs"] == nil {
		config["timeoutMs"] = 2000.0
	}
	n := &Node{}
	require.NoError(t, n.SetConfig(config))
	t.Cleanup(func() { _ = n.Close() })
	return n, count
}

func ask(n *Node, payload string) (any, error) {
	rec, err := nodetest.Run(context.Background(), n, registry.Msg{"payload": payload + "\n"})
	if err != nil {
		return nil, err
	}
	return rec.Last()["payload"], nil
}

func TestUntil(t *testing.T) {
	for _, tt := range []struct {
		name          string
		config        map[string]any
		answer        []string
		want, wantErr string
	}{
		{"line", map[string]any{"until": "line"}, []string{"o", "k\r\nmore"}, "ok", ""},
		{"line that stays", map[string]any{"until": "line", "keepDelimiter": true}, []string{"ok\r\n"}, "ok\r\n", ""},
		{"delimiter", map[string]any{"until": "delimiter", "delimiter": `\x03`}, []string{"\x02a\nb\x03"}, "\x02a\nb", ""},
		{"length", map[string]any{"until": "length", "length": 4.0}, []string{"ab", "cdef"}, "abcd", ""},
		{"time", map[string]any{"until": "time", "waitMs": 100.0}, []string{"ab", "cd"}, "abcd", ""},
		{"closed early", map[string]any{"until": "line"}, []string{"ab", "close"}, "", "ended before the reply was complete (2 bytes)"},
		{"closed early, by length", map[string]any{"until": "length", "length": 4.0}, []string{"ab", "close"}, "", "ended after 2 of 4 bytes"},
		{"closed within the time", map[string]any{"until": "time", "waitMs": 1000.0}, []string{"ab", "close"}, "ab", ""},
		{"no reply", map[string]any{"until": "time"}, []string{"close"}, "", "without a reply"},
		{"no end", map[string]any{"until": "line", "timeoutMs": 50.0}, []string{"ab"}, "", "timeout"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			n, _ := device(t, tt.config, func(conn net.Conn, _ string) bool {
				for _, s := range tt.answer {
					if s == "close" {
						return false
					}
					_, _ = conn.Write([]byte(s))
					time.Sleep(5 * time.Millisecond)
				}
				return true
			})
			got, err := ask(n, "x")
			if tt.wantErr != "" {
				assert.ErrorContains(t, err, tt.wantErr)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tt.want, got)
		})
	}
	for _, config := range []map[string]any{{"until": "x"}, {"until": "delimiter"}, {"until": "length"}, {"until": "time", "waitMs": 0.0}} {
		config["host"], config["port"] = "x", 1.0
		assert.Error(t, (&Node{}).SetConfig(config), "%v", config)
	}
}

func TestKeepOpen(t *testing.T) {
	var busy atomic.Int64
	n, connections := device(t, map[string]any{"until": "line", "keepOpen": true}, func(conn net.Conn, line string) bool {
		if busy.Add(1) > 1 {
			line = "two at once"
		}
		time.Sleep(2 * time.Millisecond)
		busy.Add(-1)
		_, _ = fmt.Fprintf(conn, "%s!\nunasked", line)
		return true
	})
	var all sync.WaitGroup
	for i := range 10 {
		all.Go(func() {
			got, err := ask(n, fmt.Sprint(i))
			assert.NoError(t, err)
			assert.Equal(t, fmt.Sprint(i, "!"), got, "its own answer")
		})
	}
	all.Wait()
	assert.EqualValues(t, 1, connections.Load())
	require.NoError(t, n.Close())
	_, err := ask(n, "x")
	assert.ErrorIs(t, err, errStopped)
}

func TestKeepOpen_ConnectsAgain(t *testing.T) {
	n, connections := device(t, map[string]any{"until": "line", "keepOpen": true, "timeoutMs": 60.0}, func(conn net.Conn, line string) bool {
		if line == "late" {
			time.Sleep(80 * time.Millisecond)
		}
		_, _ = conn.Write([]byte(line + "\n"))
		return !strings.HasPrefix(line, "bye")
	})
	got, err := ask(n, "bye")
	require.NoError(t, err)
	assert.Equal(t, "bye", got)
	time.Sleep(10 * time.Millisecond)
	_, err = ask(n, "late")
	assert.ErrorContains(t, err, "timeout")
	time.Sleep(50 * time.Millisecond)
	got, err = ask(n, "a")
	require.NoError(t, err)
	assert.Equal(t, "a", got, "not the late answer to the request before")
	assert.EqualValues(t, 3, connections.Load())
}
