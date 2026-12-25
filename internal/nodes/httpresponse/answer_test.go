package httpresponse

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/GrimbiXcode/Go-RED/internal/hostguard"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/httpin"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/httpserver"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/nodetest"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

var paths atomic.Int64

// endpoint serves a path with handle as the flow, and returns its address.
func endpoint(t *testing.T, timeoutMs int64, handle func(ctx context.Context, msg registry.Msg)) (address string, stop func()) {
	t.Helper()
	path := fmt.Sprintf("/answer/%d", paths.Add(1))
	listening := make(chan struct{})
	rt := nodetest.Runtime(&nodetest.Recorder{}, registry.RuntimeOptions{Status: func(registry.Status) { close(listening) }})
	in := &httpin.Node{Method: "GET", Path: path, ResponseTimeoutMs: timeoutMs}
	stop = nodetest.Start(t, in, rt, outputFunc(func(_ int, msg registry.Msg) { go handle(context.Background(), msg) }))
	<-listening
	return "http://" + strings.Replace(httpserver.DefaultAddr(), "0.0.0.0", "127.0.0.1", 1) + path, stop
}

func configured(t *testing.T, config map[string]any) *Node {
	t.Helper()
	n := &Node{}
	require.NoError(t, n.SetConfig(config))
	return n
}

var discard = outputFunc(func(int, registry.Msg) {})

// answers serves one node; change prepares the message.
func answers(t *testing.T, config map[string]any, change func(registry.Msg)) string {
	n := configured(t, config)
	address, _ := endpoint(t, 2000, func(ctx context.Context, msg registry.Msg) {
		change(msg)
		if err := n.Receive(ctx, msg, discard); err != nil {
			msg["statusCode"], msg["payload"], msg["headers"], msg["cookies"] = 599.0, err.Error(), nil, nil
			_ = (&Node{}).Receive(ctx, msg, discard) // as a catch node would
		}
	})
	return address
}

func get(t *testing.T, address string, headers ...string) (*http.Response, string) {
	t.Helper()
	req, err := http.NewRequest(http.MethodGet, address, nil)
	require.NoError(t, err)
	for i := 0; i < len(headers); i += 2 {
		req.Header.Set(headers[i], headers[i+1])
	}
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	return resp, string(body)
}

func TestHeaders(t *testing.T) {
	address := answers(t, map[string]any{"headers": map[string]any{"x-plant": "north", "content-type": "text/csv"}}, func(msg registry.Msg) {
		msg["payload"] = "a;b"
		msg["headers"] = map[string]any{
			"X-Plant": "south", "Link": []any{"<a>", "<b>"}, "x-count": 3.0, "x-none": nil,
			// These come from the answer to an http request.
			"content-length": "9999", "transfer-encoding": "chunked", "connection": "close",
		}
	})
	resp, body := get(t, address)
	assert.Equal(t, "a;b", body)
	assert.Equal(t, []string{"north"}, resp.Header.Values("X-Plant"), "the node wins")
	assert.Equal(t, []string{"text/csv"}, resp.Header.Values("Content-Type"))
	assert.Equal(t, []string{"<a>", "<b>"}, resp.Header.Values("Link"))
	assert.Equal(t, "3", resp.Header.Get("X-Count"))
	assert.NotContains(t, resp.Header, "X-None")
	assert.EqualValues(t, 3, resp.ContentLength)
	assert.False(t, resp.Close)
}

func TestHeadersThatCannotBeSent(t *testing.T) {
	for name, headers := range map[string]map[string]any{
		"a line break": {"X-A": "1\r\nSet-Cookie: a=b"}, "a bad name": {"X A": "1"}, "an object": {"X-A": map[string]any{}},
	} {
		t.Run(name, func(t *testing.T) {
			resp, body := get(t, answers(t, nil, func(msg registry.Msg) { msg["headers"] = headers }))
			assert.Equal(t, 599, resp.StatusCode, body)
			assert.Empty(t, resp.Cookies())
		})
	}
	assert.Error(t, (&Node{}).SetConfig(map[string]any{"headers": map[string]any{"X A": "1"}}))
}

func TestStatus(t *testing.T) {
	for _, code := range []any{5.0, 101.0, 700.0, "abc"} {
		resp, _ := get(t, answers(t, nil, func(msg registry.Msg) { msg["statusCode"] = code }))
		assert.Equal(t, 599, resp.StatusCode, "%v is no status", code)
	}
	resp, _ := get(t, answers(t, nil, func(msg registry.Msg) { msg["statusCode"] = "404" }))
	assert.Equal(t, 404, resp.StatusCode)
	resp, body := get(t, answers(t, nil, func(msg registry.Msg) { msg["statusCode"] = 204.0 }))
	assert.Equal(t, 204, resp.StatusCode)
	assert.Empty(t, body)
	assert.Error(t, (&Node{}).SetConfig(map[string]any{"statusCode": 50.0}))
}

func TestProtection(t *testing.T) {
	change := func(msg registry.Msg) { msg["payload"] = "<b>" }
	resp, _ := get(t, answers(t, nil, change))
	assert.Equal(t, "nosniff", resp.Header.Get("X-Content-Type-Options"), "from the start")
	assert.Empty(t, resp.Header.Get("Content-Security-Policy"))

	resp, _ = get(t, answers(t, map[string]any{"protection": "data"}, change))
	assert.Equal(t, "no-store", resp.Header.Get("Cache-Control"))
	assert.Contains(t, resp.Header.Get("Content-Security-Policy"), "default-src 'none'")

	resp, _ = get(t, answers(t, map[string]any{"protection": "page", "headers": map[string]any{"X-Frame-Options": "DENY"}}, change))
	assert.Equal(t, []string{"DENY"}, resp.Header.Values("X-Frame-Options"))

	resp, _ = get(t, answers(t, map[string]any{"protection": "off"}, change))
	assert.NotContains(t, resp.Header, "X-Content-Type-Options")
}

func TestCookies(t *testing.T) {
	address := answers(t, map[string]any{"cookies": []any{
		map[string]any{"name": "session", "value": map[string]any{"type": "msg", "value": "id"}, "days": 2.0},
		map[string]any{"name": "gone", "value": map[string]any{"type": "msg", "value": "missing"}},
		map[string]any{"name": "theme", "value": map[string]any{"type": "str", "value": "dark"}, "scripts": true},
	}}, func(msg registry.Msg) {
		msg["payload"] = msg["req"].(map[string]any)["cookies"]
		msg["id"] = "ä; b"
		msg["cookies"] = map[string]any{
			"session": "of the message", "plain": "x", "old": nil,
			"full": map[string]any{"value": 7.0, "path": "/app", "maxAge": 5000.0, "httpOnly": false, "sameSite": "strict", "secure": true},
		}
	})
	resp, body := get(t, address, "Cookie", "session=%C3%A4%3B%20b; raw=100%")
	assert.JSONEq(t, `{"session":"ä; b","raw":"100%"}`, body)
	cookies := map[string]*http.Cookie{}
	for _, c := range resp.Cookies() {
		assert.NotContains(t, cookies, c.Name, "set twice")
		cookies[c.Name] = c
	}
	require.Len(t, cookies, 6)
	assert.Equal(t, "session=%C3%A4%3B%20b; Path=/; Max-Age=172800; HttpOnly; SameSite=Lax", cookies["session"].Raw)
	assert.Equal(t, -1, cookies["gone"].MaxAge)
	assert.Equal(t, -1, cookies["old"].MaxAge)
	assert.False(t, cookies["theme"].HttpOnly)
	assert.Zero(t, cookies["theme"].MaxAge)
	assert.True(t, cookies["plain"].HttpOnly)
	assert.Equal(t, "full=7; Path=/app; Max-Age=5; Secure; SameSite=Strict", cookies["full"].Raw)

	for name, bad := range map[string]any{"a b": "1", "x": map[string]any{"value": "1", "sameSite": "maybe"}, "y": map[string]any{"value": "1", "path": "/;x"}} {
		resp, body := get(t, answers(t, nil, func(msg registry.Msg) { msg["cookies"] = map[string]any{name: bad} }))
		assert.Equal(t, 599, resp.StatusCode, body)
	}
}

func TestDownload(t *testing.T) {
	address := answers(t, map[string]any{"saveAs": map[string]any{"type": "msg", "value": "name"}}, func(msg registry.Msg) {
		msg["payload"], msg["name"] = "x", "Zähler \"1\".csv"
	})
	resp, _ := get(t, address)
	assert.Equal(t, `attachment; filename*=utf-8''Z%C3%A4hler%20%221%22.csv`, resp.Header.Get("Content-Disposition"))
}

func releaseFiles(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	before, err := hostguard.SetPolicy(hostguard.Policy{Files: []string{dir}})
	require.NoError(t, err)
	t.Cleanup(func() { _, _ = hostguard.SetPolicy(before) })
	for name, text := range map[string]string{
		"public/a.css": "body{}", "public/index.html": "<p>start", "public/docs/index.html": "<p>docs", "public/.env": "hidden",
		"public/.git/config": "hidden", "private.txt": "private",
	} {
		require.NoError(t, os.MkdirAll(filepath.Dir(filepath.Join(dir, name)), 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(dir, name), []byte(text), 0o644))
	}
	return dir
}

func TestFolder(t *testing.T) {
	dir := releaseFiles(t)
	require.NoError(t, os.Symlink("/etc/hostname", filepath.Join(dir, "public/link")))
	config := map[string]any{"send": "file", "folder": "public", "file": map[string]any{"type": "msg", "value": "name"}}
	for name, want := range map[string]string{
		"a.css": "body{}", "/a.css": "body{}", "": "<p>start", "docs/": "<p>docs",
		"docs": "404", "no.css": "404", "../private.txt": "404", "docs/../../private.txt": "404", `..\private.txt`: "404",
		".env": "404", ".git/config": "404", "a\x00b": "404", "docs//index.html": "404",
		"link": "500",
	} {
		resp, body := get(t, answers(t, config, func(msg registry.Msg) { msg["name"] = name }))
		if want == "404" || want == "500" {
			assert.Equal(t, want, fmt.Sprint(resp.StatusCode), "%q gave %q", name, body)
			continue
		}
		assert.Equal(t, 200, resp.StatusCode, "%q", name)
		assert.Equal(t, want, body, "%q", name)
	}
	resp, _ := get(t, answers(t, config, func(msg registry.Msg) { msg["name"] = "a.css" }))
	assert.Equal(t, "text/css; charset=utf-8", resp.Header.Get("Content-Type"))
	assert.Equal(t, "nosniff", resp.Header.Get("X-Content-Type-Options"))
}

func TestFile(t *testing.T) {
	dir := releaseFiles(t)
	large := strings.Repeat("0123456789", 300_000)
	require.NoError(t, os.WriteFile(filepath.Join(dir, "large.bin"), []byte(large), 0o644))
	address := answers(t, map[string]any{"send": "file"}, func(msg registry.Msg) { msg["filename"] = "large.bin" })

	resp, body := get(t, address)
	assert.True(t, body == large)
	assert.EqualValues(t, len(large), resp.ContentLength)

	resp, body = get(t, address, "Range", "bytes=10-14")
	assert.Equal(t, http.StatusPartialContent, resp.StatusCode)
	assert.Equal(t, "01234", body)

	resp, _ = get(t, address, "If-Modified-Since", resp.Header.Get("Last-Modified"))
	assert.Equal(t, http.StatusNotModified, resp.StatusCode)

	resp, body = get(t, answers(t, map[string]any{"send": "file", "statusCode": 410.0, "file": map[string]any{"type": "str", "value": "private.txt"}}, func(registry.Msg) {}))
	assert.Equal(t, 410, resp.StatusCode)
	assert.Equal(t, "private", body)

	n := configured(t, map[string]any{"send": "file"})
	failed := make(chan error, 1)
	address, _ = endpoint(t, 2000, func(ctx context.Context, msg registry.Msg) {
		msg["filename"] = "/etc/passwd"
		failed <- n.Receive(ctx, msg, discard)
	})
	resp, body = get(t, address)
	assert.Equal(t, 500, resp.StatusCode)
	assert.NotContains(t, body, "passwd")
	assert.ErrorIs(t, <-failed, hostguard.ErrFileNotReleased)
}

func TestPieces(t *testing.T) {
	n := configured(t, map[string]any{"send": "stream"})
	next := make(chan struct{})
	address, _ := endpoint(t, 2000, func(ctx context.Context, msg registry.Msg) {
		for i := range 3 {
			piece := registry.CloneMsg(msg)
			piece["payload"] = map[string]any{"row": float64(i)}
			piece["parts"] = map[string]any{"index": float64(i), "count": 3.0}
			assert.NoError(t, n.Receive(ctx, piece, discard))
			if i == 0 {
				<-next
			}
		}
	})
	resp, err := http.Get(address)
	require.NoError(t, err)
	defer resp.Body.Close()
	assert.Equal(t, "application/x-ndjson", resp.Header.Get("Content-Type"))
	lines := bufio.NewReader(resp.Body)
	line, err := lines.ReadString('\n')
	require.NoError(t, err)
	assert.Equal(t, `{"row":0}`+"\n", line, "there before the next piece exists")
	close(next)
	rest, err := io.ReadAll(lines)
	require.NoError(t, err)
	assert.Equal(t, "{\"row\":1}\n{\"row\":2}\n", string(rest))
	assert.Eventually(t, func() bool { return len(n.events.all()) == 0 }, time.Second, time.Millisecond)
}

func TestPiecesEndWithComplete(t *testing.T) {
	n := configured(t, map[string]any{"send": "stream"})
	_, body := get(t, first(endpoint(t, 2000, func(ctx context.Context, msg registry.Msg) {
		for _, m := range []registry.Msg{{"payload": "a"}, {"payload": "b"}, {"payload": nil, "complete": true}, {"payload": "too late"}} {
			m[httpin.KeyResponseHandle] = msg[httpin.KeyResponseHandle]
			assert.NoError(t, n.Receive(ctx, m, discard))
		}
	})))
	assert.Equal(t, "ab", body)
}

func first(address string, _ func()) string { return address }

// The client must be able to tell a part from the whole.
func TestPiecesThatStopAreNoCompleteAnswer(t *testing.T) {
	for name, stops := range map[string]bool{"a pause that is too long": false, "the flow stops": true} {
		t.Run(name, func(t *testing.T) {
			n := configured(t, map[string]any{"send": "stream"})
			address, stop := endpoint(t, 100, func(ctx context.Context, msg registry.Msg) {
				msg["payload"] = "part"
				_ = n.Receive(ctx, msg, discard)
			})
			resp, err := http.Get(address)
			require.NoError(t, err)
			defer resp.Body.Close()
			if stops {
				stop()
			}
			body, err := io.ReadAll(resp.Body)
			assert.Equal(t, "part", string(body))
			assert.ErrorIs(t, err, io.ErrUnexpectedEOF)
		})
	}
}

// subscribe connects a client to an event stream; events come one by one.
func subscribe(t *testing.T, address string) (events <-chan string, leave func()) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	assert.Equal(t, "text/event-stream", resp.Header.Get("Content-Type"))
	out := make(chan string, 100)
	go func() {
		defer close(out)
		defer resp.Body.Close()
		event := ""
		for lines := bufio.NewScanner(resp.Body); lines.Scan(); {
			if lines.Text() == "" {
				out <- event
				event = ""
				continue
			}
			event += lines.Text() + "|"
		}
	}()
	return out, cancel
}

func receive(t *testing.T, events <-chan string) string {
	t.Helper()
	select {
	case e, ok := <-events:
		if !ok {
			return "end"
		}
		return e
	case <-time.After(2 * time.Second):
		t.Fatal("no event came")
		return ""
	}
}

func TestEvents(t *testing.T) {
	n := configured(t, map[string]any{"send": "events"})
	requests := make(chan registry.Msg, 2)
	address, stop := endpoint(t, 100, func(ctx context.Context, msg registry.Msg) {
		assert.NoError(t, n.Receive(ctx, msg, discard))
		requests <- msg
	})
	ctx := context.Background()
	require.NoError(t, n.Receive(ctx, registry.Msg{"payload": "nobody is there"}, discard))
	one, leave := subscribe(t, address)
	ofOne := <-requests
	two, _ := subscribe(t, address)
	<-requests
	require.Eventually(t, func() bool { return len(n.events.all()) == 2 }, time.Second, time.Millisecond)
	time.Sleep(150 * time.Millisecond) // longer than the response timeout

	require.NoError(t, n.Receive(ctx, registry.Msg{"payload": map[string]any{"t": 21.5}, "event": "temperature", "eventId": 7.0}, discard))
	require.NoError(t, n.Receive(ctx, registry.Msg{"payload": "two\r\nlines"}, discard))
	for _, events := range []<-chan string{one, two} {
		assert.Equal(t, `event: temperature|id: 7|data: {"t":21.5}|`, receive(t, events))
		assert.Equal(t, `data: two|data: lines|`, receive(t, events))
	}
	ofOne["payload"] = "only for you"
	require.NoError(t, n.Receive(ctx, ofOne, discard))
	assert.Equal(t, "data: only for you|", receive(t, one))
	assert.Error(t, n.Receive(ctx, registry.Msg{"payload": 1.0, "event": "a\ndata: b"}, discard))

	leave()
	require.Eventually(t, func() bool { return len(n.events.all()) == 1 }, time.Second, time.Millisecond)
	require.NoError(t, n.Receive(ctx, registry.Msg{"payload": 2.0}, discard))
	assert.Equal(t, "data: 2|", receive(t, two), "and not what was for the other")
	stop()
	assert.Equal(t, "end", receive(t, two))
}

func TestEventsGreet(t *testing.T) {
	n := configured(t, map[string]any{"send": "events", "sendFirst": true})
	address, _ := endpoint(t, 1000, func(ctx context.Context, msg registry.Msg) {
		msg["payload"] = "now"
		assert.NoError(t, n.Receive(ctx, msg, discard))
	})
	events, _ := subscribe(t, address)
	assert.Equal(t, "data: now|", receive(t, events))
}

// A client that does not read is disconnected and does not hold up others.
func TestEventsForASlowClient(t *testing.T) {
	n := configured(t, map[string]any{"send": "events"})
	address, _ := endpoint(t, 1000, func(ctx context.Context, msg registry.Msg) { assert.NoError(t, n.Receive(ctx, msg, discard)) })
	resp, err := http.Get(address) // never read
	require.NoError(t, err)
	defer resp.Body.Close()
	require.Eventually(t, func() bool { return len(n.events.all()) == 1 }, time.Second, time.Millisecond)
	event := registry.Msg{"payload": strings.Repeat("x", 512<<10)}
	began := time.Now()
	for range 100 {
		require.NoError(t, n.Receive(context.Background(), event, discard))
	}
	assert.Less(t, time.Since(began), 5*time.Second)
	_, err = io.Copy(io.Discard, resp.Body)
	assert.ErrorIs(t, err, io.ErrUnexpectedEOF)
}

func TestSetConfigRefuses(t *testing.T) {
	for _, config := range []map[string]any{
		{"send": "x"}, {"protection": "x"}, {"send": "file", "file": map[string]any{"type": "str", "value": ""}},
		{"cookies": []any{map[string]any{"name": ""}}},
		{"cookies": []any{map[string]any{"name": "a", "value": map[string]any{"type": "str", "value": "b"}, "days": -1.0}}},
	} {
		assert.Error(t, (&Node{}).SetConfig(config), "%v", config)
	}
}
