package base

import (
	"math"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

func TestState(t *testing.T) {
	type state struct {
		At    time.Time `json:"at"`
		Count int       `json:"count"`
	}
	store := registry.NewMemoryContext()
	kept := state{At: time.Date(2026, 1, 31, 12, 0, 0, 5, time.UTC), Count: 3}
	KeepState(store, "k", kept)
	plain, _ := store.Get("k")
	assert.Equal(t, map[string]any{"at": "2026-01-31T12:00:00.000000005Z", "count": 3.0}, plain)

	var got state
	require.True(t, LoadState(store, "k", &got))
	assert.Equal(t, kept, got)

	assert.False(t, LoadState(store, "other", &got))
	store.Set("k", "nonsense")
	assert.False(t, LoadState(store, "k", &got))
	KeepState(store, "bad", math.NaN())
	_, ok := store.Get("bad")
	assert.False(t, ok, "what JSON cannot hold is not kept")

	KeepState(nil, "k", kept)
	assert.False(t, LoadState(nil, "k", &got))
}

func TestReading(t *testing.T) {
	for v, want := range map[any]float64{1.5: 1.5, 3: 3, " 2.5 ": 2.5, "1e3": 1000} {
		got, ok := ToReading(v)
		assert.True(t, ok, "%v", v)
		assert.Equal(t, want, got)
	}
	for _, v := range []any{nil, true, "", "x", "NaN", "inf", math.Inf(1)} {
		_, ok := ToReading(v)
		assert.False(t, ok, "%v", v)
	}
	assert.Equal(t, "nothing", Quoted(nil))
	assert.Equal(t, `"x"`, Quoted("x"))
	assert.Len(t, []rune(Quoted(make([]int, 100))), 43)
}
