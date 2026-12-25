package base

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

func TestBuffer(t *testing.T) {
	assert.Nil(t, Buffer(nil)(map[string]any{"bufferParallel": 5.0}), "off")
	assert.Equal(t, map[string]any{"buffer": true, "parallel": 5.0, "attempts": 0.0, "maxAgeMs": 0.0, "maxMessages": 100000.0, "maxMB": 100.0, "full": "reject"},
		Buffer(nil)(map[string]any{"buffer": true, "bufferParallel": 5.0}))
	assert.Equal(t, 7.0, Buffer(func(Config) int { return 7 })(map[string]any{"buffer": true})["parallel"])

	s := AddBuffer(registry.Schema{Properties: map[string]registry.Property{"url": {Order: 1}}}, 2, true)
	assert.Len(t, s.Properties, 8)
	defaults := map[string]any{}
	for name, p := range s.Properties {
		defaults[name] = p.Default
	}
	defaults["buffer"] = true
	assert.Equal(t, Buffer(nil)(map[string]any{"buffer": true}), Buffer(nil)(defaults), "what the dialog shows is what counts")
}
