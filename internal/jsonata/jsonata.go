// Package jsonata evaluates JSONata expressions, the expression language
// Node-RED offers in its typed inputs (Change "set to", Switch rules,
// Inject properties, Join's reduce mode, Sort keys).
//
// The engine is a port of the reference implementation (the npm package
// "jsonata" 2.3.3, MIT, see LICENSE.jsonata) to Go: the same parser, the
// same evaluation rules and the same built-in functions, with JavaScript's
// semantics where they are visible (number formatting, object key order,
// JavaScript regular expressions through regexp2). It passes the
// reference's official test suite (testdata/test-suite) and is compared
// with the reference itself, which runs in goja in the test code only.
//
// Compile parses an expression once; an Expr is immutable and safe for
// concurrent use, and each Eval keeps its state to itself.
package jsonata

import (
	"context"
	"regexp"
	"strings"
	"sync"
)

// maxDepth bounds how deeply evaluations nest, so that a non-terminating
// recursive function fails with U1001 instead of exhausting memory.
// Tail calls do not nest; an endless tail-recursive loop runs until the
// context is cancelled.
const maxDepth = 1000

// maxCached bounds the expressions Cached keeps; past it the cache starts
// over.
const maxCached = 1024

// Bindings are the functions Node-RED adds to every expression. A nil
// function leaves its binding undefined, so an expression that calls it
// fails with JSONata's "not a function" error.
type Bindings struct {
	// FlowContext backs $flowContext(key[, store]).
	FlowContext func(key, store string) any
	// GlobalContext backs $globalContext(key[, store]).
	GlobalContext func(key, store string) any
	// Env backs $env(name).
	Env func(name string) string
	// Extra binds further variables or functions ($A, $I, $N in Join's
	// reduce mode; "A" binds $A).
	Extra map[string]any
}

// Expr is a compiled expression. It is safe for concurrent use.
type Expr struct {
	src string
	ast *node
	// path holds the steps of a plain property path ("payload.temp"),
	// which Eval resolves directly when every step lands on an object.
	path []string
}

// plainPath matches a dotted path of plain names. Names JSONata reads
// differently (and, or, in, true, false, null) are excluded in Compile.
var plainPath = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*(\.[A-Za-z_][A-Za-z0-9_]*)*$`)

var reserved = map[string]bool{"and": true, "or": true, "in": true, "true": true, "false": true, "null": true}

func pathOf(src string) []string {
	src = strings.TrimSpace(src)
	if !plainPath.MatchString(src) {
		return nil
	}
	steps := strings.Split(src, ".")
	for _, s := range steps {
		if reserved[s] {
			return nil
		}
	}
	return steps
}

// lookup resolves a plain path; ok is false when a step does not land on
// an object (JSONata would map over an array), so the evaluator decides.
func lookup(input any, steps []string) (value any, found, ok bool) {
	cur := input
	for _, step := range steps {
		m, isMap := cur.(map[string]any)
		if !isMap {
			if cur == nil {
				return nil, false, true
			}
			return nil, false, false
		}
		v, has := m[step]
		if !has {
			return nil, false, true
		}
		cur = v
	}
	if _, isSlice := cur.([]any); isSlice {
		// JSONata flattens nested arrays in a path result.
		return nil, false, false
	}
	return cur, true, true
}

// String returns the expression's source.
func (e *Expr) String() string { return e.src }

// Compile parses src and reports a syntax error.
func Compile(src string) (*Expr, error) {
	if strings.TrimSpace(src) == "" {
		return nil, &Error{Message: "expression is empty"}
	}
	ast, err := parse(src)
	if err != nil {
		return nil, err
	}
	return &Expr{src: src, ast: ast, path: pathOf(src)}, nil
}

var (
	cacheMu sync.Mutex
	cache   = map[string]*Expr{}
)

// Cached is Compile with a process-wide cache, for callers that hold an
// expression's source rather than an Expr (typed values read from a node
// configuration). Failed compilations are not cached.
func Cached(src string) (*Expr, error) {
	cacheMu.Lock()
	e, ok := cache[src]
	cacheMu.Unlock()
	if ok {
		return e, nil
	}
	e, err := Compile(src)
	if err != nil {
		return nil, err
	}
	cacheMu.Lock()
	if len(cache) >= maxCached {
		cache = map[string]*Expr{}
	}
	cache[src] = e
	cacheMu.Unlock()
	return e, nil
}

// MustCompile is Compile for expressions known to be valid; it panics on
// an error.
func MustCompile(src string) *Expr {
	e, err := Compile(src)
	if err != nil {
		panic(err)
	}
	return e
}

// Eval evaluates the expression against input (usually the message). The
// second result is false when the expression produced no value (JSONata's
// undefined). Cancelling ctx interrupts a running evaluation.
//
// Results are plain Go values: objects as map[string]any, arrays as
// []any, integral numbers as int64 and other numbers as float64, strings,
// booleans and nil for null. Parts of input that the expression returns
// unchanged are returned as they are, not copied.
func (e *Expr) Eval(ctx context.Context, input any, b Bindings) (result any, ok bool, err error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, false, err
	}
	if e.path != nil {
		if v, found, ok := lookup(input, e.path); ok {
			return v, found, nil
		}
	}
	ast := e.ast
	if ast == nil {
		if ast, err = parse(e.src); err != nil {
			return nil, false, err
		}
	}
	v, err := evaluate(ctx, ast, norm(input), b.vars(), maxDepth)
	if err != nil {
		return nil, false, err
	}
	if v == nil {
		return nil, false, nil
	}
	if hasCycle(v) {
		return nil, false, &Error{Message: "the result contains itself (a transform made it circular)"}
	}
	return export(v), true, nil
}

// vars turns the bindings into evaluator variables.
func (b Bindings) vars() map[string]any {
	vars := make(map[string]any, 4+len(b.Extra))
	vars["clone"] = cloneFn
	if b.FlowContext != nil {
		vars["flowContext"] = contextFn("flowContext", b.FlowContext)
	}
	if b.GlobalContext != nil {
		vars["globalContext"] = contextFn("globalContext", b.GlobalContext)
	}
	if b.Env != nil {
		env := b.Env
		vars["env"] = &native{name: "env", raw: true, arity: 1, params: []string{"name"},
			fn: func(c *call, args []any) (any, error) { return env(jsToString(arg(args, 0))), nil }}
	}
	for name, v := range b.Extra {
		vars[name] = norm(v)
	}
	return vars
}

// contextFn adapts a context lookup to $flowContext(key[, store]); a
// missing key is undefined, as in Node-RED.
func contextFn(name string, get func(key, store string) any) *native {
	return &native{name: name, raw: true, arity: 2, params: []string{"key", "store"},
		fn: func(c *call, args []any) (any, error) {
			store := ""
			if s := arg(args, 1); s != nil && s != any(jnull) {
				store = jsToString(s)
			}
			v := get(jsToString(arg(args, 0)), store)
			if v == nil {
				return nil, nil
			}
			return norm(v), nil
		}}
}

// cloneFn is Node-RED's $clone: a deep copy of a value.
var cloneFn = &native{name: "clone", raw: true, global: true, arity: 1, params: []string{"v"},
	fn: func(c *call, args []any) (any, error) { return deepCopy(arg(args, 0)), nil }}

func deepCopy(v any) any { return deepCopyAt(v, 0) }

func deepCopyAt(v any, level int) any {
	tooDeep(level)
	switch x := v.(type) {
	case *array:
		out := make([]any, len(x.items))
		for i, e := range x.items {
			if out[i] = deepCopyAt(e, level+1); out[i] == nil {
				out[i] = jnull
			}
		}
		return &array{items: out}
	case *object, map[string]any:
		o := newObject()
		for _, k := range objKeys(x) {
			e, _ := objGet(x, k)
			if e != nil && !isFunction(e) {
				o.set(k, deepCopyAt(e, level+1))
			}
		}
		return o
	case *lambda, *native:
		return nil
	}
	return v
}
