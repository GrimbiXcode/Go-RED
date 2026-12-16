package jsonata

import (
	"context"
	"encoding/json"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A transform can hang an object into itself; that must fail cleanly
// instead of overflowing the stack.
func TestCircularValuesFailInsteadOfCrashing(t *testing.T) {
	in := map[string]any{"payload": map[string]any{"temp": 1.0}}
	_, _, err := MustCompile(`$ ~> |payload|{'x': $}|`).Eval(context.Background(), in, Bindings{})
	require.Error(t, err)

	_, _, err = MustCompile(`$string($ ~> |payload|{'x': $}|)`).Eval(context.Background(), in, Bindings{})
	require.Error(t, err)

	v, ok, err := MustCompile(`($ ~> |payload|{'x': $}|).payload.x.x.temp`).Eval(context.Background(), in, Bindings{})
	require.NoError(t, err)
	assert.True(t, ok)
	assert.Equal(t, int64(1), v)
}

func TestPartialApplicationOfBuiltinsIsSafeConcurrently(t *testing.T) {
	e := MustCompile(`($f := $substring(?, 0, 3); $f(payload))`)
	var wg sync.WaitGroup
	for i := 0; i < 32; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			v, _, err := e.Eval(context.Background(), map[string]any{"payload": "abcdef"}, Bindings{})
			assert.NoError(t, err)
			assert.Equal(t, "abc", v)
		}()
	}
	wg.Wait()
}

// Values from the caller may come in any Go type a message can hold.
func TestInputTypesAreNormalised(t *testing.T) {
	in := map[string]any{
		"i":     7,
		"i64":   int64(8),
		"n":     json.Number("1.5"),
		"bytes": []byte{1, 2},
		"strs":  []string{"a", "b"},
		"m":     map[string]string{"k": "v"},
		"null":  nil,
	}
	cases := map[string]any{
		`i + i64`:           int64(15),
		`n * 2`:             int64(3),
		`$sum(bytes)`:       int64(3),
		`$join(strs)`:       "ab",
		`m.k`:               "v",
		`$type(null)`:       "null",
		`$type(missing)`:    nil,
		`$keys(m)`:          "k",
		`[strs, bytes]`:     []any{"a", "b", int64(1), int64(2)},
		`$string({"a": i})`: `{"a":7}`,
	}
	for src, want := range cases {
		v, _, err := MustCompile(src).Eval(context.Background(), in, Bindings{})
		require.NoError(t, err, src)
		assert.Equal(t, want, v, src)
	}
}

func TestObjectsKeepTheirKeyOrder(t *testing.T) {
	v, _, err := MustCompile(`$string({"z": 1, "a": 2, "10": 3, "2": 4})`).Eval(context.Background(), nil, Bindings{})
	require.NoError(t, err)
	assert.Equal(t, `{"2":4,"10":3,"z":1,"a":2}`, v)
}

func TestNumbersPrintAsInJavaScript(t *testing.T) {
	for src, want := range map[string]string{
		`$string(1e21)`:                  "1e+21",
		`$string(1e-7)`:                  "1e-7",
		`$string(0.1 + 0.2)`:             "0.3",
		`$string(123456789012345680000)`: "123456789012345680000",
		`"" & 1/3`:                       "0.333333333333333",
		`$formatBase(255, 16)`:           "ff",
	} {
		v, _, err := MustCompile(src).Eval(context.Background(), nil, Bindings{})
		require.NoError(t, err, src)
		assert.Equal(t, want, v, src)
	}
}

func TestRegexesFollowJavaScript(t *testing.T) {
	v, _, err := MustCompile(`$match("a1b22", /(?<=[a-z])\d+/).match`).Eval(context.Background(), nil, Bindings{})
	require.NoError(t, err)
	assert.Equal(t, []any{"1", "22"}, v)
	v, _, err = MustCompile(`$replace("abab", /(a)(b)\2/, "<$1>")`).Eval(context.Background(), nil, Bindings{})
	require.NoError(t, err)
	assert.Equal(t, "abab", v)
	v, _, err = MustCompile(`$match("😀x", /x/).index`).Eval(context.Background(), nil, Bindings{})
	require.NoError(t, err)
	assert.Equal(t, int64(2), v, "UTF-16 offset")
}
