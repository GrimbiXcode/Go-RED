package filetransfer

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/GrimbiXcode/Go-RED/internal/filestore"
	"github.com/GrimbiXcode/Go-RED/internal/filestore/storetest"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/nodetest"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

func sftpServer(t *testing.T, server *storetest.SFTP, change map[string]any) *SFTPServer {
	t.Helper()
	host, port, _ := strings.Cut(server.Address, ":")
	var number float64
	for _, c := range port {
		number = number*10 + float64(c-'0')
	}
	config := map[string]any{"host": host, "port": number, "user": storetest.User, "password": storetest.Password, "hostKeys": []any{server.Fingerprint}, "folder": server.Dir}
	for k, v := range change {
		config[k] = v
	}
	n := &SFTPServer{}
	require.NoError(t, n.SetConfig(config))
	require.NoError(t, n.Open(nil))
	t.Cleanup(func() { _ = n.Close() })
	return n
}

func s3Bucket(t *testing.T, server *storetest.S3) *S3Bucket {
	t.Helper()
	n := &S3Bucket{}
	require.NoError(t, n.SetConfig(map[string]any{"url": server.URL, "bucket": "plant", "accessKey": storetest.User, "secretKey": storetest.Password, "folder": "x"}))
	require.NoError(t, n.Open(nil))
	t.Cleanup(func() { _ = n.Close() })
	return n
}

func only(place registry.Node) func(string) (registry.Node, bool) {
	return func(id string) (registry.Node, bool) { return place, id == "p" }
}

func str(v string) map[string]any { return map[string]any{"type": "str", "value": v} }

// work makes a function that sends a message through a node.
func work(t *testing.T, kind string, place registry.Node) func(config map[string]any, msg registry.Msg) (registry.Msg, error) {
	return func(config map[string]any, msg registry.Msg) (registry.Msg, error) {
		t.Helper()
		n := &Work{kind: kind}
		config["place"] = "p"
		require.NoError(t, n.SetConfig(config))
		rt := nodetest.Runtime(&nodetest.Recorder{}, registry.RuntimeOptions{GetNode: only(place)})
		return nodetest.Single(t, nodetest.Context(rt), n, msg)
	}
}

func testWork(t *testing.T, do func(map[string]any, registry.Msg) (registry.Msg, error)) {
	out, err := do(map[string]any{}, registry.Msg{"payload": "a;ä\n", "filename": "in/a.csv", "topic": "t"})
	require.NoError(t, err)
	assert.Equal(t, registry.Msg{"payload": "a;ä\n", "filename": "in/a.csv", "topic": "t"}, out)
	_, err = do(map[string]any{"filename": str("in/b.csv"), "format": asANSI}, registry.Msg{"payload": "ä€"})
	require.NoError(t, err)
	_, err = do(map[string]any{"filename": str("in/b.csv"), "replace": false}, registry.Msg{"payload": ""})
	assert.ErrorIs(t, err, filestore.ErrExists)
	assert.True(t, registry.IsPermanent(err), "a buffer must not repeat it")
	assert.ErrorContains(t, err, "in/b.csv")
	_, err = do(map[string]any{"filename": str("in/b.csv"), "format": asANSI}, registry.Msg{"payload": "日本"})
	assert.True(t, registry.IsPermanent(err))
	_, err = do(map[string]any{"filename": str("../b.csv")}, registry.Msg{"payload": "x"})
	assert.ErrorIs(t, err, filestore.ErrName)

	out, err = do(map[string]any{"operation": opRead, "filename": str("in/b.csv")}, registry.Msg{})
	require.NoError(t, err)
	assert.Equal(t, registry.Msg{"payload": []byte{0xe4, 0x80}, "filename": "in/b.csv"}, out)
	out, err = do(map[string]any{"operation": opRead, "filename": str("in/b.csv"), "format": asANSI}, registry.Msg{})
	require.NoError(t, err)
	assert.Equal(t, "ä€", out["payload"])
	_, err = do(map[string]any{"operation": opRead, "filename": str("in/b.csv"), "maxMB": 0.000001}, registry.Msg{})
	assert.ErrorIs(t, err, filestore.ErrTooLarge)
	_, err = do(map[string]any{"operation": opRead, "filename": str("none")}, registry.Msg{})
	assert.True(t, registry.IsPermanent(err))

	out, err = do(map[string]any{"operation": opMove, "filename": str("in/b.csv"), "to": str("out/B.CSV")}, registry.Msg{})
	require.NoError(t, err)
	assert.Equal(t, "out/B.CSV", out["filename"])
	out, err = do(map[string]any{"operation": opList, "filename": str(""), "deep": true, "pattern": "b.*"}, registry.Msg{})
	require.NoError(t, err)
	list := out["payload"].([]any)
	require.Len(t, list, 1)
	file := list[0].(map[string]any)
	assert.WithinDuration(t, time.Now(), time.UnixMilli(int64(file["modified"].(float64))), time.Minute)
	delete(file, "modified")
	assert.Equal(t, map[string]any{"filename": "out/B.CSV", "file": "B.CSV", "size": 2.0, "folder": false}, file)
	for range 2 {
		_, err = do(map[string]any{"operation": opRemove, "filename": str("out/B.CSV")}, registry.Msg{})
		require.NoError(t, err)
	}
	out, err = do(map[string]any{"operation": opList, "filename": str("out")}, registry.Msg{})
	require.NoError(t, err)
	assert.Equal(t, []any{}, out["payload"])
}

func TestSFTP(t *testing.T) {
	testWork(t, work(t, kindSFTP, sftpServer(t, storetest.NewSFTP(t), nil)))
}

func TestS3(t *testing.T) {
	do := work(t, kindS3, s3Bucket(t, storetest.NewS3(t, "plant")))
	testWork(t, do)
	out, err := do(map[string]any{"operation": opLink, "filename": str("in/a.csv")}, registry.Msg{})
	require.NoError(t, err)
	assert.Contains(t, out["payload"], "/plant/x/in/a.csv?X-Amz-Algorithm=")
}

func TestLoginProblems(t *testing.T) {
	server := storetest.NewSFTP(t)
	_, err := work(t, kindSFTP, sftpServer(t, server, map[string]any{"hostKeys": nil}))(map[string]any{}, registry.Msg{"filename": "x"})
	assert.ErrorContains(t, err, server.Fingerprint)
	assert.False(t, registry.IsPermanent(err), "somebody can repair it")
	_, err = work(t, kindSFTP, &S3Bucket{})(map[string]any{}, registry.Msg{"filename": "x"})
	assert.ErrorContains(t, err, `the sftp-server "p" does not exist`)
}

func TestConfig(t *testing.T) {
	for want, config := range map[string]map[string]any{
		"sftp-server is required": {},
		"unknown operation":       {"place": "p", "operation": opLink},
		"unknown payload":         {"place": "p", "filename": str("x"), "format": asNone},
		"pattern":                 {"place": "p", "pattern": "[", "filename": str("x")},
		"positive":                {"place": "p", "filename": str("x"), "maxMB": 0.0},
		"the new name":            {"place": "p", "filename": str("x"), "operation": opMove},
	} {
		assert.ErrorContains(t, (&Work{kind: kindSFTP}).SetConfig(config), want)
	}
	assert.ErrorContains(t, (&Work{kind: kindS3}).SetConfig(map[string]any{"place": "p", "operation": opLink, "validMs": 7e8}), "seven days")
	for want, config := range map[string]map[string]any{
		"a s3-bucket is required": {},
		"a second at least":       {"place": "p", "everyMs": 10.0},
		"unknown end":             {"place": "p", "then": "x"},
		"the folder for":          {"place": "p"},
		"another folder":          {"place": "p", "folder": "/in/", "doneFolder": "in"},
		"choose the nodes":        {"place": "p", "then": thenKeep, "confirm": confirmNodes},
		"unknown confirmation":    {"place": "p", "then": thenKeep, "confirm": "x"},
		"negative":                {"place": "p", "then": thenKeep, "attempts": -1.0},
	} {
		assert.ErrorContains(t, (&Incoming{kind: kindS3}).SetConfig(config), want)
	}
	for want, config := range map[string]map[string]any{
		"without sftp://": {"host": "sftp://x", "user": "u"}, "port": {"host": "x", "user": "u", "port": 0.0}, "user": {"host": "x"},
	} {
		assert.ErrorContains(t, (&SFTPServer{}).SetConfig(config), want)
	}
	for want, config := range map[string]map[string]any{
		"http://": {"url": "x"}, "without a login": {"url": "http://a:b@x"}, "name of a bucket": {"bucket": "a/b"},
		"access key": {"bucket": "abc"}, "..": {"bucket": "abc", "accessKey": "a", "secretKey": "b", "folder": "a/.."},
	} {
		assert.ErrorContains(t, (&S3Bucket{}).SetConfig(config), want)
	}
	n := &S3Bucket{}
	require.NoError(t, n.SetConfig(map[string]any{"region": "eu-central-1", "bucket": "abc", "accessKey": "a", "secretKey": "b", "bucketInHost": true}))
	assert.Equal(t, "abc.s3.eu-central-1.amazonaws.com:443", n.target())
	assert.Nil(t, buffer(map[string]any{"operation": opRead, "buffer": true}))
	assert.Equal(t, 1.0, buffer(map[string]any{"buffer": true, "bufferParallel": 5.0})["parallel"])
}

func TestPatterns(t *testing.T) {
	for text, names := range map[string]string{"": "a.csv", "*.csv, x?": "A.CSV", "a,x?": "x1", ".*": ".hidden"} {
		p, err := parsePatterns(text)
		require.NoError(t, err)
		assert.True(t, p.match(names), text)
	}
	for text, names := range map[string]string{"": ".a.csv", "*": ".a.csv.part", "*.csv": "a.csv.bak"} {
		p, err := parsePatterns(text)
		require.NoError(t, err)
		assert.False(t, p.match(names), text)
	}
}

// flow is what gets the files of an "in" node.
type flow struct {
	kind   string
	place  registry.Node
	memory registry.ContextStore
	refuse error
	events *registry.EventBus
	handle func(msg registry.Msg) error // nil: with everything content

	mu   sync.Mutex
	got  []registry.Msg
	errs []error
}

func (f *flow) start(t *testing.T, config map[string]any) (stop func()) {
	t.Helper()
	cancel, ended := f.run(t, config)
	return func() { cancel(); <-ended }
}

func (f *flow) run(t *testing.T, config map[string]any) (cancel func(), ended chan struct{}) {
	t.Helper()
	n := &Incoming{kind: f.kind}
	config["place"] = "p"
	if config["everyMs"] == nil {
		config["everyMs"] = 1000.0
	}
	require.NoError(t, n.SetConfig(config))
	n.every = 20 * time.Millisecond
	if f.memory == nil {
		f.memory = registry.NewMemoryStorage().Open(registry.ContextScopeNode, "in")
	}
	f.events = registry.NewEventBus()
	rt := registry.NewNodeRuntime(registry.RuntimeOptions{FlowID: "flow", NodeID: "in",
		GetNode:     only(f.place),
		NodeContext: f.memory,
		Events:      f.events,
		Error: func(err error, _ registry.Msg) {
			f.mu.Lock()
			defer f.mu.Unlock()
			f.errs = append(f.errs, err)
		},
		SendTracked: func(_ context.Context, _ int, msg registry.Msg, tr registry.Tracking) error {
			if f.refuse != nil {
				return f.refuse
			}
			go func() {
				var err error
				if f.handle != nil {
					err = f.handle(msg)
				}
				f.mu.Lock()
				f.got = append(f.got, msg)
				f.mu.Unlock()
				if err != nil {
					tr.OnFailure(err)
				}
				tr.Done(err)
			}()
			return nil
		},
	})
	require.NoError(t, n.Open(rt))
	ctx, cancel := context.WithCancel(nodetest.Context(rt))
	t.Cleanup(cancel)
	ended = make(chan struct{})
	go func() {
		defer close(ended)
		assert.NoError(t, n.Start(ctx, &nodetest.Recorder{}))
	}()
	return cancel, ended
}

func (f *flow) names() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	names := []string{}
	for _, m := range f.got {
		names = append(names, m["filename"].(string))
	}
	return names
}

func (f *flow) problems() []error {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]error{}, f.errs...)
}

func soon(t *testing.T, check func() bool, text string) {
	t.Helper()
	require.Eventually(t, check, 5*time.Second, 5*time.Millisecond, text)
}

func put(t *testing.T, file, content string) {
	t.Helper()
	require.NoError(t, os.MkdirAll(filepath.Dir(file), 0o755))
	require.NoError(t, os.WriteFile(file, []byte(content), 0o600))
}

func exists(file string) bool {
	_, err := os.Stat(file)
	return err == nil
}

func TestIncoming(t *testing.T) {
	server := storetest.NewSFTP(t)
	at := func(name string) string { return filepath.Join(server.Dir, name) }
	put(t, at("in/b.csv"), "\ufeffb")
	put(t, at("in/sub/a.csv"), "a")
	put(t, at("in/x.txt"), "x")
	put(t, at("in/done/old.csv"), "old")
	require.NoError(t, os.Chtimes(at("in/sub/a.csv"), time.Now(), time.Now().Add(-time.Hour)))
	put(t, at("in/done/sub/a.csv"), "the last one")

	f := &flow{kind: kindSFTP, place: sftpServer(t, server, nil)}
	stop := f.start(t, map[string]any{"folder": "in", "deep": true, "pattern": "*.csv", "doneFolder": "in/done", "format": asText})
	defer stop()
	soon(t, func() bool { return exists(at("in/done/b.csv")) }, "moved")
	assert.Equal(t, []string{"in/sub/a.csv", "in/b.csv"}, f.names(), "the oldest first")
	f.mu.Lock()
	msg := f.got[1]
	f.mu.Unlock()
	assert.InDelta(t, time.Now().UnixMilli(), msg["modified"], 60000)
	delete(msg, "modified")
	assert.Equal(t, registry.Msg{"payload": "b", "filename": "in/b.csv", "file": "b.csv", "size": 4.0, "attempt": 1.0}, msg)
	assert.False(t, exists(at("in/b.csv")) || exists(at("in/sub/a.csv")))
	assert.True(t, exists(at("in/x.txt")))
	both, err := filepath.Glob(at("in/done/sub/a*.csv"))
	require.NoError(t, err)
	assert.Len(t, both, 2, "none is replaced")

	// Somebody writes a file bit by bit.
	w, err := os.Create(at("in/slow.csv"))
	require.NoError(t, err)
	for range 30 {
		_, _ = io.WriteString(w, "line\n")
		time.Sleep(3 * time.Millisecond)
	}
	_ = w.Close()
	soon(t, func() bool { return exists(at("in/done/slow.csv")) }, "moved")
	data, err := os.ReadFile(at("in/done/slow.csv"))
	require.NoError(t, err)
	assert.Len(t, data, 150)
	assert.Len(t, f.names(), 3)

	// Another connection is needed.
	server.Drop()
	put(t, at("in/c.csv"), "c")
	soon(t, func() bool { return exists(at("in/done/c.csv")) }, "after the outage")
}

func TestIncoming_Failures(t *testing.T) {
	server := storetest.NewS3(t, "plant")
	f := &flow{kind: kindS3, place: s3Bucket(t, server)}
	f.handle = func(msg registry.Msg) error {
		if msg["file"] == "bad" || msg["file"] == "late" && msg["attempt"] != 2.0 {
			return errors.New("no")
		}
		return nil
	}
	server.Put("x/in/bad", "1")
	server.Put("x/in/late", "2")
	server.Put("x/in/large", strings.Repeat("x", 300))
	stop := f.start(t, map[string]any{"folder": "/in", "then": thenRemove, "failedFolder": "failed", "attempts": 3.0, "maxMB": 0.0001})
	soon(t, func() bool {
		return assert.ObjectsAreEqual([]string{"x/failed/bad", "x/failed/large"}, server.Keys())
	}, "all have their place")
	stop()
	counts := map[string]int{}
	for _, name := range f.names() {
		counts[name]++
	}
	assert.Equal(t, map[string]int{"in/bad": 3, "in/late": 2}, counts)
	require.Len(t, f.problems(), 1)
	assert.ErrorIs(t, f.problems()[0], filestore.ErrTooLarge)

	// Without a folder for them they stay, until they change.
	f = &flow{kind: kindS3, place: s3Bucket(t, server), handle: f.handle}
	stop = f.start(t, map[string]any{"folder": "failed", "then": thenRemove, "attempts": 1.0, "pattern": "bad"})
	defer stop()
	soon(t, func() bool { return len(f.names()) == 1 }, "once")
	time.Sleep(100 * time.Millisecond)
	assert.Len(t, f.names(), 1)
	server.Put("x/failed/bad", "changed")
	soon(t, func() bool { return len(f.names()) == 2 }, "again")
}

// The server is away when the file should go: it does not come twice.
func TestIncoming_PutAwayLater(t *testing.T) {
	server := storetest.NewS3(t, "plant")
	server.Put("x/a", "a")
	f := &flow{kind: kindS3, place: s3Bucket(t, server)}
	f.handle = func(registry.Msg) error { server.Down.Store(true); return nil }
	stop := f.start(t, map[string]any{"then": thenRemove, "format": asNone})
	soon(t, func() bool { return len(f.problems()) > 0 }, "tells about it")
	assert.ErrorContains(t, f.problems()[0], "a is handled, but could not be put away")
	stop()
	server.Down.Store(false)
	f.handle = nil
	defer f.start(t, map[string]any{"then": thenRemove, "format": asNone})()
	soon(t, func() bool { return len(server.Keys()) == 0 }, "removed")
	assert.Equal(t, []string{"a"}, f.names())
}

// A new file under the same name must not go with the old one.
func TestIncoming_ReplacedMeanwhile(t *testing.T) {
	server := storetest.NewS3(t, "plant")
	server.Put("x/a", "one")
	f := &flow{kind: kindS3, place: s3Bucket(t, server)}
	f.handle = func(msg registry.Msg) error {
		if string(msg["payload"].([]byte)) == "one" {
			server.Put("x/a", "number two")
		}
		return nil
	}
	defer f.start(t, map[string]any{"then": thenRemove})()
	soon(t, func() bool { return len(server.Keys()) == 0 }, "both are through")
	assert.Len(t, f.names(), 2)
}

func TestIncoming_Keep(t *testing.T) {
	server := storetest.NewS3(t, "plant")
	server.Put("x/a", "a")
	f := &flow{kind: kindS3, place: s3Bucket(t, server)}
	stop := f.start(t, map[string]any{"then": thenKeep})
	soon(t, func() bool { return len(f.names()) == 1 }, "a")
	time.Sleep(60 * time.Millisecond)
	stop()
	server.Put("x/b", "b")
	defer f.start(t, map[string]any{"then": thenKeep})()
	soon(t, func() bool { return len(f.names()) == 2 }, "b")
	server.Put("x/a", "another")
	soon(t, func() bool { return len(f.names()) == 3 }, "a again")
	assert.Equal(t, []string{"a", "b", "a"}, f.names())
}

func TestIncoming_ChosenNode(t *testing.T) {
	server := storetest.NewS3(t, "plant")
	server.Put("x/a", "a")
	f := &flow{kind: kindS3, place: s3Bucket(t, server)}
	stop := f.start(t, map[string]any{"then": thenRemove, "confirm": confirmNodes, "nodes": []any{"db"}, "attempts": 0.0})
	defer stop()
	last := func(count int) registry.Msg {
		soon(t, func() bool { return len(f.names()) == count }, "it comes")
		f.mu.Lock()
		defer f.mu.Unlock()
		return f.got[count-1]
	}
	first := last(1)
	f.events.PublishFailure(registry.NodeErrorEvent{NodeID: "between", Msg: first, Err: errors.New("no")})
	second := last(2)
	f.events.PublishComplete(registry.NodeCompleteEvent{NodeID: "db", Msg: first}) // too late
	f.events.PublishComplete(registry.NodeCompleteEvent{NodeID: "between", Msg: second})
	time.Sleep(50 * time.Millisecond)
	assert.Len(t, server.Keys(), 1)
	f.events.PublishComplete(registry.NodeCompleteEvent{NodeID: "db", Msg: second})
	soon(t, func() bool { return len(server.Keys()) == 0 }, "removed")
}

func TestIncoming_NobodyTakesIt(t *testing.T) {
	server := storetest.NewS3(t, "plant")
	server.Put("x/a", "a")
	for want, refuse := range map[string]error{"no node is connected": registry.ErrNotWired, registry.ErrFlowFull.Error(): registry.ErrFlowFull} {
		f := &flow{kind: kindS3, place: s3Bucket(t, server), refuse: refuse}
		stop := f.start(t, map[string]any{"then": thenRemove, "attempts": 1.0, "failedFolder": "failed"})
		soon(t, func() bool { return len(f.problems()) > 0 }, want)
		assert.ErrorContains(t, f.problems()[0], want)
		stop()
		assert.Equal(t, []string{"x/a"}, server.Keys())
	}
}
