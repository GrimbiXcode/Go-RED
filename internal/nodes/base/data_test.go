package base

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestDecodeData(t *testing.T) {
	binary := []byte{0xff, 0x00}
	for _, c := range []struct {
		datatype string
		data     []byte
		want     any
	}{
		{"", []byte("21.5"), "21.5"},
		{DataAuto, []byte("{}"), "{}"},
		{DataAuto, []byte{}, ""},
		{DataAuto, binary, binary},
		{DataAutoDetect, []byte(`{"a":1}`), map[string]any{"a": 1.0}},
		{DataAutoDetect, []byte("on"), "on"},
		{DataAutoDetect, binary, binary},
		{DataText, []byte("a\xffb"), "a\ufffdb"},
		{DataBuffer, []byte("text"), []byte("text")},
		{DataJSON, []byte("[1]"), []any{1.0}},
		{DataBase64, binary, "/wA="},
	} {
		got, err := DecodeData(c.data, c.datatype)
		require.NoError(t, err)
		assert.Equal(t, c.want, got, "%s %q", c.datatype, c.data)
	}
	_, err := DecodeData([]byte("on"), DataJSON)
	assert.ErrorContains(t, err, "not JSON")
}

func TestToString_Buffer(t *testing.T) {
	assert.Equal(t, "on", ToString([]byte("on")))
	assert.Equal(t, "a\ufffd", ToString([]byte("a\xff")))
}
