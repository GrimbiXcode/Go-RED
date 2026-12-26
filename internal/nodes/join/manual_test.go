package join

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/GrimbiXcode/Go-RED/internal/nodes/nodetest"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

func manual(t *testing.T, config map[string]any) *Node {
	t.Helper()
	config["mode"] = ModeManual
	n := &Node{}
	require.NoError(t, n.SetConfig(config))
	return n
}

func path(p string) map[string]any { return map[string]any{"type": "msg", "path": p} }

// joined sends messages through n and returns what came out.
func joined(t *testing.T, n *Node, msgs ...registry.Msg) []registry.Msg {
	t.Helper()
	rec := &nodetest.Recorder{}
	for _, msg := range msgs {
		require.NoError(t, n.Receive(context.Background(), msg, rec))
	}
	out := []registry.Msg{}
	for _, s := range rec.All() {
		out = append(out, s.Msg)
	}
	return out
}

func TestManual_Build(t *testing.T) {
	for _, tt := range []struct {
		name   string
		config map[string]any
		msgs   []registry.Msg
		want   registry.Msg
	}{
		{"array", map[string]any{"count": 2.0},
			[]registry.Msg{{"payload": 1.0, "a": 1.0, "b": 1.0}, {"payload": "x", "b": 2.0, "parts": map[string]any{"id": "p"}}},
			registry.Msg{"payload": []any{1.0, "x"}, "a": 1.0, "b": 2.0}},
		{"object", map[string]any{"build": "object", "count": 2.0},
			[]registry.Msg{{"topic": "t", "payload": 1.0}, {"topic": "t", "payload": 2.0}, {"topic": 7.0, "payload": 3.0}},
			registry.Msg{"topic": 7.0, "payload": map[string]any{"t": 2.0, "7": 3.0}}},
		{"object by another key, from another place", map[string]any{"build": "object", "count": 2.0, "key": path("m.name"), "property": path("payload.v")},
			[]registry.Msg{{"m": map[string]any{"name": "a"}, "payload": map[string]any{"v": 1.0}}, {"m": map[string]any{"name": "b"}, "payload": map[string]any{"v": 2.0, "w": 3.0}}},
			registry.Msg{"m": map[string]any{"name": "b"}, "payload": map[string]any{"v": map[string]any{"a": 1.0, "b": 2.0}, "w": 3.0}}},
		{"merged", map[string]any{"build": "merged", "count": 3.0},
			[]registry.Msg{{"payload": map[string]any{"a": 1.0, "b": 1.0}}, {"payload": map[string]any{"b": 2.0}}, {"payload": map[string]any{"c": 3.0}}},
			registry.Msg{"payload": map[string]any{"a": 1.0, "b": 2.0, "c": 3.0}}},
		{"text", map[string]any{"build": "string", "count": 3.0, "separator": `;\n`},
			[]registry.Msg{{"payload": "a"}, {"payload": 1.5}, {"payload": []byte("c")}},
			registry.Msg{"payload": "a;\n1.5;\nc"}},
		{"buffer", map[string]any{"build": "buffer", "count": 2.0, "separator": `\xff`},
			[]registry.Msg{{"payload": "a"}, {"payload": []byte{1}}},
			registry.Msg{"payload": []byte{'a', 0xff, 1}}},
		{"whole messages", map[string]any{"whole": true, "count": 2.0},
			[]registry.Msg{{"payload": 1.0}, {"payload": 2.0, "a": 1.0}},
			registry.Msg{"a": 1.0, "payload": []any{map[string]any{"payload": 1.0}, map[string]any{"payload": 2.0, "a": 1.0}}}},
		{"whole messages merged", map[string]any{"build": "merged", "whole": true},
			[]registry.Msg{{"payload": 1.0}, {"a": 1.0, "complete": true}},
			registry.Msg{"a": 1.0, "payload": map[string]any{"payload": 1.0, "a": 1.0}}},
		{"completed, with a value", map[string]any{}, []registry.Msg{{"payload": 1.0}, {"payload": 2.0, "complete": true}},
			registry.Msg{"payload": []any{1.0, 2.0}}},
		{"completed, without one", map[string]any{"build": "object", "count": 5.0}, []registry.Msg{{"topic": "a", "payload": 1.0}, {"complete": true}},
			registry.Msg{"topic": "a", "payload": map[string]any{"a": 1.0}}},
		{"completed, but empty", map[string]any{}, []registry.Msg{{"complete": true}}, registry.Msg{"payload": []any{}}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			n := manual(t, tt.config)
			out := joined(t, n, tt.msgs...)
			require.Len(t, out, 1)
			assert.Equal(t, tt.want, out[0])
			assert.Empty(t, n.groups)
		})
	}
}

func TestManual_Groups(t *testing.T) {
	n := manual(t, map[string]any{"count": 2.0, "groupBy": path("machine")})
	msg := func(machine any, v float64) registry.Msg { return registry.Msg{"machine": machine, "payload": v} }
	out := joined(t, n, msg("a", 1), msg("b", 2), msg(3.0, 3), registry.Msg{"payload": 4.0}, msg("b", 5), msg(3.0, 6), msg("a", 7))
	require.Len(t, out, 3)
	assert.Equal(t, registry.Msg{"machine": "b", "payload": []any{2.0, 5.0}}, out[0])
	assert.Equal(t, registry.Msg{"machine": 3.0, "payload": []any{3.0, 6.0}}, out[1])
	assert.Equal(t, registry.Msg{"machine": "a", "payload": []any{1.0, 7.0}}, out[2])

	joined(t, n, msg("a", 1), registry.Msg{"machine": "b", "reset": true})
	assert.Len(t, n.groups, 2)
	joined(t, n, registry.Msg{"machine": "a", "reset": true})
	assert.Len(t, n.groups, 1)
	joined(t, n, registry.Msg{"reset": true})
	assert.Empty(t, n.groups)
}

func TestManual_Parts(t *testing.T) {
	msgs := func() []registry.Msg {
		return []registry.Msg{partsMsg("a", 0, 0, "string", 1.0, nil), partsMsg("b", 0, 1, "string", 2.0, nil), partsMsg("a", 1, 2, "string", 3.0, nil)}
	}
	out := joined(t, manual(t, map[string]any{"useParts": true}), msgs()...)
	require.Len(t, out, 2)
	assert.Equal(t, []any{2.0}, out[0]["payload"])
	assert.Equal(t, []any{1.0, 3.0}, out[1]["payload"])

	assert.Empty(t, joined(t, manual(t, map[string]any{}), msgs()...), "not without the setting")
}

func TestManual_Accumulate(t *testing.T) {
	n := manual(t, map[string]any{"build": "object", "count": 2.0, "accumulate": true})
	msg := func(topic string, v float64) registry.Msg {
		return registry.Msg{"topic": topic, "payload": map[string]any{"v": v}}
	}
	out := joined(t, n, msg("a", 1), msg("b", 2), msg("a", 3))
	require.Len(t, out, 2)
	assert.Equal(t, map[string]any{"a": map[string]any{"v": 1.0}, "b": map[string]any{"v": 2.0}}, out[0]["payload"])
	out[1]["payload"].(map[string]any)["a"].(map[string]any)["v"] = 9.0
	out = joined(t, n, msg("c", 4), registry.Msg{"complete": true}, msg("a", 5))
	require.Len(t, out, 2)
	want := map[string]any{"a": map[string]any{"v": 3.0}, "b": map[string]any{"v": 2.0}, "c": map[string]any{"v": 4.0}}
	assert.Equal(t, want, out[0]["payload"], "the messages share nothing with what is collected")
	assert.Equal(t, want, out[1]["payload"])
	assert.Len(t, n.groups, 1, "after msg.complete it starts anew")
}

func TestManual_Errors(t *testing.T) {
	for name, tt := range map[string]struct {
		config map[string]any
		msg    registry.Msg
		want   string
	}{
		"nothing to collect": {map[string]any{}, registry.Msg{"a": 1.0}, "join: the message has no msg.payload"},
		"no key":             {map[string]any{"build": "object"}, registry.Msg{"payload": 1.0}, "join: the message has no key in msg.topic"},
		"not an object":      {map[string]any{"build": "merged"}, registry.Msg{"payload": 1.0}, "join: only objects can be merged, not float64"},
	} {
		t.Run(name, func(t *testing.T) {
			n := manual(t, tt.config)
			_, err := nodetest.Run(context.Background(), n, tt.msg)
			assert.EqualError(t, err, tt.want)
			assert.Empty(t, n.groups)
		})
	}
	for _, config := range []map[string]any{{"build": "x"}, {"count": -1.0}, {"separator": `\x`}, {"build": "string", "whole": true}} {
		config["mode"] = ModeManual
		assert.Error(t, (&Node{}).SetConfig(config), "%v", config)
	}
}

func TestManual_TimeLimit(t *testing.T) {
	send := func(t *testing.T, n *limited, msg registry.Msg) {
		t.Helper()
		require.NoError(t, n.Receive(n.ctx, msg, &n.out))
	}
	t.Run("without a number it is the end", func(t *testing.T) {
		withLimit(t, map[string]any{"mode": ModeManual}, func(n *limited) {
			send(t, n, registry.Msg{"payload": 1.0})
			n.after(59 * time.Second)
			send(t, n, registry.Msg{"payload": 2.0})
			assert.Zero(t, n.out.Len())
			n.after(2 * time.Second)
			assert.Equal(t, registry.Msg{"payload": []any{1.0, 2.0}}, n.out.Last())
			send(t, n, registry.Msg{"payload": 3.0})
			n.after(61 * time.Second)
			assert.Equal(t, registry.Msg{"payload": []any{3.0}}, n.out.Last())
			assert.Empty(t, n.errors())
			assert.Empty(t, n.groups)
		})
	})
	t.Run("too few are an error", func(t *testing.T) {
		withLimit(t, map[string]any{"mode": ModeManual, "count": 3.0, "groupBy": path("m")}, func(n *limited) {
			send(t, n, registry.Msg{"payload": 1.0, "m": "x"})
			n.after(61 * time.Second)
			assert.Equal(t, []string{`join: only 1 of 3 messages came within 1m0s for "x"`}, n.errors())
			assert.Zero(t, n.out.Len())
			assert.Empty(t, n.groups)
		})
	})
	t.Run("or sent", func(t *testing.T) {
		withLimit(t, map[string]any{"mode": ModeManual, "count": 3.0, "onTimeout": "send"}, func(n *limited) {
			send(t, n, registry.Msg{"payload": 1.0})
			n.after(61 * time.Second)
			assert.Equal(t, registry.Msg{"payload": []any{1.0}, "incomplete": map[string]any{"received": 1.0, "count": 3.0}}, n.out.Last())
		})
	})
	t.Run("not once an accumulated group has its number", func(t *testing.T) {
		withLimit(t, map[string]any{"mode": ModeManual, "build": "object", "count": 1.0, "accumulate": true}, func(n *limited) {
			send(t, n, registry.Msg{"topic": "a", "payload": 1.0})
			n.after(time.Hour)
			send(t, n, registry.Msg{"topic": "b", "payload": 2.0})
			assert.Equal(t, map[string]any{"a": 1.0, "b": 2.0}, n.out.Last()["payload"])
			assert.Empty(t, n.errors())
		})
	})
}
