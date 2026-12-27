package logixplc

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/GrimbiXcode/Go-RED/internal/logix"
	"github.com/GrimbiXcode/Go-RED/internal/logix/logixtest"
)

func TestConfig(t *testing.T) {
	tag := func(fields map[string]any) map[string]any {
		return map[string]any{"host": "plc", "tags": []any{fields}}
	}
	for name, config := range map[string]map[string]any{
		"no host":         {},
		"port":            {"host": "plc", "port": 70000.0},
		"slot":            {"host": "plc", "slot": -1.0},
		"route":           {"host": "plc", "cpu": "route", "route": "1"},
		"cpu":             {"host": "plc", "cpu": "x"},
		"writes":          {"host": "plc", "writes": "all"},
		"timeout":         {"host": "plc", "timeoutMs": -1.0},
		"value":           {"host": "plc", "tags": []any{"x"}},
		"value: nothing":  tag(map[string]any{}),
		"value: address":  tag(map[string]any{"name": "a", "address": "A..B"}),
		"value: type":     tag(map[string]any{"name": "a", "address": "A", "type": "real"}),
		"value: elements": tag(map[string]any{"name": "a", "address": "A", "count": 0.0}),
		"value: factor 0": tag(map[string]any{"name": "a", "address": "A", "scale": 0.0}),
		"value: twice":    {"host": "plc", "tags": []any{map[string]any{"name": "a", "address": "A"}, map[string]any{"address": "a"}}},
	} {
		assert.Error(t, (&Node{}).SetConfig(config), name)
	}
	n := &Node{}
	for want, config := range map[string]map[string]any{
		"\x01\x00": {}, "\x01\x03": {"slot": 3.0}, "": {"cpu": "micro"}, "\x01\x02\x02\x05": {"cpu": "route", "route": "1,2,2,5"},
	} {
		config["host"] = "plc"
		require.NoError(t, n.SetConfig(config))
		assert.Equal(t, want, n.settings.route)
	}
	assert.Equal(t, "plc:44818", n.Target())
	_, err := n.Tags(nil)
	assert.Error(t, err)
	require.NoError(t, n.SetConfig(tag(map[string]any{"address": " Speed "})))
	tags, err := n.Tags([]string{"Speed"})
	require.NoError(t, err)
	assert.Equal(t, "Speed", tags[0].Address.String())
}

func TestSharedConnectionAndPermissions(t *testing.T) {
	plc := logixtest.New(t, logixtest.Options{Route: logix.Slot(0)})
	plc.Set("A", 0xc4, 4, 0, 0, 0, 0)
	open := func(writes string, timeout float64) *Node {
		n := &Node{}
		require.NoError(t, n.SetConfig(map[string]any{"host": "127.0.0.1", "port": float64(plc.Port()), "writes": writes, "timeoutMs": timeout, "tags": []any{map[string]any{"address": "A"}}}))
		require.NoError(t, n.Open(nil))
		t.Cleanup(func() { _ = n.Close() })
		return n
	}
	off, on, other := open("off", 2000), open("tags", 2000), open("tags", 2001)
	list, err := on.Tags(nil)
	require.NoError(t, err)
	w := []logix.Write{{Tag: list[0], Value: 5.0}}
	assert.ErrorIs(t, off.Write(t.Context(), w), ErrReadOnly)
	assert.Zero(t, plc.Accepted())
	require.NoError(t, on.Write(t.Context(), w))
	values, err := off.Read(t.Context(), list)
	require.NoError(t, err)
	assert.Equal(t, map[string]any{"A": 5.0}, values)
	assert.Equal(t, 1, plc.Accepted(), "one connection for equal settings")
	require.NoError(t, other.Write(t.Context(), w))
	assert.Equal(t, 2, plc.Accepted())

	require.NoError(t, on.Close())
	_, err = off.Read(t.Context(), list)
	assert.NoError(t, err, "others still use it")
	require.NoError(t, off.Close())
	require.NoError(t, off.Close(), "twice does no harm")
	_, err = off.Read(t.Context(), list)
	assert.Error(t, err)
}
