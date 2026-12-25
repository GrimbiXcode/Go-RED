package validate

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/GrimbiXcode/Go-RED/internal/nodes/nodetest"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

const schema = `{"type": "object", "required": ["id"], "properties": {"id": {"type": "string"}, "value": {"type": "number", "maximum": 100}}}`

func node(t *testing.T, more map[string]any) *Node {
	t.Helper()
	config := map[string]any{"schema": schema}
	for k, v := range more {
		config[k] = v
	}
	n := &Node{}
	require.NoError(t, n.SetConfig(config))
	return n
}

// receive returns what came out on the two outputs.
func receive(t *testing.T, n *Node, wired bool, msg registry.Msg) (valid, invalid registry.Msg, err error) {
	t.Helper()
	rt := registry.NewNodeRuntime(registry.RuntimeOptions{Wired: func(port int) bool { return port == portValid || wired }})
	rec := &nodetest.Recorder{}
	err = n.Receive(registry.WithRuntime(context.Background(), rt), msg, rec)
	for _, sent := range rec.All() {
		if sent.Port == portValid {
			valid = sent.Msg
		} else {
			invalid = sent.Msg
		}
	}
	return valid, invalid, err
}

func TestReceive(t *testing.T) {
	n := node(t, nil)
	in := registry.Msg{"payload": map[string]any{"id": "m1", "value": 1.0}, "topic": "t", "validation": "of another node"}
	valid, invalid, err := receive(t, n, true, in)
	require.NoError(t, err)
	assert.Nil(t, invalid)
	assert.Equal(t, registry.Msg{"payload": map[string]any{"id": "m1", "value": 1.0}, "topic": "t"}, valid)

	valid, invalid, err = receive(t, n, true, registry.Msg{"payload": map[string]any{"id": "m1", "value": 200.0}})
	require.NoError(t, err)
	assert.Nil(t, valid)
	assert.Equal(t, map[string]any{"id": "m1", "value": 200.0}, invalid["payload"])
	info := invalid["validation"].(map[string]any)
	assert.Contains(t, info["error"], "/value: ")
	assert.Equal(t, "/value", info["problems"].([]any)[0].(map[string]any)["path"])

	_, invalid, err = receive(t, n, true, registry.Msg{})
	require.NoError(t, err)
	assert.Equal(t, "msg.payload does not exist", invalid["validation"].(map[string]any)["error"])
}

func TestReceive_FailsWithoutASecondWire(t *testing.T) {
	valid, invalid, err := receive(t, node(t, nil), false, registry.Msg{"payload": 1.0})
	assert.Nil(t, valid)
	assert.Nil(t, invalid)
	require.ErrorContains(t, err, "validate: ")
	assert.True(t, registry.IsPermanent(err), "trying again is no use")
}

func TestReceive_Text(t *testing.T) {
	_, invalid, err := receive(t, node(t, nil), true, registry.Msg{"payload": `{"id":"m1"}`})
	require.NoError(t, err)
	assert.NotNil(t, invalid, "a text is no object")

	n := node(t, map[string]any{"parseText": true})
	for _, payload := range []any{`{"id":"m1"}`, []byte(`{"id":"m1"}`), map[string]any{"id": "m1"}} {
		valid, _, err := receive(t, n, true, registry.Msg{"payload": payload})
		require.NoError(t, err)
		assert.Equal(t, map[string]any{"id": "m1"}, valid["payload"])
	}
	for _, payload := range []any{`{"id"`, `{"id":1}`, `{"id":"a"} {"id":"b"}`, ""} {
		_, invalid, err := receive(t, n, true, registry.Msg{"payload": payload})
		require.NoError(t, err)
		require.NotNil(t, invalid, payload)
		assert.Equal(t, payload, invalid["payload"], "as it came")
	}
}

func TestReceive_OtherProperty(t *testing.T) {
	n := node(t, map[string]any{"property": map[string]any{"type": "msg", "path": "data.reading"}, "parseText": true})
	valid, _, err := receive(t, n, true, registry.Msg{"data": map[string]any{"reading": `{"id":"x"}`}})
	require.NoError(t, err)
	assert.Equal(t, map[string]any{"reading": map[string]any{"id": "x"}}, valid["data"])
}

func TestSetConfig_Errors(t *testing.T) {
	for _, text := range []string{"", "  ", "{", `{"type": 5}`, `{"$ref": "file:///etc/passwd"}`} {
		assert.ErrorContains(t, (&Node{}).SetConfig(map[string]any{"schema": text}), "validate: ", text)
	}
}
