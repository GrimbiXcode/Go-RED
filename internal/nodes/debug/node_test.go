package debug

import (
	"testing"

	"github.com/GrimbiXcode/Go-RED/internal/nodes/nodetest"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func configured(t *testing.T, config map[string]any) *Node {
	t.Helper()
	n := newNode().(*Node)
	require.NoError(t, n.SetConfig(config))
	return n
}

func TestSetConfig(t *testing.T) {
	n := configured(t, nil)
	assert.Equal(t, &Node{Enabled: true, Output: OutputPayload}, n)

	n = configured(t, map[string]any{"enabled": false, "output": "full", "outputToConsole": true})
	assert.Equal(t, &Node{Enabled: false, Output: OutputFull, OutputToConsole: true}, n)

	assert.Error(t, newNode().SetConfig(map[string]any{"output": "msg.topic"}))
}

func TestReceiveWritesToTheSidebar(t *testing.T) {
	cases := map[string]struct {
		config map[string]any
		msg    registry.Msg
		want   []registry.DebugOutput
	}{
		"payload": {
			nil,
			registry.Msg{"payload": 42.0, "topic": "t"},
			[]registry.DebugOutput{{Payload: 42.0, Topic: "t"}},
		},
		"full message": {
			map[string]any{"output": "full"},
			registry.Msg{"payload": 1.0},
			[]registry.DebugOutput{{Payload: registry.Msg{"payload": 1.0}}},
		},
		"payload mode without a payload shows the message": {
			nil,
			registry.Msg{"other": true},
			[]registry.DebugOutput{{Payload: registry.Msg{"other": true}}},
		},
		"disabled": {map[string]any{"enabled": false}, registry.Msg{"payload": 1.0}, nil},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			var got []registry.DebugOutput
			rt := registry.NewNodeRuntime(registry.RuntimeOptions{Debug: func(o registry.DebugOutput) { got = append(got, o) }})
			rec, err := nodetest.Run(nodetest.Context(rt), configured(t, tc.config), tc.msg)
			require.NoError(t, err)
			assert.Equal(t, tc.want, got)
			assert.Zero(t, rec.Len(), "debug is a sink")
		})
	}
}

func TestReceiveWithoutRuntime(t *testing.T) {
	_, err := nodetest.Run(nil, configured(t, map[string]any{"outputToConsole": true}), registry.Msg{"payload": "x"})
	assert.NoError(t, err)
}
