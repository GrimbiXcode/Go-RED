package instance

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestCheck(t *testing.T) {
	assert.NoError(t, Check("", nil))
	assert.NoError(t, Check("Presse 1 – Süd", map[string]string{"line": "1", "plant_name": "Berlin"}))
	assert.Error(t, Check("a\nb", nil))
	assert.Error(t, Check(strings.Repeat("a", 101), nil))
	for _, key := range []string{"", "1a", "a-b", "name", "ID", "__x"} {
		assert.Error(t, Check("", map[string]string{key: "x"}), key)
	}
	assert.Error(t, Check("", map[string]string{"line": "1", "Line": "2"}), "GR_LABEL_LINE would be both")
}

func TestEnv(t *testing.T) {
	id := Identity{ID: "abc", Labels: map[string]string{"line": "1"}}
	v, ok := id.Env("GR_LABEL_LINE")
	assert.True(t, ok)
	assert.Equal(t, "1", v)
	v, _ = id.Env("GR_INSTANCE_ID")
	assert.Equal(t, "abc", v)
	for _, name := range []string{"GR_INSTANCE_NAME", "GR_LABEL_X", "GR_LABEL_line", "HOME"} {
		_, ok = id.Env(name)
		assert.False(t, ok, name)
	}
}
