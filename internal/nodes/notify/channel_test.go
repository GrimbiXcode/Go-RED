package notify

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/GrimbiXcode/Go-RED/internal/nodes/nodetest"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/notifychannel"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

// withChannel returns a context in which "c" is a channel to url.
func withChannel(t *testing.T, url string) context.Context {
	channel := &notifychannel.Node{}
	require.NoError(t, channel.SetConfig(map[string]any{"kind": "webhook", "url": url}))
	require.NoError(t, channel.Open(registry.NewNodeRuntime(registry.RuntimeOptions{})))
	t.Cleanup(func() { _ = channel.Close() })
	return nodetest.Context(nodetest.Runtime(&nodetest.Recorder{}, registry.RuntimeOptions{GetNode: func(id string) (registry.Node, bool) {
		return channel, id == "c"
	}}))
}

func TestSendsToAChannel(t *testing.T) {
	got := make(chan map[string]any, 10)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		got <- body
		if body["text"] == "bad" {
			w.WriteHeader(http.StatusBadRequest)
		}
	}))
	defer server.Close()
	ctx := withChannel(t, server.URL)
	n := &Node{}
	require.NoError(t, n.SetConfig(map[string]any{"to": "channel", "channel": "c", "title": "Oven", "level": "msg"}))

	alarm := map[string]any{"event": "raised", "level": "alarm"}
	came := time.UnixMilli(1_700_000_000_000)
	queued := registry.WithExecution(ctx, registry.Execution{Entry: &registry.Entry{ID: 1, At: came}})
	_, err := nodetest.Run(queued, n, registry.Msg{"payload": "hot", "topic": "o1", "alarm": alarm, "onCall": map[string]any{"name": "ada", "phone": "1"}})
	require.NoError(t, err)
	body := <-got
	assert.Equal(t, "2023-11-14T22:13:20.000Z", body["time"], "a message from the buffer says from when it is")
	delete(body, "time")
	assert.Equal(t, map[string]any{"title": "Oven", "text": "hot", "topic": "o1", "level": "alarm", "onCall": map[string]any{"name": "ada", "phone": "1"}}, body)

	alarm["event"] = "cleared"
	_, err = nodetest.Run(ctx, n, registry.Msg{"payload": "normal", "alarm": alarm})
	require.NoError(t, err)
	assert.Equal(t, "info", (<-got)["level"])

	_, err = nodetest.Run(ctx, n, registry.Msg{"payload": " "})
	require.NoError(t, err)
	assert.Empty(t, got)
	_, err = nodetest.Run(ctx, n, registry.Msg{"payload": "x", "level": "loud"})
	assert.True(t, registry.IsPermanent(err))
	_, err = nodetest.Run(ctx, n, registry.Msg{"payload": "bad"})
	assert.True(t, registry.IsPermanent(err))

	n.Channel = "gone"
	_, err = nodetest.Run(ctx, n, registry.Msg{"payload": "x"})
	assert.ErrorContains(t, err, "does not exist")
	assert.False(t, registry.IsPermanent(err))
}

func TestStopsWaitingForAChannel(t *testing.T) {
	never := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { <-never }))
	defer server.Close()
	defer close(never)
	ctx, cancel := context.WithCancel(withChannel(t, server.URL))
	n := &Node{}
	require.NoError(t, n.SetConfig(map[string]any{"to": "channel", "channel": "c"}))
	time.AfterFunc(30*time.Millisecond, cancel)
	start := time.Now()
	_, err := nodetest.Run(ctx, n, registry.Msg{"payload": "x"})
	assert.ErrorIs(t, err, context.Canceled)
	assert.Less(t, time.Since(start), time.Second)
}

func TestChannelConfig(t *testing.T) {
	assert.ErrorContains(t, (&Node{}).SetConfig(map[string]any{"to": "channel"}), "choose a channel")
	assert.ErrorContains(t, (&Node{}).SetConfig(map[string]any{"to": "everybody"}), "unknown target")
	meta, err := registry.GetGlobalRegistry().GetMetadata("notify")
	require.NoError(t, err)
	assert.Nil(t, meta.Buffer(map[string]any{"buffer": true}), "a notice on the dashboards has none")
	assert.NotNil(t, meta.Buffer(map[string]any{"buffer": true, "to": "channel"}))
}
