package jsonata

// The reference implementation (npm "jsonata" 2.3.3, see LICENSE.jsonata)
// running in goja, as Go-RED used it before the Go engine. It stays in the
// test code only, as the yardstick for the comparison tests: refEval
// evaluates an expression the way the reference does.

import (
	"context"
	_ "embed"
	"encoding/base64"
	"errors"
	"fmt"
	"runtime"
	"strconv"
	"strings"
	"sync"

	"github.com/dop251/goja"
)

//go:embed testdata/jsonata.min.js
var librarySource string

// maxCallStack bounds JavaScript recursion, so runaway recursion in
// synchronous code fails with an error instead of exhausting the Go stack.
const maxCallStack = 2000

// refMaxCached bounds the compiled expressions a reference runtime keeps.
const refMaxCached = 1024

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

// export converts a result to plain Go values: objects to
// map[string]any, arrays to []any, numbers to float64 or int64.
func gojaExport(v goja.Value) any {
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
	if len(v.cache) >= refMaxCached {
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

// refEval evaluates src in the reference implementation, with the same
// bindings and the same results (plain Go values) as Expr.Eval.
func refEval(ctx context.Context, src string, input any, b Bindings) (any, bool, error) {
	return refRun(ctx, src, func(*vm) (goja.Value, error) { return nil, nil }, input, b)
}

// refEvalJSON is refEval with JSON input parsed inside the runtime, so
// that objects keep the key order of the text.
func refEvalJSON(ctx context.Context, src, input string) (any, bool, error) {
	return refRun(ctx, src, func(v *vm) (goja.Value, error) { return v.rt.RunString("(" + input + ")") }, nil, Bindings{})
}

func refRun(ctx context.Context, src string, prepare func(*vm) (goja.Value, error), input any, b Bindings) (any, bool, error) {
	v, err := acquire(ctx)
	if err != nil {
		return nil, false, err
	}
	compiled, err := v.compile(src)
	if err != nil {
		release(v)
		return nil, false, err
	}
	in, err := prepare(v)
	if err != nil {
		release(v)
		return nil, false, err
	}
	if in == nil {
		in = v.rt.ToValue(input)
	}
	stop := context.AfterFunc(ctx, func() { v.rt.Interrupt(ctx.Err()) })
	defer func() {
		if stop() {
			release(v)
		} else {
			discard()
		}
	}()
	getter, err := v.evaluate(goja.Undefined(), compiled, in, v.bindings(b))
	if err == nil {
		get, _ := goja.AssertFunction(getter)
		var r goja.Value
		if r, err = get(goja.Undefined()); err == nil {
			if r == nil || goja.IsUndefined(r) {
				return nil, false, nil
			}
			return gojaExport(r), true, nil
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
