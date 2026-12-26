package instance

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/GrimbiXcode/Go-RED/internal/instance"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

type output struct{ sent []registry.Msg }

func (o *output) Send(_ int, msg registry.Msg) { o.sent = append(o.sent, msg) }

func TestWritesTheIdentity(t *testing.T) {
	labels := map[string]string{"line": "1"}
	instance.Set(instance.Identity{ID: "abc", Name: "Press 1", Labels: labels})
	t.Cleanup(func() { instance.Set(instance.Identity{}) })

	n := &Node{}
	require.NoError(t, n.SetConfig(map[string]any{"property": map[string]any{"type": "msg", "path": "payload.from"}}))
	out := &output{}
	require.NoError(t, n.Receive(context.Background(), registry.Msg{"payload": map[string]any{"v": 1.0}}, out))
	from := out.sent[0]["payload"].(map[string]any)["from"].(map[string]any)
	assert.Equal(t, "abc", from["id"])
	assert.Equal(t, "Press 1", from["name"])
	assert.Equal(t, map[string]any{"line": "1"}, from["labels"])

	// A node behind it may change its message, not the identity.
	from["labels"].(map[string]any)["line"] = "2"
	assert.Equal(t, "1", labels["line"])
	assert.Error(t, (&Node{}).SetConfig(map[string]any{"property": map[string]any{"type": "msg", "path": ""}}))
}
