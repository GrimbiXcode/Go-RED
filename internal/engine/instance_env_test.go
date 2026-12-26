package engine

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/GrimbiXcode/Go-RED/internal/instance"
)

func TestNodesSeeTheInstance(t *testing.T) {
	instance.Set(instance.Identity{ID: "x", Labels: map[string]string{"line": "1"}})
	t.Cleanup(func() { instance.Set(instance.Identity{}) })
	env := withBuiltins(map[string]string{"NR_FLOW_ID": "f"}, func(name string) (envValue, bool) { return envValue{text: "own"}, true })
	for name, want := range map[string]string{"GR_LABEL_LINE": "1", "GR_INSTANCE_ID": "x", "NR_FLOW_ID": "f", "GR_LABEL_OTHER": "own"} {
		got, _ := env.public(name)
		assert.Equal(t, want, got, name)
	}
}
