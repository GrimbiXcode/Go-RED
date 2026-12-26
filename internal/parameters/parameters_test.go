package parameters

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestNew(t *testing.T) {
	set, err := New([]Parameter{{Name: "PORT", Kind: Number, Value: 502.0}, {Name: "HOST", Kind: Text, Value: "a"}, {Name: "on", Kind: Boolean, Value: true}, {Name: "PASS", Kind: Secret, Value: "pw"}})
	require.NoError(t, err)
	assert.Equal(t, "HOST", set.All()[0].Name)
	for name, want := range map[string]string{"PORT": "502", "HOST": "a", "on": "true", "PASS": "pw"} {
		p, ok := set.Get(name)
		assert.True(t, ok)
		assert.Equal(t, want, p.Text())
	}
	raw, err := json.Marshal(set)
	require.NoError(t, err)
	assert.NotContains(t, string(raw)+fmt.Sprint(set), "pw")

	for want, list := range map[string][]Parameter{
		"does not begin with a digit": {{Name: "1a", Kind: Text, Value: ""}},
		"set by the server":           {{Name: "GR_X", Kind: Text, Value: ""}},
		"the value is no number":      {{Name: "A", Kind: Number, Value: "5"}},
		"the value is no boolean":     {{Name: "A", Kind: Boolean}},
		"a secret needs a value":      {{Name: "A", Kind: Secret, Value: ""}},
		"unknown kind":                {{Name: "A", Kind: "x", Value: ""}},
		"is there twice":              {{Name: "A", Kind: Text, Value: ""}, {Name: "A", Kind: Text, Value: ""}},
		"the value is too long":       {{Name: "A", Kind: Text, Value: strings.Repeat("x", maxValue+1)}},
		"the description is too long": {{Name: "A", Kind: Text, Value: "", Description: strings.Repeat("x", maxDescription+1)}},
	} {
		_, err := New(list)
		assert.ErrorIs(t, err, ErrInvalid)
		assert.ErrorContains(t, err, want)
	}
}

func TestDiff(t *testing.T) {
	a, err := New([]Parameter{{Name: "SAME", Kind: Text, Value: "5"}, {Name: "OTHER", Kind: Text, Value: "x"}, {Name: "GONE", Kind: Text, Value: ""}, {Name: "HIDDEN", Kind: Text, Value: "p"}})
	require.NoError(t, err)
	b, err := New([]Parameter{{Name: "SAME", Kind: Number, Value: 5.0, Description: "d"}, {Name: "OTHER", Kind: Text, Value: "y"}, {Name: "NEW", Kind: Text, Value: ""}, {Name: "HIDDEN", Kind: Secret, Value: "p"}})
	require.NoError(t, err)
	assert.Equal(t, map[string]bool{"OTHER": true, "GONE": true, "NEW": true, "HIDDEN": true}, a.Diff(b))
	var none *Set
	assert.Len(t, none.Diff(a), 4)
	assert.Empty(t, none.Diff(nil))
	_, ok := none.Get("SAME")
	assert.False(t, ok)
}
