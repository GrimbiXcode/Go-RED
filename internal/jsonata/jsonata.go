// Package jsonata evaluates JSONata expressions, the expression language
// Node-RED offers in its typed inputs (Change "set to", Switch rules,
// Inject properties, Join's reduce mode, Sort keys).
//
// It runs the reference implementation (the npm package "jsonata", see
// LICENSE.jsonata, embedded as jsonata.min.js) in goja, so expressions
// behave as they do in Node-RED: Go ports of JSONata miss the parent
// operator (%), the @ and # bindings, $eval and several functions (see
// docs/NODE_RED_PARITY_PLAN.md, Phase 4, for the comparison and the
// benchmark that led to this choice).
//
// A goja runtime is not safe for concurrent use and takes milliseconds to
// load the library, so evaluations share a small pool of runtimes, one per
// CPU, each caching the expressions it has compiled. Compile checks the
// syntax once; Eval borrows a runtime, so expressions are cheap to keep in
// node configurations.
package jsonata

import (
	"context"
	_ "embed"
	"encoding/base64"
	"errors"
	"fmt"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"

	"github.com/dop251/goja"
)

//go:embed jsonata.min.js
var librarySource string

// maxCallStack bounds JavaScript recursion, so runaway recursion in
// synchronous code fails with an error instead of exhausting the Go stack.
const maxCallStack = 2000

// maxDepth bounds how deeply evaluations nest. JSONata evaluates
// asynchronously, so a non-terminating recursive function would grow a
// promise chain until memory runs out instead of overflowing a stack; the
// library's entry and exit hooks count the depth and stop it with U1001,
// the code its own runaway guard uses.
const maxDepth = 1000

// maxCached bounds the compiled expressions a runtime keeps; past it the
// cache starts over.
const maxCached = 1024

var (
	libraryOnce    sync.Once
	libraryProgram *goja.Program
	libraryErr     error
)

func program() (*goja.Program, error) {
	libraryOnce.Do(func() {
		libraryProgram, libraryErr = goja.Compile("jsonata.min.js", librarySource+"\n"+glue, false)
	})
	return libraryProgram, libraryErr
}

// glue wraps the library for Go: compile returns the expression object
// with the depth guard installed,
// evaluate drains the promise JSONata 2.x returns (it settles before the
// call into the runtime returns, because nothing in it waits on I/O) and
// hands back a getter for the result.
var glue = strings.ReplaceAll(`
var __jsonata = module.exports;
var __depth = 0;
function __entry(expr, input, env) {
	if (env.isParallelCall) { return; }
	if (++__depth > __MAX_DEPTH__) {
		throw { code: "U1001", position: expr.position || 0,
			message: "Stack overflow error: check for a non-terminating recursive function" };
	}
}
function __exit(expr, input, env) {
	if (env.isParallelCall) { return; }
	__depth--;
}
function __compile(src) {
	var e = __jsonata(src);
	e.assign(Symbol.for("jsonata.__evaluate_entry"), __entry);
	e.assign(Symbol.for("jsonata.__evaluate_exit"), __exit);
	return e;
}
function __evaluate(expr, input, bindings) {
	var out, failed, err;
	__depth = 0;
	expr.evaluate(input, bindings).then(
		function (v) { out = v; },
		function (e) { failed = true; err = e; });
	return function () {
		if (failed) { throw err; }
		return out;
	};
}
function __clone(v) { return v === undefined ? undefined : JSON.parse(JSON.stringify(v)); }
`, "__MAX_DEPTH__", strconv.Itoa(maxDepth))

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

// Error is a JSONata compile or evaluation error.
type Error struct {
	Code     string
	Position int
	Token    string
	Message  string
}

func (e *Error) Error() string {
	if e.Code == "" {
		return "jsonata: " + e.Message
	}
	return fmt.Sprintf("jsonata: %s (%s at position %d)", e.Message, e.Code, e.Position)
}

// Expr is a compiled expression. It is safe for concurrent use.
type Expr struct {
	src string
	// path holds the steps of a plain property path ("payload.temp"),
	// which Eval resolves in Go without a runtime when every step lands
	// on an object.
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
// an object (JSONata would map over an array), so the runtime decides.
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
	vm, err := acquire(context.Background())
	if err != nil {
		return nil, err
	}
	defer release(vm)
	if _, err := vm.compile(src); err != nil {
		return nil, err
	}
	return &Expr{src: src, path: pathOf(src)}, nil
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
func (e *Expr) Eval(ctx context.Context, input any, b Bindings) (any, bool, error) {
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
	vm, err := acquire(ctx)
	if err != nil {
		return nil, false, err
	}
	compiled, err := vm.compile(e.src)
	if err != nil {
		release(vm)
		return nil, false, err
	}
	// An interrupted runtime keeps the half-run evaluation's promise jobs,
	// so it is dropped rather than reused.
	stop := context.AfterFunc(ctx, func() { vm.rt.Interrupt(ctx.Err()) })
	defer func() {
		if stop() {
			release(vm)
		} else {
			discard()
		}
	}()

	getter, err := vm.evaluate(goja.Undefined(), compiled, vm.rt.ToValue(input), vm.bindings(b))
	if err == nil {
		var get goja.Callable
		get, _ = goja.AssertFunction(getter)
		var v goja.Value
		if v, err = get(goja.Undefined()); err == nil {
			if v == nil || goja.IsUndefined(v) {
				return nil, false, nil
			}
			return export(v), true, nil
		}
	}
	var interrupted *goja.InterruptedError
	if errors.As(err, &interrupted) {
		if cerr := ctx.Err(); cerr != nil {
			return nil, false, cerr
		}
	}
	return nil, false, toError(err)
}

// export converts a result to plain Go values: objects to
// map[string]any, arrays to []any, numbers to float64 or int64.
func export(v goja.Value) any {
	return v.Export()
}

// vm is one pooled runtime.
type vm struct {
	rt       *goja.Runtime
	compile_ goja.Callable
	evaluate goja.Callable
	clone    goja.Value
	cache    map[string]goja.Value
}

var (
	poolOnce sync.Once
	pool     chan *vm
	slots    chan struct{}
)

// acquire borrows a runtime, creating one while fewer than the pool size
// exist, else waiting for one to come back.
func acquire(ctx context.Context) (*vm, error) {
	poolOnce.Do(func() {
		n := runtime.GOMAXPROCS(0)
		pool = make(chan *vm, n)
		slots = make(chan struct{}, n)
	})
	select {
	case v := <-pool:
		return v, nil
	default:
	}
	select {
	case v := <-pool:
		return v, nil
	case slots <- struct{}{}:
		v, err := newVM()
		if err != nil {
			<-slots
			return nil, err
		}
		return v, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func release(v *vm) { pool <- v }

// discard gives up a runtime's slot so a fresh one can take its place.
func discard() { <-slots }

func newVM() (*vm, error) {
	prog, err := program()
	if err != nil {
		return nil, fmt.Errorf("jsonata: load library: %w", err)
	}
	rt := goja.New()
	rt.SetMaxCallStackSize(maxCallStack)
	module := rt.NewObject()
	exports := rt.NewObject()
	_ = module.Set("exports", exports)
	_ = rt.Set("module", module)
	_ = rt.Set("exports", exports)
	// $base64encode/$base64decode use window.btoa/atob when window exists.
	window := rt.NewObject()
	_ = window.Set("btoa", btoa(rt))
	_ = window.Set("atob", atob(rt))
	_ = rt.Set("window", window)
	if _, err := rt.RunProgram(prog); err != nil {
		return nil, fmt.Errorf("jsonata: load library: %w", err)
	}
	v := &vm{rt: rt, cache: map[string]goja.Value{}, clone: rt.Get("__clone")}
	v.compile_, _ = goja.AssertFunction(rt.Get("__compile"))
	v.evaluate, _ = goja.AssertFunction(rt.Get("__evaluate"))
	return v, nil
}

func (v *vm) compile(src string) (goja.Value, error) {
	if c, ok := v.cache[src]; ok {
		return c, nil
	}
	c, err := v.compile_(goja.Undefined(), v.rt.ToValue(src))
	if err != nil {
		return nil, toError(err)
	}
	if len(v.cache) >= maxCached {
		v.cache = map[string]goja.Value{}
	}
	v.cache[src] = c
	return c, nil
}

func (v *vm) bindings(b Bindings) goja.Value {
	obj := v.rt.NewObject()
	_ = obj.Set("clone", v.clone)
	if b.FlowContext != nil {
		_ = obj.Set("flowContext", v.contextFunc(b.FlowContext))
	}
	if b.GlobalContext != nil {
		_ = obj.Set("globalContext", v.contextFunc(b.GlobalContext))
	}
	if b.Env != nil {
		env := b.Env
		_ = obj.Set("env", func(name string) string { return env(name) })
	}
	for name, value := range b.Extra {
		_ = obj.Set(name, value)
	}
	return obj
}

// contextFunc adapts a context lookup to $flowContext(key[, store]); a
// missing key is undefined, as in Node-RED.
func (v *vm) contextFunc(get func(key, store string) any) func(goja.FunctionCall) goja.Value {
	return func(call goja.FunctionCall) goja.Value {
		store := ""
		if s := call.Argument(1); !goja.IsUndefined(s) && !goja.IsNull(s) {
			store = s.String()
		}
		val := get(call.Argument(0).String(), store)
		if val == nil {
			return goja.Undefined()
		}
		return v.rt.ToValue(val)
	}
}

// toError turns a thrown JSONata error object ({code, position, token,
// message}) or a goja exception into an *Error.
func toError(err error) error {
	var ex *goja.Exception
	if !errors.As(err, &ex) {
		return &Error{Message: err.Error()}
	}
	out := &Error{Message: ex.Error()}
	obj, ok := ex.Value().(*goja.Object)
	if !ok {
		return out
	}
	if m := obj.Get("message"); m != nil && !goja.IsUndefined(m) {
		out.Message = m.String()
	}
	if c := obj.Get("code"); c != nil && !goja.IsUndefined(c) {
		out.Code = c.String()
	}
	if p := obj.Get("position"); p != nil && !goja.IsUndefined(p) {
		out.Position = int(p.ToInteger())
	}
	if t := obj.Get("token"); t != nil && !goja.IsUndefined(t) {
		out.Token = t.String()
	}
	return out
}

// btoa encodes a binary string (characters up to U+00FF) as base64.
func btoa(rt *goja.Runtime) func(string) string {
	return func(s string) string {
		b := make([]byte, 0, len(s))
		for _, r := range s {
			if r > 0xFF {
				panic(rt.NewTypeError("btoa: the string contains characters outside of the Latin1 range"))
			}
			b = append(b, byte(r))
		}
		return base64.StdEncoding.EncodeToString(b)
	}
}

// atob decodes base64 into a binary string.
func atob(rt *goja.Runtime) func(string) string {
	return func(s string) string {
		b, err := base64.StdEncoding.DecodeString(s)
		if err != nil {
			panic(rt.NewTypeError("atob: invalid base64"))
		}
		r := make([]rune, len(b))
		for i, c := range b {
			r[i] = rune(c)
		}
		return string(r)
	}
}
