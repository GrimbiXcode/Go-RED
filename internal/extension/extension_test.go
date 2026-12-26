package extension

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/GrimbiXcode/Go-RED/internal/engine"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/nodetest"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

// The test binary is its own extension: run with EXTENSION_MODE set it
// speaks the protocol instead of running tests.
func TestMain(m *testing.M) {
	switch os.Getenv("EXTENSION_MODE") {
	case "":
		os.Exit(m.Run())
	case "silent":
		time.Sleep(time.Minute)
	case "exit":
		os.Exit(3)
	case "old":
		fmt.Println(`{"type":"hello","protocol":99,"nodes":[{"type":"x"}]}`)
		time.Sleep(time.Minute)
	default:
		runEcho()
	}
}

// runEcho offers "echo" (sends the message on, by payload: fail, hang,
// crash), "ticker" (a source) and two types that must be refused.
func runEcho() {
	out := json.NewEncoder(os.Stdout)
	in := bufio.NewScanner(os.Stdin)
	in.Buffer(nil, maxFrame)
	opened := map[uint64]frame{}
	for in.Scan() {
		var f frame
		_ = json.Unmarshal(in.Bytes(), &f)
		switch f.Type {
		case "init":
			fmt.Println("not json")
			in, out2 := []registry.Port{{Name: "In"}}, []registry.Port{{Name: "A"}, {Name: "B"}}
			_ = out.Encode(frame{Type: "hello", Protocol: ProtocolVersion, Nodes: []registry.NodeMetadata{
				{Type: "echo", Description: "token=" + os.Getenv("GORED_AUTH_TOKEN") + " extra=" + os.Getenv("EXTRA"), Inputs: in, Outputs: out2},
				{Type: "ticker", Outputs: out2[:1]},
				{Type: "taken", Inputs: in},
				{Type: "bad", ConfigSchema: registry.Schema{Properties: map[string]registry.Property{"x": {Widget: "nope"}}}},
			}})
		case "open":
			opened[f.Node] = f
			_ = out.Encode(frame{Type: "status", Node: f.Node, Fill: "green", Text: "open " + f.ID + "@" + f.Flow})
			if f.NodeType == "ticker" {
				_ = out.Encode(frame{Type: "send", Node: f.Node, Msg: map[string]any{"payload": f.Config["text"]}})
			}
		case "input":
			switch f.Msg["payload"] {
			case "fail":
				_ = out.Encode(frame{Type: "done", Node: f.Node, Seq: f.Seq, Error: "it failed"})
				continue
			case "hang":
				continue
			case "crash":
				os.Exit(1)
			}
			_ = out.Encode(frame{Type: "send", Node: f.Node, Port: 1, Msg: f.Msg})
			_ = out.Encode(frame{Type: "done", Node: f.Node, Seq: f.Seq})
		case "close":
			_ = out.Encode(frame{Type: "closed", Node: f.Node})
		}
	}
}

func echoConfig(mode string) Config {
	return Config{Name: "test", Command: []string{os.Args[0]}, Env: map[string]string{"EXTENSION_MODE": mode, "EXTRA": "1"}}
}

type sink struct {
	msgs chan registry.Msg
}

func (s *sink) SetConfig(map[string]any) error { return nil }
func (s *sink) Receive(_ context.Context, msg registry.Msg, _ registry.Output) error {
	s.msgs <- msg
	return nil
}

func (s *sink) next(t testing.TB) registry.Msg {
	t.Helper()
	select {
	case m := <-s.msgs:
		return m
	case <-time.After(10 * time.Second):
		t.Fatal("no message arrived")
		return nil
	}
}

func setup(t testing.TB, cfg Config, reg *registry.NodeRegistry) (*engine.FlowEngine, *sink) {
	t.Helper()
	s := &sink{msgs: make(chan registry.Msg, 100000)}
	require.NoError(t, reg.RegisterFactory("sink", func() registry.Node { return s }, registry.NodeMetadata{Type: "sink", Inputs: []registry.Port{{ID: "input"}}}))
	x, err := Start(cfg, reg)
	require.NoError(t, err)
	e := engine.NewFlowEngine(engine.EngineConfig{MessageBufferSize: 100000, MaxInflightPerFlow: 1024, DefaultTimeout: 5 * time.Second}, reg)
	require.NoError(t, e.Start())
	t.Cleanup(func() {
		e.Stop()
		x.Close()
	})
	return e, s
}

func flow(typ string, config map[string]any, port string) *engine.Flow {
	f := engine.NewFlow("f", "f")
	f.Nodes["n"] = &engine.Node{ID: "n", Type: typ, Config: config}
	f.Nodes["s"] = &engine.Node{ID: "s", Type: "sink"}
	f.Connections = []engine.NodeConnection{{ID: "c", SourceNode: "n", SourcePort: port, TargetNode: "s"}}
	return f
}

func statusText(e *engine.FlowEngine, node string) func() bool {
	return func() bool { return strings.HasPrefix(e.GetNodeStatuses("f")[node].Text, "open n@f") }
}

func TestExtensionNodesRunInFlows(t *testing.T) {
	t.Setenv("GORED_AUTH_TOKEN", "server-secret")
	reg := registry.NewNodeRegistry()
	require.NoError(t, reg.RegisterFactory("taken", func() registry.Node { return &sink{} }, registry.NodeMetadata{Type: "taken"}))
	e, s := setup(t, echoConfig("echo"), reg)
	assert.True(t, reg.IsRegistered("echo"))
	assert.False(t, reg.IsRegistered("bad"), "an invalid type is refused, the others stay")
	meta, err := reg.GetMetadata("echo")
	require.NoError(t, err)
	assert.Equal(t, "token= extra=1", meta.Description, "the server's own settings are not passed on")
	assert.Equal(t, "output", meta.Outputs[0].ID)
	assert.Equal(t, "1", meta.Outputs[1].ID)

	require.NoError(t, e.Deploy(flow("echo", nil, "1")))
	require.Eventually(t, statusText(e, "n"), 5*time.Second, 5*time.Millisecond)

	handle := &struct{ open chan int }{}
	require.NoError(t, e.InjectMessage("f", "n", registry.Msg{
		"payload": []byte{0, 255}, "n": 1.5, "list": []any{"a", nil, true}, "headers": map[string]string{"k": "v"}, "res": handle,
	}))
	m := s.next(t)
	assert.Equal(t, []byte{0, 255}, m["payload"])
	assert.Equal(t, []any{"a", nil, true}, m["list"])
	assert.Equal(t, map[string]any{"k": "v"}, m["headers"])
	assert.Same(t, handle, m["res"], "a value JSON cannot carry comes back as itself")

	require.NoError(t, e.InjectMessage("f", "n", registry.Msg{"payload": "fail"}))
	require.Eventually(t, func() bool { return e.GetMetrics("f")["n"].Errors == 1 }, 5*time.Second, 5*time.Millisecond)

	require.NoError(t, e.Deploy(flow("ticker", map[string]any{"text": "hi"}, "output")))
	assert.Equal(t, "hi", s.next(t)["payload"])
}

func TestExtensionIsRestartedAfterACrash(t *testing.T) {
	e, s := setup(t, echoConfig("echo"), registry.NewNodeRegistry())
	require.NoError(t, e.Deploy(flow("echo", nil, "1")))
	require.Eventually(t, statusText(e, "n"), 5*time.Second, 5*time.Millisecond)

	require.NoError(t, e.InjectMessage("f", "n", registry.Msg{"payload": "crash"}))
	require.Eventually(t, func() bool { return e.GetNodeStatuses("f")["n"].Text == "extension stopped" }, 5*time.Second, 5*time.Millisecond)
	require.Eventually(t, func() bool { return e.GetMetrics("f")["n"].Errors == 1 }, 5*time.Second, 5*time.Millisecond, "the message failed")

	require.Eventually(t, statusText(e, "n"), 10*time.Second, 10*time.Millisecond, "the deployed node is open again")
	require.NoError(t, e.InjectMessage("f", "n", registry.Msg{"payload": "back"}))
	assert.Equal(t, "back", s.next(t)["payload"])
}

func TestReceiveHonorsCancellation(t *testing.T) {
	reg := registry.NewNodeRegistry()
	x, err := Start(echoConfig("echo"), reg)
	require.NoError(t, err)
	defer x.Close()
	node, err := reg.InitializeNode("echo", nil)
	require.NoError(t, err)
	rec := &nodetest.Recorder{}
	ctx, cancel := context.WithTimeout(nodetest.Context(nodetest.Runtime(rec, registry.RuntimeOptions{})), 100*time.Millisecond)
	defer cancel()
	err = node.(registry.InputNode).Receive(ctx, registry.Msg{"payload": "hang"}, rec)
	assert.ErrorIs(t, err, context.DeadlineExceeded)
	require.NoError(t, node.(registry.Closeable).Close())

	never, err := reg.InitializeNode("echo", nil)
	require.NoError(t, err)
	require.NoError(t, never.(registry.Closeable).Close(), "closing a node that never started")
}

func TestStartRefusesWhatDoesNotWork(t *testing.T) {
	for mode, want := range map[string]string{"exit": "ended before", "old": "protocol 99"} {
		_, err := Start(echoConfig(mode), registry.NewNodeRegistry())
		assert.ErrorContains(t, err, want, mode)
	}
	_, err := Start(Config{Name: "x", Command: []string{"/no/such/program"}}, registry.NewNodeRegistry())
	assert.Error(t, err)
	assert.Error(t, Config{Name: "x"}.Check())
	assert.Error(t, Config{Command: []string{"x"}}.Check())
}

func TestAForgedReferenceFindsNothing(t *testing.T) {
	var refs refTable
	refs.put("handle")
	assert.Equal(t, map[string]any{"payload": nil}, decode(map[string]any{"payload": map[string]any{refKey: "1"}}, &refs))
}

// TestWireFormatOfVersion1 pins what extensions out there rely on. A change
// that breaks it needs a new protocol version.
func TestWireFormatOfVersion1(t *testing.T) {
	for want, f := range map[string]frame{
		`{"type":"init","protocol":1}`: {Type: "init", Protocol: 1},
		`{"type":"open","node":7,"nodeType":"upper","id":"n","flow":"f","name":"N","config":{"a":1}}`: {
			Type: "open", Node: 7, NodeType: "upper", ID: "n", Flow: "f", Name: "N", Config: map[string]any{"a": 1}},
		`{"type":"input","node":7,"seq":3,"msg":{"payload":"x"}}`: {Type: "input", Node: 7, Seq: 3, Msg: message{"payload": "x"}},
		`{"type":"close","node":7}`:                               {Type: "close", Node: 7},
	} {
		got, err := json.Marshal(f)
		require.NoError(t, err)
		assert.JSONEq(t, want, string(got))
	}
	for line, want := range map[string]frame{
		`{"type":"hello","protocol":1,"nodes":[{"type":"upper"}],"later":true}`: {
			Type: "hello", Protocol: 1, Nodes: []registry.NodeMetadata{{Type: "upper"}}},
		`{"type":"send","node":7,"port":1,"msg":{"payload":2}}`:            {Type: "send", Node: 7, Port: 1, Msg: message{"payload": 2.0}},
		`{"type":"done","node":7,"seq":3,"error":"no"}`:                    {Type: "done", Node: 7, Seq: 3, Error: "no"},
		`{"type":"error","node":7,"error":"no","msg":{}}`:                  {Type: "error", Node: 7, Error: "no", Msg: message{}},
		`{"type":"status","node":7,"fill":"red","shape":"dot","text":"t"}`: {Type: "status", Node: 7, Fill: "red", Shape: "dot", Text: "t"},
		`{"type":"log","node":7,"level":"warn","text":"t"}`:                {Type: "log", Node: 7, Level: "warn", Text: "t"},
		`{"type":"closed","node":7}`:                                       {Type: "closed", Node: 7},
	} {
		var got frame
		require.NoError(t, json.Unmarshal([]byte(line), &got))
		assert.Equal(t, want, got, line)
	}
}

func TestValuesOnTheWire(t *testing.T) {
	var refs refTable
	there := func(v any) string {
		data, err := json.Marshal(encode(v, &refs))
		require.NoError(t, err)
		return string(data)
	}
	assert.JSONEq(t, `{"$buffer":"AP8="}`, there([]byte{0, 255}))
	assert.JSONEq(t, `[{"b":{"$buffer":"AP8="}}]`, there([]map[string]any{{"b": []byte{0, 255}}}), "in lists of any type")
	assert.JSONEq(t, `"2026-01-02T03:04:05Z"`, there(time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)))
	assert.JSONEq(t, `null`, there([]string(nil)))
	assert.JSONEq(t, `{"a":["x"]}`, there(map[string][]string{"a": {"x"}}))

	// Integers that float64 cannot hold survive the way there and back.
	const big = int64(9007199254740993)
	assert.Equal(t, "9007199254740993", there(big))
	var m message
	require.NoError(t, json.Unmarshal([]byte(`{"big":9007199254740993,"small":2,"list":[-9007199254740993,1.5]}`), &m))
	assert.Equal(t, message{"big": big, "small": 2.0, "list": []any{-big, 1.5}}, m)

	loop := map[string]any{}
	loop["self"] = loop
	assert.Contains(t, there(loop), refKey, "a value that contains itself ends")
}

// ---------------------------------------------------------------- Node.js

func needNode(t testing.TB) string {
	t.Helper()
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("needs Node.js")
	}
	return node
}

func TestExampleExtension(t *testing.T) {
	cfg := Config{Name: "upper", Command: []string{needNode(t), "../../extensions/example/upper.js"}}
	e, s := setup(t, cfg, registry.NewNodeRegistry())
	require.NoError(t, e.Deploy(flow("upper", map[string]any{"suffix": "!"}, "output")))
	require.NoError(t, e.InjectMessage("f", "n", registry.Msg{"payload": "hey"}))
	assert.Equal(t, "HEY!", s.next(t)["payload"])
}

func TestNodeREDHostRunsAContribNode(t *testing.T) {
	cfg := Config{Name: "contrib", Command: []string{needNode(t), "../../extensions/node-red-host/host.js", filepath.Join("testdata", "userdir"), "node-red-contrib-fixture"}}
	reg := registry.NewNodeRegistry()
	e, s := setup(t, cfg, reg)

	meta, err := reg.GetMetadata("greet")
	require.NoError(t, err)
	assert.Equal(t, []string{"greet-config"}, meta.ConfigSchema.Properties["config"].NodeTypes)
	assert.Equal(t, "boolean", meta.ConfigSchema.Properties["loud"].Widget)
	assert.Equal(t, "<p>Greets.</p>", meta.Help)
	assert.Equal(t, []string{"secret"}, reg.SecretFields("greet-config"))

	f := flow("greet", map[string]any{"config": "cfg", "loud": true}, "output")
	f.Nodes["cfg"] = &engine.Node{ID: "cfg", Type: "greet-config", Config: map[string]any{"greeting": "Hi", "secret": "s3"}}
	f.Connections = append(f.Connections, engine.NodeConnection{ID: "d", SourceNode: "n", SourcePort: "1", TargetNode: "s"})
	require.NoError(t, e.Deploy(f))
	require.NoError(t, e.InjectMessage("f", "n", registry.Msg{"payload": "there"}))
	got := []any{s.next(t)["payload"], s.next(t)["payload"]}
	assert.ElementsMatch(t, []any{"HI THERE", []byte("HI THERE")}, got)
	require.Eventually(t, func() bool { return e.GetNodeStatuses("f")["n"].Text == "1" }, 5*time.Second, 5*time.Millisecond)

	require.NoError(t, e.InjectMessage("f", "n", registry.Msg{"payload": "fail"}))
	require.Eventually(t, func() bool { return e.GetMetrics("f")["n"].Errors == 1 }, 5*time.Second, 5*time.Millisecond)

	started := time.Now()
	require.NoError(t, e.Undeploy("f"))
	assert.Less(t, time.Since(started), 2*time.Second, "close handlers are awaited, not timed out")
}

// ------------------------------------------------------------- benchmarks

// benchExtension measures messages through source → node → sink.
func benchExtension(b *testing.B, cfg Config, typ, port string, sequential bool) {
	reg := registry.NewNodeRegistry()
	e, s := setup(b, cfg, reg)
	require.NoError(b, e.Deploy(flow(typ, nil, port)))
	require.NoError(b, e.InjectMessage("f", "n", registry.Msg{"payload": "warm"}))
	s.next(b)
	var sent atomic.Int64
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		for e.InjectMessage("f", "n", registry.Msg{"payload": "x", "topic": "t"}) != nil {
			time.Sleep(time.Millisecond)
		}
		sent.Add(1)
		if sequential {
			s.next(b)
		}
	}
	if !sequential {
		for i := 0; i < b.N; i++ {
			s.next(b)
		}
	}
	b.ReportMetric(float64(b.N)/b.Elapsed().Seconds(), "msg/s")
}

func BenchmarkExtension(b *testing.B) {
	node := Config{Name: "upper", Command: []string{needNode(b), "../../extensions/example/upper.js"}}
	for _, c := range []struct {
		name string
		seq  bool
	}{{"throughput", false}, {"roundtrip", true}} {
		b.Run("go/"+c.name, func(b *testing.B) { benchExtension(b, echoConfig("echo"), "echo", "1", c.seq) })
		b.Run("node/"+c.name, func(b *testing.B) { benchExtension(b, node, "upper", "output", c.seq) })
	}
}
