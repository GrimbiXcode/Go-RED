package msgschema

import (
	"math"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const reading = `{"type": "object", "required": ["id", "value"], "additionalProperties": false, "properties": {
	"id": {"type": "string", "pattern": "^m[0-9]+$"}, "value": {"type": "number", "maximum": 100}, "count": {"type": "integer"},
	"at": {"type": "string", "format": "date-time"}, "tags": {"type": "array", "items": {"type": "string"}}, "a/b~c": {"type": "null"}}}`

func paths(list []Problem) []string {
	out := []string{}
	for _, p := range list {
		out = append(out, p.Path)
	}
	return out
}

func TestCheck(t *testing.T) {
	s, err := Compile(reading)
	require.NoError(t, err)
	with := func(more map[string]any) map[string]any {
		v := map[string]any{"id": "m1", "value": 1.0}
		for k, x := range more {
			v[k] = x
		}
		return v
	}
	for name, c := range map[string]struct {
		value any
		want  []string
	}{
		"fits":                {with(nil), []string{}},
		"other Go types":      {with(map[string]any{"count": int64(1) << 60, "tags": []string{"a"}, "at": time.Now()}), []string{}},
		"whole float":         {with(map[string]any{"count": 3.0}), []string{}},
		"fraction":            {with(map[string]any{"count": 3.5}), []string{"/count"}},
		"missing":             {map[string]any{"id": "m1"}, []string{"/"}},
		"too much":            {with(map[string]any{"value": 101.0}), []string{"/value"}},
		"pattern":             {with(map[string]any{"id": "x"}), []string{"/id"}},
		"unknown property":    {with(map[string]any{"color": 1.0}), []string{"/"}},
		"in a list":           {with(map[string]any{"tags": []any{"a", 2.0}}), []string{"/tags/1"}},
		"no time":             {with(map[string]any{"at": "yesterday"}), []string{"/at"}},
		"escaped name":        {with(map[string]any{"a/b~c": 1.0}), []string{"/a~1b~0c"}},
		"buffer":              {with(map[string]any{"value": []byte{1}}), []string{"/value"}},
		"NaN":                 {with(map[string]any{"value": math.NaN()}), []string{"/value"}},
		"function":            {with(map[string]any{"value": func() {}}), []string{"/value"}},
		"nothing":             {nil, []string{"/"}},
		"text, not an object": {`{"id": "m1", "value": 1}`, []string{"/"}},
	} {
		list, err := s.Check(c.value)
		require.NoError(t, err, name)
		assert.Equal(t, c.want, paths(list), "%s: %v", name, list)
	}

	loop := map[string]any{}
	loop["self"] = loop
	list, err := s.Check(loop)
	require.NoError(t, err)
	assert.Equal(t, []Problem{{"/", "nested too deeply"}}, list)
}

func TestCheckJSON(t *testing.T) {
	s, err := Compile(reading)
	require.NoError(t, err)
	list, err := s.CheckJSON([]byte(`{"id": "m1", "value": 200}`))
	require.NoError(t, err)
	assert.Equal(t, []string{"/value"}, paths(list))
	assert.Contains(t, list[0].String(), "/value: ")
	_, err = s.CheckJSON([]byte(`{"id"`))
	assert.Error(t, err)
}

func TestCheck_TellsOnlyTheFirstProblems(t *testing.T) {
	s, err := Compile(`{"items": {"type": "string"}}`)
	require.NoError(t, err)
	list, err := s.Check(make([]any, 1000))
	require.NoError(t, err)
	assert.Len(t, list, maxProblems)
}

func TestCompile_Errors(t *testing.T) {
	for _, text := range []string{"", "{", `{"type": "nonsense"}`, `{"$ref": "file:///etc/passwd"}`, `{"$ref": "http://127.0.0.1/s.json"}`, `{"pattern": "("}`} {
		_, err := Compile(text)
		assert.Error(t, err, text)
	}
	_, err := Compile(`{"$defs": {"n": {"type": "number"}}, "$ref": "#/$defs/n"}`)
	assert.NoError(t, err)
}
