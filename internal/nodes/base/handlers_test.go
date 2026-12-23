package base

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestHandlers(t *testing.T) {
	var h Handlers[func() string]
	call := func() (out string) {
		for _, f := range h.All() {
			out += f()
		}
		return out
	}
	assert.Empty(t, call())
	same := func() string { return "a" }
	first := h.Add(same)
	h.Add(func() string { return "b" })
	h.Add(same)
	assert.Equal(t, "aba", call())
	first()
	first()
	assert.Equal(t, "ba", call())
}
