package typedvalue

import (
	"context"
	"regexp"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type mapStore map[string]interface{}

func (m mapStore) Get(key string) (interface{}, bool) { v, ok := m[key]; return v, ok }
func (m mapStore) Set(key string, v interface{})      { m[key] = v }
func (m mapStore) Delete(key string)                  { delete(m, key) }

func TestDateResolvesTheCurrentTime(t *testing.T) {
	now := time.Date(2026, 12, 16, 10, 30, 0, 123e6, time.FixedZone("CET", 3600))
	r := Resolver{Now: func() time.Time { return now }}

	v, err := Value{Type: TypeDate}.Resolve(r)
	require.NoError(t, err)
	assert.Equal(t, float64(now.UnixMilli()), v)

	v, err = Value{Type: TypeDate, Value: "iso"}.Resolve(r)
	require.NoError(t, err)
	assert.Equal(t, "2026-12-16T09:30:00.123Z", v)

	v, err = Value{Type: TypeDate, Value: "object"}.Resolve(r)
	require.NoError(t, err)
	assert.Equal(t, now, v)

	_, err = Value{Type: TypeDate, Value: "weird"}.Resolve(r)
	assert.Error(t, err)

	v, err = Value{Type: TypeDate}.Resolve(Resolver{})
	require.NoError(t, err)
	assert.InDelta(t, float64(time.Now().UnixMilli()), v, 5000)
}

func TestBinResolvesBytes(t *testing.T) {
	v, err := Value{Type: TypeBin, Value: "[1, 2, 255]"}.Resolve(Resolver{})
	require.NoError(t, err)
	assert.Equal(t, []byte{1, 2, 255}, v)

	v, err = Value{Type: TypeBin, Value: `"hi"`}.Resolve(Resolver{})
	require.NoError(t, err)
	assert.Equal(t, []byte("hi"), v)

	for _, bad := range []string{"[256]", "[1.5]", `{"a":1}`, "nope", `["a"]`} {
		_, err := Value{Type: TypeBin, Value: bad}.Resolve(Resolver{})
		assert.Error(t, err, bad)
	}
}

func TestRegexpResolvesACompiledExpression(t *testing.T) {
	v, err := Value{Type: TypeRegexp, Value: `^a\d+$`}.Resolve(Resolver{})
	require.NoError(t, err)
	re, ok := v.(*regexp.Regexp)
	require.True(t, ok)
	assert.True(t, re.MatchString("a12"))

	_, err = Value{Type: TypeRegexp, Value: `(`}.Resolve(Resolver{})
	assert.Error(t, err)
}

func TestJSONataEvaluatesAgainstTheMessageAndContext(t *testing.T) {
	flow := mapStore{"count": 2.0}
	global := mapStore{"factor": 10.0}
	file := mapStore{"offset": 1.0}
	r := Resolver{
		Message:       map[string]interface{}{"payload": map[string]interface{}{"n": 3.0}},
		FlowContext:   flow,
		GlobalContext: global,
		Env:           func(name string) (string, bool) { return "v-" + name, true },
		Stores: func(t Type, name string) ContextAccessor {
			if t == TypeFlow && name == "file" {
				return file
			}
			return nil
		},
	}
	v, err := Value{Type: TypeJSONata, Value: `payload.n * $flowContext("count") * $globalContext("factor") + $flowContext("offset", "file")`}.Resolve(r)
	require.NoError(t, err)
	assert.EqualValues(t, 61, v)

	v, err = Value{Type: TypeJSONata, Value: `$env("X")`}.Resolve(r)
	require.NoError(t, err)
	assert.Equal(t, "v-X", v)

	v, ok, err := Value{Type: TypeJSONata, Value: `$A + $I`}.Evaluate(r, map[string]any{"A": 5, "I": 2})
	require.NoError(t, err)
	assert.True(t, ok)
	assert.EqualValues(t, 7, v)

	_, ok, err = Value{Type: TypeJSONata, Value: `payload.missing`}.Evaluate(r)
	require.NoError(t, err)
	assert.False(t, ok)

	_, err = Value{Type: TypeJSONata, Value: `payload.(`}.Resolve(r)
	assert.Error(t, err)
}

func TestJSONataHonorsTheContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := Value{Type: TypeJSONata, Value: `1 + 1`}.Resolve(Resolver{Context: ctx})
	assert.ErrorIs(t, err, context.Canceled)
}

func TestValidate(t *testing.T) {
	valid := []Value{
		{TypeString, "x"}, {TypeNumber, "1"}, {TypeBool, "false"}, {TypeJSON, "[1]"},
		{TypeEnv, "HOME"}, {TypeDate, ""}, {TypeBin, "[1]"}, {TypeRegexp, "a+"},
		{TypeMsg, "payload.items[0]"}, {TypeFlow, "#:(file)::x"}, {TypeGlobal, "y"},
		{TypeJSONata, "payload + 1"},
	}
	for _, v := range valid {
		assert.NoError(t, v.Validate(), "%v", v)
	}
	invalid := []Value{
		{TypeNumber, "x"}, {TypeBool, "maybe"}, {TypeJSON, "{"}, {TypeBin, "[300]"},
		{TypeRegexp, "("}, {TypeMsg, "a..b"}, {TypeFlow, ""}, {TypeJSONata, "payload.("},
		{"nope", ""},
	}
	for _, v := range invalid {
		assert.Error(t, v.Validate(), "%v", v)
	}
}
