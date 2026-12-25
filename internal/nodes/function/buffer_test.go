package function

import (
	_ "embed"
	"encoding/json"
	"testing"
	"time"

	"github.com/dop251/goja"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

// Expressions and what Node.js 22 makes of them.
//
//go:embed testdata/buffer.json
var bufferCases []byte

func TestBuffer_LikeInNodeJS(t *testing.T) {
	var cases [][2]any
	require.NoError(t, json.Unmarshal(bufferCases, &cases))
	n := &Node{vm: goja.New()}
	n.conv = &converter{vm: n.vm}
	n.installBuffer()
	for _, c := range cases {
		got, err := n.vm.RunString(c[0].(string))
		if assert.NoError(t, err, c[0]) {
			v, err := n.conv.fromJS(got)
			require.NoError(t, err)
			assert.Equal(t, c[1], v, c[0])
		}
	}
}

func TestBuffer_InAMessage(t *testing.T) {
	h := newHarness(t, map[string]any{"code": `
		if (!Buffer.isBuffer(msg.payload)) throw new Error("no Buffer");
		msg.value = msg.payload.readInt16BE(1) / 10;
		msg.large = msg.raw.length;
		msg.payload = Buffer.concat([Buffer.from([2]), Buffer.from("on")]);
		msg.part = msg.raw.subarray(0, 2);
		return msg;`})
	raw := make([]byte, 2*lazyBytes)
	in := []byte{9, 0xff, 0x9c}
	require.NoError(t, h.receive(registry.Msg{"payload": in, "raw": raw}))
	out := h.rec.WaitFor(t, 1, 5*time.Second)[0].Msg
	assert.Equal(t, -10.0, out["value"])
	assert.Equal(t, float64(len(raw)), out["large"])
	assert.Equal(t, []byte("\x02on"), out["payload"])
	assert.Equal(t, []byte{0, 0}, out["part"])
	assert.Equal(t, []byte{9, 0xff, 0x9c}, in, "the message that came in stays")
}
