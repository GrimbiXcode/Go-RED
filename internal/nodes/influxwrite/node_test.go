package influxwrite

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/GrimbiXcode/Go-RED/internal/nodes/influxconnection"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/nodetest"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

// server keeps the lines it gets and refuses requests with a line that has
// the word bad.
type server struct {
	*httptest.Server
	mu     sync.Mutex
	lines  []string
	asked  int
	status int // if not 0, the answer to everything
}

func newServer(t *testing.T) *server {
	s := &server{}
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		data, _ := io.ReadAll(r.Body)
		s.mu.Lock()
		defer s.mu.Unlock()
		s.asked++
		switch {
		case s.status != 0:
			w.WriteHeader(s.status)
		case strings.Contains(string(data), "bad"):
			w.WriteHeader(http.StatusUnprocessableEntity)
		default:
			s.lines = append(s.lines, strings.Split(string(data), "\n")...)
			w.WriteHeader(http.StatusNoContent)
		}
	}))
	t.Cleanup(s.Close)
	return s
}

func (s *server) take() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	lines := s.lines
	s.lines = nil
	return lines
}

func runtime(t *testing.T, config map[string]any) (context.Context, *registry.NodeRuntime) {
	db := &influxconnection.Node{}
	require.NoError(t, db.SetConfig(config))
	rt := nodetest.Nodes(map[string]registry.Node{"db": db})
	require.NoError(t, db.Open(rt))
	t.Cleanup(func() { _ = db.Close() })
	return nodetest.Context(rt), rt
}

func write(t *testing.T, config map[string]any) *Node {
	n := &Node{}
	all := map[string]any{"database": "db", "measurement": map[string]any{"type": "str", "value": "m"}}
	for k, v := range config {
		all[k] = v
	}
	require.NoError(t, n.SetConfig(all))
	return n
}

func item3(name, path, as string) map[string]any {
	m := map[string]any{"name": name, "value": map[string]any{"type": "msg", "path": path}}
	if as != "" {
		m["as"] = as
	}
	return m
}

const noon = 1769860800000.0 // 2026-01-31T12:00:00Z

func TestPoints(t *testing.T) {
	s := newServer(t)
	ctx, _ := runtime(t, map[string]any{"version": "3", "url": s.URL, "database": "d"})
	object := func(v ...any) map[string]any {
		m := map[string]any{}
		for i := 0; i < len(v); i += 2 {
			m[v[i].(string)] = v[i+1]
		}
		return m
	}
	for name, test := range map[string]struct {
		config, msg map[string]any
		want        []string
	}{
		"a value": {nil, object("payload", 5.0, "timestamp", noon), []string{"m value=5 1769860800000000000"}},
		"an object": {nil, object("payload", object("a", 1.0, "b", "x", "c", true, "d", nil, "e", object("f", 1.0), "g", int64(7)), "timestamp", noon),
			[]string{`m a=1,b="x",c=true,e="{\"f\":1}",g=7 1769860800000000000`}},
		"the time of the payload comes first": {nil, object("payload", object("a", 1.0, "time", "2026-01-31T12:00:01Z"), "timestamp", noon), []string{"m a=1 1769860801000000000"}},
		"a chosen time": {object("timeFrom", "value", "time", object("type", "msg", "path", "at")), object("payload", object("a", 1.0, "time", 5.0), "timestamp", 7.0, "at", noon),
			[]string{"m a=1 1769860800000000000"}},
		"tags": {object("tags", []any{item3("machine", "payload.machine", ""), item3("line", "line", ""), item3("none", "none", "")}), object("payload", object("a", 1.0, "machine", "m 1"), "line", 4.0, "timestamp", noon),
			[]string{`m,line=4,machine=m\ 1 a=1 1769860800000000000`}},
		"fields": {object("fields", []any{item3("a", "payload.a", "number"), item3("i", "payload.b", "integer"), item3("t", "payload.b", "text"), item3("gone", "x", "")}), object("payload", object("a", " 1.5 ", "b", 2.0, "c", 3.0), "timestamp", noon),
			[]string{`m a=1.5,b=2,c=3,i=2i,t="2" 1769860800000000000`}},
		"only these fields":  {object("others", false, "fields", []any{item3("v", "payload.a", "")}), object("payload", object("a", 1.0, "b", 2.0), "timestamp", noon), []string{"m v=1 1769860800000000000"}},
		"a field of a value": {object("fields", []any{item3("v", "payload", "")}), object("payload", 1.0, "timestamp", noon), []string{"m v=1 1769860800000000000"}},
		"many": {object("measurement", object("type", "msg", "path", "topic"), "tags", []any{item3("m", "payload.m", "")}),
			object("topic", "t", "payload", []any{object("m", "1", "v", 1.0), object("m", "2", "v", 2.0), object("m", "1", "w", 3.0)}, "timestamp", noon),
			[]string{"t,m=1 v=1 1769860800000000000", "t,m=2 v=2 1769860800000000000", "t,m=1 w=3 1769860800000000000"}},
		"nothing": {nil, object("payload", []any{}), nil},
	} {
		rec, err := nodetest.Run(ctx, write(t, test.config), test.msg)
		require.NoError(t, err, name)
		assert.Equal(t, 1, rec.Len(), name)
		assert.Equal(t, test.want, s.take(), name)
	}
	for want, test := range map[string]struct{ config, msg map[string]any }{
		"element 2: it has the same tags and the same time as element 1": {nil, object("payload", []any{1.0, 2.0})},
		"no field":                       {nil, object("payload", object("a", nil))},
		"the time: there is none":        {object("timeFrom", "value", "time", object("type", "msg", "path", "at")), object("payload", 1.0)},
		"the time: soon is not":          {nil, object("payload", object("a", 1.0, "time", "soon"))},
		"the measurement is empty":       {object("measurement", object("type", "msg", "path", "topic")), object("payload", 1.0)},
		`field a: "1.5" is not a whole`:  {object("fields", []any{item3("a", "payload", "integer")}), object("payload", 1.5)},
		`field a: "off" is not a number`: {object("fields", []any{item3("a", "payload", "number")}), object("payload", "off")},
	} {
		_, err := nodetest.Run(ctx, write(t, test.config), test.msg)
		assert.ErrorContains(t, err, want)
		assert.True(t, registry.IsPermanent(err), want)
	}
	assert.Empty(t, s.take())
}

// Points without a time never share one, and a message that comes again has
// the same as before.
func TestArrivalTime(t *testing.T) {
	s := newServer(t)
	ctx, _ := runtime(t, map[string]any{"version": "3", "url": s.URL, "database": "d"})
	n := write(t, nil)
	start := time.Now()
	for range 100 {
		_, err := nodetest.Run(ctx, n, registry.Msg{"payload": 1.0})
		require.NoError(t, err)
	}
	seen := map[string]bool{}
	for _, line := range s.take() {
		var at int64
		_, err := fmt.Sscanf(line, "m value=1 %d", &at)
		require.NoError(t, err)
		assert.WithinRange(t, time.Unix(0, at), start, time.Now())
		seen[line] = true
	}
	assert.Len(t, seen, 100)

	at := time.UnixMilli(1769860800000)
	for _, id := range []int64{41, 41, 42} {
		_, err := nodetest.Run(registry.WithExecution(ctx, registry.Execution{Entry: &registry.Entry{ID: id, At: at}}), n, registry.Msg{"payload": 1.0})
		require.NoError(t, err)
	}
	assert.Equal(t, []string{"m value=1 1769860800000000041", "m value=1 1769860800000000041", "m value=1 1769860800000000042"}, s.take())
}

func TestErrors(t *testing.T) {
	s := newServer(t)
	ctx, _ := runtime(t, map[string]any{"version": "3", "url": s.URL, "database": "d"})
	for status, permanent := range map[int]bool{400: true, 413: true, 422: true, 401: false, 404: false, 429: false, 500: false, 503: false, 301: false} {
		s.status = status
		_, err := nodetest.Run(ctx, write(t, nil), registry.Msg{"payload": 1.0})
		assert.ErrorContains(t, err, fmt.Sprint(status))
		assert.Equal(t, permanent, registry.IsPermanent(err), "%d", status)
	}
	_, err := nodetest.Run(ctx, write(t, map[string]any{"database": "other"}), registry.Msg{"payload": 1.0})
	assert.ErrorContains(t, err, "does not exist")
	assert.False(t, registry.IsPermanent(err))
}

func TestManyMessages(t *testing.T) {
	s := newServer(t)
	ctx, rt := runtime(t, map[string]any{"version": "3", "url": s.URL, "database": "d"})
	n := write(t, map[string]any{"batch": 16.0, "waitMs": 50.0})
	rec := &nodetest.Recorder{}
	stop := nodetest.Start(t, n, rt, rec)
	var mu sync.Mutex
	errs := map[int]error{}
	for i := range 20 {
		var value any = float64(i)
		if i == 3 {
			value = "bad"
		}
		one := registry.WithExecution(ctx, registry.Execution{Defer: func() func(error) {
			return func(err error) { mu.Lock(); defer mu.Unlock(); errs[i] = err }
		}})
		require.NoError(t, n.Receive(one, registry.Msg{"payload": value}, rec))
	}
	require.Eventually(t, func() bool { mu.Lock(); defer mu.Unlock(); return len(errs) == 20 }, 5*time.Second, time.Millisecond)
	stop()
	require.NoError(t, n.Close())
	for i, err := range errs {
		assert.Equal(t, i == 3, err != nil, "%d: %v", i, err)
	}
	assert.True(t, registry.IsPermanent(errs[3]))
	assert.Len(t, s.take(), 19)
	assert.Equal(t, 19, rec.Len())
	assert.Less(t, s.asked, 15)
}

func TestSetConfig(t *testing.T) {
	m := map[string]any{"type": "str", "value": "m"}
	for _, config := range []map[string]any{
		{"measurement": m}, {"database": "db"}, {"database": "db", "measurement": m, "batch": 0.0}, {"database": "db", "measurement": m, "timeFrom": "x"}, {"database": "db", "measurement": m, "others": false},
		{"database": "db", "measurement": m, "tags": []any{item3("", "a", "")}}, {"database": "db", "measurement": m, "tags": []any{item3("time", "a", "")}},
		{"database": "db", "measurement": m, "tags": []any{item3("a", "a", "")}, "fields": []any{item3("a", "a", "")}}, {"database": "db", "measurement": m, "fields": []any{item3("a", "a", "x")}},
		{"database": "db", "measurement": map[string]any{"type": "jsonata", "value": "("}}, {"database": "db", "measurement": m, "timeFrom": "value", "time": map[string]any{"type": "jsonata", "value": "("}},
	} {
		assert.Error(t, (&Node{}).SetConfig(config), "%v", config)
	}
}
