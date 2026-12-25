package dto

import (
	"encoding/json"
	"math"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/GrimbiXcode/Go-RED/internal/engine"
)

func TestFailedToWire(t *testing.T) {
	msg := map[string]any{"payload": []any{[]byte("ab"), math.NaN(), map[string]any{"max": math.Inf(-1)}}, "n": 1.5}
	data, err := json.Marshal(FailedToWire(engine.FailedMessage{
		ID: 9007199254740993, Node: "sub/n", Type: "function", At: time.Unix(1, 0), Error: "e", Msg: msg,
	}))
	require.NoError(t, err)
	assert.JSONEq(t, `{"id":"9007199254740993","at":"1970-01-01T00:00:01Z","nodeId":"sub/n","nodeType":"function","error":"e",
		"msg":{"payload":[{"type":"Buffer","length":2,"base64":"YWI="},"NaN",{"max":"-Inf"}],"n":1.5}}`, string(data))
	assert.Equal(t, []byte("ab"), msg["payload"].([]any)[0], "the message itself stays as it is")
}
