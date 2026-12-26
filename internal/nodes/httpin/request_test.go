package httpin

import (
	"bytes"
	"io"
	"mime/multipart"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/GrimbiXcode/Go-RED/internal/nodes/httpauth"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/httpserver"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/nodetest"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

// start runs an "http in" node whose flow answers every request with "ok",
// and returns the node's address and the messages the flow got.
func start(t *testing.T, config map[string]interface{}, nodes map[string]registry.Node) (string, chan registry.Msg) {
	t.Helper()
	n := &Node{}
	require.NoError(t, n.SetConfig(config))
	msgs := make(chan registry.Msg, 10)
	statuses := make(chan registry.Status, 10)
	rt := registry.NewNodeRuntime(registry.RuntimeOptions{
		FlowID: "flow", NodeID: "hook",
		GetNode: func(id string) (registry.Node, bool) { node, ok := nodes[id]; return node, ok },
		Events:  statusBus(statuses),
	})
	nodetest.Start(t, n, rt, outputFunc(func(_ int, msg registry.Msg) {
		msgs <- msg
		msg[KeyResponseHandle].(*ResponseHandle).Put(Reply{Status: 200, Body: []byte("ok")})
	}))
	select {
	case s := <-statuses:
		require.Equal(t, "green", s.Fill, s.Text)
	case <-time.After(5 * time.Second):
		t.Fatal("the node did not start")
	}
	return "http://" + testAddr(), msgs
}

func statusBus(to chan registry.Status) *registry.EventBus {
	bus := registry.NewEventBus()
	bus.OnStatus(func(e registry.NodeStatusEvent) { to <- e.Status })
	return bus
}

func post(t *testing.T, url, contentType, body string, header ...string) (int, string) {
	t.Helper()
	req, err := http.NewRequest("POST", url, strings.NewReader(body))
	require.NoError(t, err)
	req.Header.Set("Content-Type", contentType)
	for i := 0; i+1 < len(header); i += 2 {
		req.Header.Set(header[i], header[i+1])
	}
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	defer resp.Body.Close()
	data, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(data)
}

func TestTheFlowLearnsWhoCalls(t *testing.T) {
	profile := &httpauth.Node{}
	require.NoError(t, profile.SetConfig(map[string]interface{}{"method": "apikey", "keys": "erp:0123456789abcdef", "roles": []interface{}{map[string]interface{}{"name": "erp", "roles": "orders:write"}}}))
	url, msgs := start(t, map[string]interface{}{"method": "post", "path": "/who/*", "auth": "p", "roles": []interface{}{"orders:write"}}, map[string]registry.Node{"p": profile})

	status, _ := post(t, url+"/who/a/b", "text/plain", "x", "X-API-Key", "0123456789abcdef")
	assert.Equal(t, 200, status)
	msg := <-msgs
	assert.Equal(t, map[string]interface{}{"method": "apikey", "subject": "erp", "scopes": []interface{}{"orders:write"}}, msg["auth"])
	req := msg["req"].(map[string]interface{})
	assert.Equal(t, map[string]interface{}{"0": "a/b"}, req["params"])
	assert.NotContains(t, req["headers"], "x-api-key")
	assert.Contains(t, req["headers"], "content-type")

	status, _ = post(t, url+"/who/a", "text/plain", "x")
	assert.Equal(t, 401, status)
	assert.Empty(t, msgs)
}

func TestABodyMustMatchTheSchema(t *testing.T) {
	schema := `{"type":"object","required":["id"],"properties":{"id":{"type":"integer"},"on":{"type":"string","format":"date"}}}`
	url, msgs := start(t, map[string]interface{}{"method": "POST", "path": "/schema", "schema": schema}, nil)
	for name, tt := range map[string]struct {
		contentType, body string
		want              int
	}{
		"right":      {"application/json", `{"id":7}`, 200},
		"wrong type": {"application/json", `{"id":"7"}`, 422},
		"missing":    {"application/json", `{}`, 422},
		"format":     {"application/json", `{"id":7,"on":"tomorrow"}`, 422},
		"no JSON":    {"application/json", `{`, 400},
		"other type": {"text/plain", `{"id":7}`, 415},
	} {
		status, body := post(t, url+"/schema", tt.contentType, tt.body)
		assert.Equal(t, tt.want, status, name)
		if tt.want == 422 {
			assert.Contains(t, body, `"problems":[{"path":"/`, name)
		}
	}
	assert.Len(t, msgs, 1)

	for name, bad := range map[string]string{"no JSON": "{", "no schema": `{"type":"thing"}`, "reads a file": `{"$ref":"file:///etc/passwd"}`, "asks a server": `{"$ref":"http://127.0.0.1/x"}`} {
		err := (&Node{}).SetConfig(map[string]interface{}{"path": "/x", "schema": bad})
		assert.ErrorContains(t, err, "JSON schema", name)
	}
}

func TestUploads(t *testing.T) {
	var form bytes.Buffer
	w := multipart.NewWriter(&form)
	require.NoError(t, w.WriteField("machine", "press-07"))
	file, _ := w.CreateFormFile("report", "../../etc/day.csv")
	_, _ = file.Write([]byte{0xff, 0x00, 'a'})
	require.NoError(t, w.Close())

	url, msgs := start(t, map[string]interface{}{"method": "POST", "path": "/upload", "upload": true}, nil)
	status, _ := post(t, url+"/upload", w.FormDataContentType(), form.String())
	assert.Equal(t, 200, status)
	msg := <-msgs
	assert.Equal(t, map[string]interface{}{"machine": "press-07"}, msg["payload"])
	assert.Equal(t, []interface{}{map[string]interface{}{
		"fieldname": "report", "originalname": "day.csv", "mimetype": "application/octet-stream", "size": 3.0, "buffer": []byte{0xff, 0x00, 'a'},
	}}, msg["req"].(map[string]interface{})["files"])

	status, _ = post(t, url+"/upload", w.FormDataContentType(), form.String()[:60])
	assert.Equal(t, 400, status)
	status, _ = post(t, url+"/upload", "text/plain", "plain")
	assert.Equal(t, 200, status)
	assert.Equal(t, "plain", (<-msgs)["payload"])
}

func TestAnEndpointThatCannotOpenSaysSo(t *testing.T) {
	run := func(config map[string]interface{}) (registry.Status, error) {
		n := &Node{}
		require.NoError(t, n.SetConfig(config))
		statuses := make(chan registry.Status, 1)
		rt := registry.NewNodeRuntime(registry.RuntimeOptions{Events: statusBus(statuses)})
		ctx := nodetest.Context(rt)
		err := n.Start(ctx, rt)
		return <-statuses, err
	}
	status, err := run(map[string]interface{}{"path": "/gone", "auth": "deleted"})
	assert.ErrorContains(t, err, "deleted")
	assert.Equal(t, "red", status.Fill)

	start(t, map[string]interface{}{"path": "/taken"}, nil)
	status, err = run(map[string]interface{}{"path": "/taken"})
	assert.ErrorContains(t, err, "already served by node hook")
	assert.Equal(t, "red", status.Fill)
}

func TestAClosedEndpointSaysSo(t *testing.T) {
	require.NoError(t, httpserver.SetPolicy(httpserver.Policy{}))
	defer func() { _ = httpserver.SetPolicy(httpserver.Policy{AllowAnonymous: []string{"*"}}) }()
	n := &Node{}
	require.NoError(t, n.SetConfig(map[string]interface{}{"path": "/shut"}))
	statuses, problems := make(chan registry.Status, 1), make(chan error, 1)
	rt := registry.NewNodeRuntime(registry.RuntimeOptions{
		Events: statusBus(statuses),
		Error:  func(err error, _ registry.Msg) { problems <- err },
	})
	nodetest.Start(t, n, rt, outputFunc(func(int, registry.Msg) { t.Error("the request reached the flow") }))
	assert.Equal(t, "red", (<-statuses).Fill)
	assert.ErrorContains(t, <-problems, "allowAnonymous")
	resp, err := http.Get("http://" + testAddr() + "/shut")
	require.NoError(t, err)
	resp.Body.Close()
	assert.Equal(t, http.StatusForbidden, resp.StatusCode)
}

func TestBinaryBodies(t *testing.T) {
	url, msgs := start(t, map[string]interface{}{"method": "post", "path": "/binary", "auth": ""}, nil)
	post(t, url+"/binary", "application/octet-stream", "\xff\x00")
	assert.Equal(t, []byte{0xff, 0}, (<-msgs)["payload"])
	post(t, url+"/binary", "text/plain", "on")
	assert.Equal(t, "on", (<-msgs)["payload"])

	url, msgs = start(t, map[string]interface{}{"method": "post", "path": "/raw", "auth": "", "skipBodyParsing": true}, nil)
	post(t, url+"/raw", "application/json", `{ "a": 1 }`)
	assert.Equal(t, []byte(`{ "a": 1 }`), (<-msgs)["payload"])
}
