package jsonata

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func msg() map[string]any {
	return map[string]any{
		"topic": "sensors",
		"payload": map[string]any{
			"temp": 21.5,
			"name": "kitchen",
			"items": []any{
				map[string]any{"name": "a", "price": 5.0},
				map[string]any{"name": "b", "price": 15.0},
				map[string]any{"name": "c", "price": 25.0},
			},
		},
	}
}

func eval(t *testing.T, src string, input any, b Bindings) any {
	t.Helper()
	e, err := Compile(src)
	require.NoError(t, err)
	v, ok, err := e.Eval(context.Background(), input, b)
	require.NoError(t, err)
	require.True(t, ok, "expression %q produced no value", src)
	return v
}

func TestEvalCoversTheReferenceLanguage(t *testing.T) {
	cases := map[string]any{
		`payload.temp * 2`:                                             int64(43),
		`$sum(payload.items.price)`:                                    int64(45),
		`$uppercase(payload.name) & "!"`:                               "KITCHEN!",
		`payload.items[price > 10].name`:                               []any{"b", "c"},
		`payload.items.{"n": name, "t": %.%.topic}[0].t`:               "sensors",
		`payload.items@$i.($i.name)`:                                   []any{"a", "b", "c"},
		`payload.items#$p[$p > 0].name`:                                []any{"b", "c"},
		`$eval("1 + 2")`:                                               int64(3),
		`$formatInteger(12, "w")`:                                      "twelve",
		`$base64encode("hi")`:                                          "aGk=",
		`$base64decode("aGk=")`:                                        "hi",
		`$encodeUrlComponent("a b")`:                                   "a%20b",
		`($t := $ ~> | payload | {"extra": true} |; $t.payload.extra)`: true,
		`$string({"a": 1})`:                                            `{"a":1}`,
	}
	for src, want := range cases {
		t.Run(src, func(t *testing.T) {
			assert.Equal(t, want, eval(t, src, msg(), Bindings{}))
		})
	}
}

func TestEvalReturnsObjectsAsMaps(t *testing.T) {
	v := eval(t, `{"n": payload.name, "list": [1, 2]}`, msg(), Bindings{})
	assert.Equal(t, map[string]any{"n": "kitchen", "list": []any{int64(1), int64(2)}}, v)
}

func TestEvalWithoutResultIsNotAnError(t *testing.T) {
	e := MustCompile(`payload.missing`)
	v, ok, err := e.Eval(context.Background(), msg(), Bindings{})
	require.NoError(t, err)
	assert.False(t, ok)
	assert.Nil(t, v)
}

func TestCompileReportsSyntaxErrors(t *testing.T) {
	_, err := Compile(`payload.(`)
	var jerr *Error
	require.ErrorAs(t, err, &jerr)
	assert.NotEmpty(t, jerr.Code)
	assert.Contains(t, err.Error(), "jsonata:")

	_, err = Compile("  ")
	require.Error(t, err)
}

func TestEvalReportsRuntimeErrors(t *testing.T) {
	_, _, err := MustCompile(`$number("x")`).Eval(context.Background(), nil, Bindings{})
	var jerr *Error
	require.ErrorAs(t, err, &jerr)
	assert.Equal(t, "D3030", jerr.Code)
}

func TestBindingsReachContextAndEnvironment(t *testing.T) {
	var stores []string
	b := Bindings{
		FlowContext: func(key, store string) any {
			stores = append(stores, store)
			if key == "count" {
				return 41.0
			}
			return nil
		},
		GlobalContext: func(key, store string) any { return "g:" + key },
		Env:           func(name string) string { return "env:" + name },
		Extra:         map[string]any{"A": 10},
	}
	assert.Equal(t, int64(42), eval(t, `$flowContext("count") + 1`, nil, b))
	assert.Equal(t, "g:x", eval(t, `$globalContext("x", "file")`, nil, b))
	assert.Equal(t, "env:HOME", eval(t, `$env("HOME")`, nil, b))
	assert.Equal(t, int64(11), eval(t, `$A + 1`, nil, b))
	assert.Equal(t, true, eval(t, `$not($exists($flowContext("missing")))`, nil, b))
	assert.Equal(t, []string{"", ""}, stores)

	_ = eval(t, `$flowContext("count", "file")`, nil, b)
	assert.Equal(t, "file", stores[len(stores)-1])
}

func TestCloneCopiesValues(t *testing.T) {
	v := eval(t, `$clone(payload.items[0])`, msg(), Bindings{})
	assert.Equal(t, map[string]any{"name": "a", "price": int64(5)}, v)
}

func TestRunawayRecursionFailsInsteadOfCrashing(t *testing.T) {
	_, _, err := MustCompile(`($f := function($n){ $f($n + 1) + 1 }; $f(0))`).Eval(context.Background(), nil, Bindings{})
	var jerr *Error
	require.ErrorAs(t, err, &jerr)
	assert.Equal(t, "U1001", jerr.Code)

	// Bounded recursion well below the limit still works.
	assert.Equal(t, int64(5050), eval(t, `($f := function($n){ $n = 0 ? 0 : $n + $f($n - 1) }; $f(100))`, nil, Bindings{}))
}

func TestConcurrentEvaluationsShareThePool(t *testing.T) {
	e := MustCompile(`$sum(payload.items.price) + n`)
	var wg sync.WaitGroup
	errs := make(chan error, 64)
	for i := 0; i < 64; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			in := msg()
			in["n"] = float64(i)
			v, _, err := e.Eval(context.Background(), in, Bindings{})
			if err != nil {
				errs <- err
				return
			}
			if v != int64(45+i) {
				errs <- fmt.Errorf("goroutine %d: got %v", i, v)
			}
		}(i)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Error(err)
	}
}

func TestEvalOnACancelledContextDoesNotRun(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, _, err := MustCompile(`1`).Eval(ctx, nil, Bindings{})
	assert.ErrorIs(t, err, context.Canceled)
}

func TestErrorWithoutCode(t *testing.T) {
	err := toError(errors.New("boom"))
	assert.Equal(t, "jsonata: boom", err.Error())
}

func BenchmarkEval(b *testing.B) {
	in := msg()
	for name, src := range map[string]string{
		"plain":  `payload.temp`,
		"path":   `payload.temp * 2`,
		"sum":    `$sum(payload.items.price)`,
		"string": `$uppercase(payload.name) & "!"`,
		"filter": `payload.items[price > 10].{"n": name}`,
	} {
		e := MustCompile(src)
		b.Run(name, func(b *testing.B) {
			for i := 0; i < b.N; i++ {
				if _, _, err := e.Eval(context.Background(), in, Bindings{}); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

func BenchmarkNewVM(b *testing.B) {
	for i := 0; i < b.N; i++ {
		if _, err := newVM(); err != nil {
			b.Fatal(err)
		}
	}
}

func TestPlainPathsMatchTheRuntime(t *testing.T) {
	in := msg()
	in["list"] = []any{[]any{1.0, 2.0}, 3.0}
	in["nested"] = map[string]any{"n": nil}
	for _, src := range []string{
		`payload.temp`, `payload.name`, `payload`, `payload.missing`,
		`payload.items.name`, `list`, `nested.n`, `topic.x`, `missing.x`,
	} {
		t.Run(src, func(t *testing.T) {
			e := MustCompile(src)
			fast, fastOK, err := e.Eval(context.Background(), in, Bindings{})
			require.NoError(t, err)
			slow, slowOK, err := (&Expr{src: src}).Eval(context.Background(), in, Bindings{})
			require.NoError(t, err)
			assert.Equal(t, slowOK, fastOK)
			assert.EqualValues(t, fmt.Sprint(slow), fmt.Sprint(fast))
		})
	}
	assert.Nil(t, pathOf(`payload and x`))
	assert.Nil(t, pathOf(`true`))
	assert.Equal(t, []string{"a", "b"}, pathOf(` a.b `))
}

func TestCachedReturnsTheSameExpression(t *testing.T) {
	a, err := Cached(`payload.x + 1`)
	require.NoError(t, err)
	b, err := Cached(`payload.x + 1`)
	require.NoError(t, err)
	assert.Same(t, a, b)
	_, err = Cached(`payload.(`)
	assert.Error(t, err)
}
