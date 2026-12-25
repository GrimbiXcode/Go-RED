package function

import (
	"fmt"
	"log"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/GrimbiXcode/Go-RED/internal/registry"
	"github.com/GrimbiXcode/Go-RED/internal/typedvalue"
	"github.com/dop251/goja"
)

// installGlobals sets up what the code can reach besides the ECMAScript
// built-ins: the node object (passed as the node parameter), context, flow,
// global, env, Buffer, RED.util, console and the timer functions. Everything that
// needs the engine reads n.rt lazily, because the runtime is only known
// once the node starts. There is no require, file system or network access.
func (n *Node) installGlobals() {
	vm := n.vm
	n.nodeObject = vm.NewObject()
	n.fillNodeObject(n.nodeObject)

	_ = vm.Set("context", n.contextObject(registry.ContextScopeNode))
	_ = vm.Set("flow", n.contextObject(registry.ContextScopeFlow))
	_ = vm.Set("global", n.contextObject(registry.ContextScopeGlobal))

	env := vm.NewObject()
	_ = env.Set("get", func(call goja.FunctionCall) goja.Value {
		if v, ok := n.rt.Env(call.Argument(0).String()); ok {
			return vm.ToValue(v)
		}
		return goja.Undefined()
	})
	_ = vm.Set("env", env)

	util := vm.NewObject()
	_ = util.Set("cloneMessage", func(call goja.FunctionCall) goja.Value {
		return n.conv.toJS(n.conv.mustFromJS(call.Argument(0)))
	})
	red := vm.NewObject()
	_ = red.Set("util", util)
	_ = vm.Set("RED", red)
	n.installBuffer()

	console := vm.NewObject()
	for _, level := range []string{"log", "info", "warn", "error", "debug"} {
		level := level
		_ = console.Set(level, func(call goja.FunctionCall) goja.Value {
			log.Printf("function %s: console.%s: %s", n.nodeID(), level, joinArgs(call.Arguments))
			return goja.Undefined()
		})
	}
	_ = vm.Set("console", console)

	_ = vm.Set("setTimeout", func(call goja.FunctionCall) goja.Value { return n.setTimer(call, false) })
	_ = vm.Set("setInterval", func(call goja.FunctionCall) goja.Value { return n.setTimer(call, true) })
	clear := func(call goja.FunctionCall) goja.Value {
		n.timers.clear(call.Argument(0).ToInteger())
		return goja.Undefined()
	}
	_ = vm.Set("clearTimeout", clear)
	_ = vm.Set("clearInterval", clear)
}

// fillNodeObject sets the shared node object's members; node.done is added
// per message by messageNode.
func (n *Node) fillNodeObject(obj *goja.Object) {
	vm := n.vm
	_ = obj.DefineAccessorProperty("id", vm.ToValue(func(goja.FunctionCall) goja.Value {
		return vm.ToValue(n.nodeID())
	}), nil, goja.FLAG_FALSE, goja.FLAG_TRUE)
	_ = obj.DefineAccessorProperty("name", vm.ToValue(func(goja.FunctionCall) goja.Value {
		if n.rt == nil {
			return vm.ToValue("")
		}
		return vm.ToValue(n.rt.NodeName)
	}), nil, goja.FLAG_FALSE, goja.FLAG_TRUE)
	_ = obj.Set("outputCount", n.cfg.Outputs)

	_ = obj.Set("send", func(call goja.FunctionCall) goja.Value {
		if err := n.send(n.out, n.conv.mustFromJS(call.Argument(0))); err != nil {
			panic(vm.NewGoError(err))
		}
		return goja.Undefined()
	})
	_ = obj.Set("status", func(call goja.FunctionCall) goja.Value {
		n.rt.Status(statusOf(n.conv.mustFromJS(call.Argument(0))))
		return goja.Undefined()
	})
	_ = obj.Set("log", func(call goja.FunctionCall) goja.Value {
		log.Printf("function %s: %s", n.nodeID(), joinArgs(call.Arguments))
		return goja.Undefined()
	})
	_ = obj.Set("debug", obj.Get("log"))
	_ = obj.Set("trace", obj.Get("log"))
	_ = obj.Set("warn", func(call goja.FunctionCall) goja.Value {
		n.rt.Warn(joinArgs(call.Arguments))
		return goja.Undefined()
	})
	_ = obj.Set("error", func(call goja.FunctionCall) goja.Value {
		var msg registry.Msg
		if m, ok := n.conv.mustFromJS(call.Argument(1)).(map[string]any); ok {
			msg = m
		}
		n.rt.Error(rejection(call.Argument(0)), msg)
		return goja.Undefined()
	})
}

// messageNode returns the node object for one message of code that uses
// node.done: the shared object's members plus done bound to this message.
func (n *Node) messageNode(done func(error)) *goja.Object {
	obj := n.vm.NewObject()
	_ = obj.SetPrototype(n.nodeObject)
	_ = obj.Set("done", func(call goja.FunctionCall) goja.Value {
		var err error
		if arg := call.Argument(0); !goja.IsUndefined(arg) && !goja.IsNull(arg) {
			err = rejection(arg)
		}
		done(err)
		return goja.Undefined()
	})
	return obj
}

func statusOf(v any) registry.Status {
	switch t := v.(type) {
	case map[string]any:
		s := registry.Status{}
		s.Fill, _ = t["fill"].(string)
		s.Shape, _ = t["shape"].(string)
		if text, ok := t["text"]; ok && text != nil {
			s.Text = fmt.Sprint(text)
		}
		return s
	case nil:
		return registry.Status{}
	default:
		return registry.Status{Text: fmt.Sprint(t)}
	}
}

func joinArgs(args []goja.Value) string {
	parts := make([]string, len(args))
	for i, a := range args {
		parts[i] = a.String()
		obj, ok := a.(*goja.Object)
		if !ok || (obj.ClassName() != "Object" && obj.ClassName() != "Array") {
			continue
		}
		if b, err := obj.MarshalJSON(); err == nil {
			parts[i] = string(b)
		}
	}
	return strings.Join(parts, " ")
}

// contextObject builds context, flow or global: get, set and keys with
// Node-RED's signatures, get(key[, store][, cb]), set(key, value[, store]
// [, cb]) and keys([store][, cb]). The store argument (or a "#:(store)::"
// prefix on the key) selects a named context store; unknown names use the
// default one. A trailing callback is called with (err, value) as in
// Node-RED's asynchronous form. Values are copied in both directions.
func (n *Node) contextObject(scope registry.ContextScope) *goja.Object {
	vm := n.vm
	store := func(name string) registry.ContextStore {
		if n.rt == nil {
			return nil
		}
		return n.rt.Context(scope, name)
	}
	// target splits a key into its store and bare key; a prefix on the key
	// wins over the store argument.
	target := func(key, storeArg string) (registry.ContextStore, string) {
		name, bare := typedvalue.ParseContextKey(key)
		if name == "" {
			name = storeArg
		}
		return store(name), bare
	}
	storeArg := func(args []goja.Value, i int) string {
		if i < len(args) && !goja.IsUndefined(args[i]) && !goja.IsNull(args[i]) {
			return args[i].String()
		}
		return ""
	}
	obj := vm.NewObject()
	callback := func(args []goja.Value) (goja.Callable, []goja.Value) {
		if len(args) > 0 {
			if cb, ok := goja.AssertFunction(args[len(args)-1]); ok {
				return cb, args[:len(args)-1]
			}
		}
		return nil, args
	}
	reply := func(cb goja.Callable, v goja.Value) goja.Value {
		if cb == nil {
			return v
		}
		if _, err := cb(goja.Undefined(), goja.Null(), v); err != nil {
			panic(err)
		}
		return goja.Undefined()
	}
	_ = obj.Set("get", func(call goja.FunctionCall) goja.Value {
		cb, args := callback(call.Arguments)
		if len(args) == 0 {
			return reply(cb, goja.Undefined())
		}
		name := storeArg(args, 1)
		if keys, ok := n.conv.mustFromJS(args[0]).([]any); ok {
			values := make([]any, len(keys))
			for i, k := range keys {
				s, key := target(fmt.Sprint(k), name)
				values[i] = contextGet(s, key)
			}
			return reply(cb, n.toJSOrUndefined(values, true))
		}
		s, key := target(args[0].String(), name)
		v := contextGet(s, key)
		return reply(cb, n.toJSOrUndefined(v, v != nil))
	})
	_ = obj.Set("set", func(call goja.FunctionCall) goja.Value {
		cb, args := callback(call.Arguments)
		if len(args) == 0 {
			return reply(cb, goja.Undefined())
		}
		var value goja.Value = goja.Undefined()
		if len(args) > 1 {
			value = args[1]
		}
		name := storeArg(args, 2)
		if keys, ok := n.conv.mustFromJS(args[0]).([]any); ok {
			values, _ := n.conv.mustFromJS(value).([]any)
			for i, k := range keys {
				var v any
				if i < len(values) {
					v = values[i]
				}
				if s, key := target(fmt.Sprint(k), name); s != nil {
					contextSet(s, key, v)
				}
			}
			return reply(cb, goja.Undefined())
		}
		if s, key := target(args[0].String(), name); s != nil {
			contextSet(s, key, n.conv.mustFromJS(value))
		}
		return reply(cb, goja.Undefined())
	})
	_ = obj.Set("keys", func(call goja.FunctionCall) goja.Value {
		cb, args := callback(call.Arguments)
		s := store(storeArg(args, 0))
		keys := []any{}
		if s != nil {
			names := s.Keys()
			sort.Strings(names)
			for _, k := range names {
				keys = append(keys, k)
			}
		}
		return reply(cb, n.conv.toJS(keys))
	})
	return obj
}

// toJSOrUndefined converts a context value. The store keeps v and may hand it
// to others, so nothing of it is left for later.
func (n *Node) toJSOrUndefined(v any, present bool) goja.Value {
	if !present {
		return goja.Undefined()
	}
	return n.conv.toJSNow(v)
}

// contextGet reads key (a path such as "a.b[0]") from s.
func contextGet(s registry.ContextStore, key string) any {
	if s == nil {
		return nil
	}
	segs := pathSegments(key)
	root, ok := s.Get(segs[0])
	if !ok {
		return nil
	}
	v, _ := getPath(root, segs[1:])
	return v
}

// contextSet writes value at key; nil deletes. A nested key copies the top
// level value first, so readers holding the old value never see it change.
func contextSet(s registry.ContextStore, key string, value any) {
	segs := pathSegments(key)
	if len(segs) == 1 {
		if value == nil {
			s.Delete(key)
			return
		}
		s.Set(key, value)
		return
	}
	root := map[string]any{}
	if old, ok := s.Get(segs[0]); ok {
		if m, ok := old.(map[string]any); ok {
			root = registry.CloneMsg(m)
		}
	}
	setPath(root, segs[1:], value)
	s.Set(segs[0], root)
}

// timers tracks setTimeout and setInterval so Close can stop them.
type timers struct {
	mu     sync.Mutex
	next   int64
	byID   map[int64]*timer
	closed bool
}

type timer struct {
	t        *time.Timer
	fn       goja.Callable
	args     []goja.Value
	interval time.Duration // 0 for a timeout
}

func (ts *timers) clear(id int64) {
	ts.mu.Lock()
	defer ts.mu.Unlock()
	if t, ok := ts.byID[id]; ok {
		t.t.Stop()
		delete(ts.byID, id)
	}
}

func (ts *timers) stopAll() {
	ts.mu.Lock()
	defer ts.mu.Unlock()
	ts.closed = true
	for id, t := range ts.byID {
		t.t.Stop()
		delete(ts.byID, id)
	}
}

// setTimer implements setTimeout and setInterval. Callbacks run inside the
// VM like a message does; an error in one is reported as a node error.
func (n *Node) setTimer(call goja.FunctionCall, repeat bool) goja.Value {
	fn, ok := goja.AssertFunction(call.Argument(0))
	if !ok {
		panic(n.vm.NewTypeError("callback must be a function"))
	}
	d := time.Duration(call.Argument(1).ToFloat() * float64(time.Millisecond))
	if d < 0 {
		d = 0
	}
	if repeat && d < time.Millisecond {
		d = time.Millisecond
	}
	var args []goja.Value
	if len(call.Arguments) > 2 {
		args = append(args, call.Arguments[2:]...)
	}

	ts := &n.timers
	ts.mu.Lock()
	defer ts.mu.Unlock()
	ts.next++
	id := ts.next
	if ts.closed {
		return n.vm.ToValue(id)
	}
	t := &timer{fn: fn, args: args}
	if repeat {
		t.interval = d
	}
	t.t = time.AfterFunc(d, func() { n.fire(id) })
	ts.byID[id] = t
	return n.vm.ToValue(id)
}

func (n *Node) fire(id int64) {
	if !n.acquire(n.runCtx) {
		return
	}
	defer n.release()

	ts := &n.timers
	ts.mu.Lock()
	t, ok := ts.byID[id]
	if ok {
		if t.interval > 0 {
			t.t.Reset(t.interval)
		} else {
			delete(ts.byID, id)
		}
	}
	ts.mu.Unlock()
	if !ok {
		return
	}

	_, err := n.guard(n.runCtx, func() (goja.Value, error) {
		return t.fn(goja.Undefined(), t.args...)
	})
	if err != nil && n.runCtx.Err() == nil {
		n.rt.Error(fmt.Errorf("timer: %s", errorText(err)), nil)
	}
}
