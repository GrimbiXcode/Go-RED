package filein

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/GrimbiXcode/Go-RED/internal/nodes/nodetest"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

func reading(t *testing.T, config map[string]any, content string) (*Node, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "data")
	require.NoError(t, os.WriteFile(path, []byte(content), 0o600))
	config["filename"] = map[string]any{"type": "str", "value": path}
	n := &Node{}
	require.NoError(t, n.SetConfig(config))
	return n, path
}

func TestPieces(t *testing.T) {
	for _, tt := range []struct {
		content string
		size    float64
		want    []any
	}{
		{"abcdefg", 3, []any{"abc", "def", "g"}},
		{"abcdef", 3, []any{"abc", "def"}},
		{"ab", 3, []any{"ab"}},
		{"", 3, []any{""}},
	} {
		n, path := reading(t, map[string]any{"format": "stream", "chunkSize": tt.size}, tt.content)
		rec, err := nodetest.Run(context.Background(), n, registry.Msg{"topic": "t", "other": 1.0})
		require.NoError(t, err)
		got := []any{}
		for i, s := range rec.All() {
			got = append(got, string(s.Msg["payload"].([]byte)))
			parts := s.Msg["parts"].(map[string]any)
			assert.Equal(t, float64(i), parts["index"])
			assert.Equal(t, float64(len(tt.want)), parts["count"])
			assert.Equal(t, "buffer", parts["type"])
			assert.Equal(t, path, s.Msg["filename"])
			assert.Equal(t, "t", s.Msg["topic"])
			assert.NotContains(t, s.Msg, "other")
		}
		assert.Equal(t, tt.want, got)
	}
	assert.Error(t, (&Node{}).SetConfig(map[string]any{"format": "stream", "chunkSize": 0.0}))
}

// The same as strings.Split, which these lines were made with once.
func TestLinesAreThoseBetweenTheLineBreaks(t *testing.T) {
	for _, content := range []string{"", "\n", "a", "a\n", "a\r\nb", "\n\na\n", strings.Repeat("x", 200_000) + "\n" + strings.Repeat("y\n", 50_000)} {
		n, _ := reading(t, map[string]any{"format": "lines"}, content)
		rec, err := nodetest.Run(context.Background(), n, registry.Msg{})
		require.NoError(t, err)
		want := strings.Split(content, "\n")
		all := rec.All()
		require.Len(t, all, len(want))
		for i, s := range all {
			if s.Msg["payload"] != want[i] || s.Msg["parts"].(map[string]any)["count"] != float64(len(want)) {
				t.Fatalf("line %d is %.40q", i, s.Msg["payload"])
			}
		}
	}
}

// waitingFlow has room for a few messages at a time.
type waitingFlow struct {
	room chan struct{}
	sent atomic.Int64
	msgs chan registry.Msg
}

func (f *waitingFlow) Send(int, registry.Msg) { panic("Send does not wait") }
func (f *waitingFlow) SendWait(ctx context.Context, _ int, msg registry.Msg) error {
	select {
	case <-f.room:
		f.sent.Add(1)
		f.msgs <- msg
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// deferred is the context of a message with what became of it.
func deferred() (context.Context, chan error) {
	done := make(chan error, 1)
	return registry.WithExecution(context.Background(), registry.Execution{Defer: func() func(error) {
		return func(err error) { done <- err }
	}}), done
}

func running(t *testing.T, n *Node) (*waitingFlow, func()) {
	out := &waitingFlow{room: make(chan struct{}, 100), msgs: make(chan registry.Msg, 100)}
	stop := nodetest.Start(t, n, nil, out)
	require.Eventually(t, func() bool {
		n.jobs.mu.Lock()
		defer n.jobs.mu.Unlock()
		return n.jobs.running
	}, time.Second, time.Millisecond)
	return out, stop
}

func TestReadsAsFastAsTheFlow(t *testing.T) {
	n, path := reading(t, map[string]any{"format": "lines"}, "a\nb\nc")
	out, stop := running(t, n)
	first, firstDone := deferred()
	second, secondDone := deferred()
	require.NoError(t, n.Receive(first, registry.Msg{"topic": 1.0}, nil))
	require.NoError(t, n.Receive(second, registry.Msg{"topic": 2.0}, nil))

	out.room <- struct{}{}
	assert.Equal(t, "a", (<-out.msgs)["payload"])
	// What comes now is not part of it.
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
	require.NoError(t, err)
	_, err = f.WriteString("\nd")
	require.NoError(t, err)
	require.NoError(t, f.Close())
	time.Sleep(20 * time.Millisecond)
	assert.EqualValues(t, 1, out.sent.Load())
	assert.Empty(t, firstDone)

	for range 6 {
		out.room <- struct{}{}
	}
	var got []string
	for range 6 {
		msg := <-out.msgs
		got = append(got, fmt.Sprint(msg["topic"], msg["payload"]))
	}
	assert.Equal(t, []string{"1b", "1c", "2a", "2b", "2c", "2d"}, got, "one file after the other")
	assert.NoError(t, <-firstDone)
	assert.NoError(t, <-secondDone)
	stop()
}

func TestStopsWhileTheFlowIsFull(t *testing.T) {
	n, _ := reading(t, map[string]any{"format": "stream", "chunkSize": 1.0}, "abc")
	_, stop := running(t, n)
	first, firstDone := deferred()
	second, secondDone := deferred()
	require.NoError(t, n.Receive(first, registry.Msg{}, nil))
	require.NoError(t, n.Receive(second, registry.Msg{}, nil))
	time.Sleep(10 * time.Millisecond)
	stop()
	assert.ErrorIs(t, <-firstDone, context.Canceled)
	assert.ErrorIs(t, <-secondDone, context.Canceled)
}

func TestErrorsOfTheWorker(t *testing.T) {
	n, path := reading(t, map[string]any{"format": "lines"}, "a\nb\nc")
	out, stop := running(t, n)
	defer stop()
	ctx, done := deferred()
	require.NoError(t, n.Receive(ctx, registry.Msg{}, nil))
	out.room <- struct{}{}
	<-out.msgs
	require.NoError(t, os.Remove(path))
	ctx, missing := deferred()
	require.NoError(t, n.Receive(ctx, registry.Msg{}, nil))
	for range 2 {
		out.room <- struct{}{}
	}
	assert.NoError(t, <-done)
	assert.True(t, errors.Is(<-missing, os.ErrNotExist))
}

func TestFileThatGetsShorter(t *testing.T) {
	n, path := reading(t, map[string]any{"format": "stream", "chunkSize": 2.0}, "abcdef")
	err := n.readPieces(context.Background(), job{path: path, input: registry.Msg{}}, func(registry.Msg) error { return os.Truncate(path, 3) })
	assert.ErrorIs(t, err, ErrChanged)
}

func TestTooManyFilesWait(t *testing.T) {
	n, _ := reading(t, map[string]any{"format": "lines"}, "a")
	n.jobs.open()
	n.jobs.waiting = make([]job, maxWaiting)
	assert.ErrorIs(t, n.Receive(context.Background(), registry.Msg{}, nil), errTooMany)
}
