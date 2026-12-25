package function

import (
	"errors"
	"reflect"
	"sort"
	"strconv"
	"strings"

	"github.com/dop251/goja"
)

// Containers below these sizes are converted right away: an accessor costs
// about as much as converting a few values.
const (
	lazyValues = 32   // values in a map or slice, nested ones included
	lazyBytes  = 4096 // length of a []byte
)

var errCircular = errors.New("the value contains itself (circular reference)")

var (
	objectType   = reflect.TypeOf(map[string]any(nil))
	arrayType    = reflect.TypeOf([]any(nil))    // of an Array and a Set
	mapType      = reflect.TypeOf([][2]any(nil)) // of a Map
	integerType  = reflect.TypeOf(int64(0))
	functionType = reflect.TypeOf((func(goja.FunctionCall) goja.Value)(nil))
)

// converter copies values between Go and one JavaScript runtime. Like the
// runtime it is used by one goroutine at a time.
//
// A message is copied on demand: a large map, slice or []byte that is a
// property of an object becomes an accessor property holding the Go value,
// and turns into native objects when the code first reads it. What the code
// never read is copied from Go to Go on the way out, which is several times
// cheaper than the way through JavaScript. The Go values held this way are
// only ever read, so an outgoing message never shares them.
type converter struct {
	vm *goja.Runtime

	// While fromJS reads property probeKey of probeObj, a pending property
	// reports itself in pending instead of converting its value.
	probeObj *goja.Object
	probeKey string
	pending  *lazyProperty

	path []*goja.Object // the objects fromJS is inside of

	buffer *buffers // see buffers()
}

// lazyProperty is the state behind the accessor of a property that has not
// been read yet.
type lazyProperty struct {
	c      *converter
	owner  *goja.Object
	key    string
	source any        // the Go value, until value is set
	value  goja.Value // once read or assigned
}

func (c *converter) defineLazy(obj *goja.Object, key string, source any) {
	p := &lazyProperty{c: c, owner: obj, key: key, source: source}
	_ = obj.DefineAccessorProperty(key, c.vm.ToValue(p.get), c.vm.ToValue(p.set), goja.FLAG_TRUE, goja.FLAG_TRUE)
}

func (p *lazyProperty) get(call goja.FunctionCall) goja.Value {
	c := p.c
	if p.value == nil {
		if c.probeObj != nil && c.probeKey == p.key && call.This == goja.Value(c.probeObj) {
			c.pending = p
			return goja.Undefined()
		}
		p.settle(c.toJS(p.source))
	}
	return p.value
}

func (p *lazyProperty) set(call goja.FunctionCall) goja.Value {
	v := call.Argument(0)
	if call.This == goja.Value(p.owner) {
		p.settle(v)
	} else if obj, ok := call.This.(*goja.Object); ok {
		// An object that inherits the property gets its own.
		if err := defineData(obj, p.key, v); err != nil {
			panic(err)
		}
	}
	return goja.Undefined()
}

// settle turns the accessor into an ordinary data property. That fails on a
// sealed object, where the accessor stays and serves value.
func (p *lazyProperty) settle(v goja.Value) {
	p.value, p.source = v, nil
	_ = defineData(p.owner, p.key, v)
}

func defineData(obj *goja.Object, key string, v goja.Value) error {
	return obj.DefineDataProperty(key, v, goja.FLAG_TRUE, goja.FLAG_TRUE, goja.FLAG_TRUE)
}

// large reports whether converting v is worth postponing.
func large(v any) bool {
	if b, ok := v.([]byte); ok {
		return len(b) >= lazyBytes
	}
	return countValues(v, lazyValues) >= lazyValues
}

// countValues counts the values in v, giving up at limit.
func countValues(v any, limit int) int {
	n := 1
	switch t := v.(type) {
	case map[string]any:
		if len(t) >= limit {
			return limit
		}
		for _, e := range t {
			if n += countValues(e, limit-n); n >= limit {
				break
			}
		}
	case []any:
		if len(t) >= limit {
			return limit
		}
		for _, e := range t {
			if n += countValues(e, limit-n); n >= limit {
				break
			}
		}
	}
	return n
}

// toJS converts a Go message value into a native JavaScript value: maps
// become plain objects (keys in sorted order, so JSON.stringify is stable),
// slices become arrays and []byte a Buffer. Other values (numbers,
// strings, handles such as an HTTP response) go through vm.ToValue, so a Go
// handle comes back unchanged when the object is exported again.
//
// Large properties are converted when they are read, so v must not change
// afterwards; a caller that cannot promise that uses toJSNow.
func (c *converter) toJS(v any) goja.Value { return c.convert(v, true, nil) }

// toJSNow is toJS without postponing anything.
func (c *converter) toJSNow(v any) goja.Value { return c.convert(v, false, nil) }

// convert implements toJS. shape, if not nil, holds the sorted keys of the
// previous element of the same array, which usually has the same ones.
func (c *converter) convert(v any, lazy bool, shape *[]string) goja.Value {
	switch t := v.(type) {
	case map[string]any:
		obj := c.vm.NewObject()
		for _, k := range sortedKeys(t, shape) {
			e := t[k]
			if lazy && large(e) {
				c.defineLazy(obj, k, e)
				continue
			}
			_ = obj.Set(k, c.convert(e, lazy, nil))
		}
		return obj
	case []any:
		items := make([]any, len(t))
		var keys []string
		for i, e := range t {
			items[i] = c.convert(e, lazy, &keys)
		}
		return c.vm.NewArray(items...)
	case []byte:
		return c.buffers().of(c.vm, append([]byte(nil), t...))
	case nil:
		return goja.Null()
	default:
		return c.vm.ToValue(v)
	}
}

func sortedKeys(m map[string]any, shape *[]string) []string {
	if shape != nil && len(*shape) == len(m) {
		same := true
		for _, k := range *shape {
			if _, same = m[k]; !same {
				break
			}
		}
		if same {
			return *shape
		}
	}
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	if shape != nil {
		*shape = keys
	}
	return keys
}

// fromJS exports a JavaScript value as a Go message value of the shape the
// rest of the engine expects (encoding/json's): integers become float64,
// Buffers, Uint8Arrays and ArrayBuffers []byte, and functions are dropped. The result is a fresh
// copy that shares neither the VM's objects nor the values toJS was given.
//
// It fails when a getter throws and for a value that contains itself, which
// no other node could handle.
func (c *converter) fromJS(v goja.Value) (result any, err error) {
	if _, ok := v.(*goja.Object); !ok {
		return c.export(v)
	}
	// A getter may call back into fromJS, for example through node.send.
	path := c.path
	c.path = nil
	defer func() { c.path, c.probeObj = path, nil }()
	if exc := c.vm.Try(func() { result, err = c.export(v) }); exc != nil {
		return nil, exc
	}
	return result, err
}

// mustFromJS is fromJS for functions called by JavaScript code: an error is
// thrown there.
func (c *converter) mustFromJS(v goja.Value) any {
	result, err := c.fromJS(v)
	if err != nil {
		c.throw(err)
	}
	return result
}

func (c *converter) throw(err error) {
	var exc *goja.Exception
	if errors.As(err, &exc) {
		panic(exc.Value())
	}
	panic(c.vm.NewTypeError("%s", err.Error()))
}

func (c *converter) export(v goja.Value) (any, error) {
	if v == nil || goja.IsUndefined(v) || goja.IsNull(v) {
		return nil, nil
	}
	obj, ok := v.(*goja.Object)
	if !ok {
		if v.ExportType() == integerType {
			return v.ToFloat(), nil
		}
		return v.Export(), nil
	}
	var walk func(*goja.Object) (any, error)
	switch typ, class := obj.ExportType(), obj.ClassName(); {
	case class == "String": // new String("x"); as an object it would be a list of characters
		return obj.String(), nil
	case class == "Array" || class == "Arguments":
		walk = c.exportArray
	case typ == arrayType:
		walk = c.exportSet
	case typ == mapType:
		walk = c.exportMap
	case typ == objectType:
		walk = c.exportObject
	default:
		return leaf(obj.Export()), nil
	}

	for _, outer := range c.path {
		if outer == obj {
			return nil, errCircular
		}
	}
	c.path = append(c.path, obj)
	defer func() { c.path = c.path[:len(c.path)-1] }()
	return walk(obj)
}

func (c *converter) exportObject(obj *goja.Object) (any, error) {
	keys := obj.Keys()
	out := make(map[string]any, len(keys))
	for _, k := range keys {
		c.probeObj, c.probeKey = obj, k
		v := obj.Get(k)
		p := c.pending
		c.probeObj, c.pending = nil, nil
		if p != nil {
			out[k] = c.copySource(p.source)
			continue
		}
		if isFunc(v) {
			continue
		}
		e, err := c.export(v)
		if err != nil {
			return nil, err
		}
		out[k] = e
	}
	return out, nil
}

func (c *converter) exportArray(obj *goja.Object) (any, error) {
	out := make([]any, obj.Get("length").ToInteger())
	for i := range out {
		// ExportTo would do this too, at twice the cost.
		e, err := c.exportElement(obj.Get(strconv.Itoa(i)))
		if err != nil {
			return nil, err
		}
		out[i] = e
	}
	return out, nil
}

// exportSet returns the entries as a slice. goja's own export of a Set or
// Map never ends when it contains itself.
func (c *converter) exportSet(obj *goja.Object) (any, error) {
	out := []any{}
	var err error
	c.vm.ForOf(obj, func(v goja.Value) bool {
		var e any
		e, err = c.exportElement(v)
		out = append(out, e)
		return err == nil
	})
	return out, err
}

// exportMap returns the entries as key and value pairs, as goja does.
func (c *converter) exportMap(obj *goja.Object) (any, error) {
	out := [][2]any{}
	var err error
	c.vm.ForOf(obj, func(entry goja.Value) bool {
		var pair [2]any
		for i := range pair {
			if pair[i], err = c.exportElement(entry.(*goja.Object).Get(strconv.Itoa(i))); err != nil {
				return false
			}
		}
		out = append(out, pair)
		return true
	})
	return out, err
}

// exportElement exports a value that has a position to keep, so a function
// becomes nil.
func (c *converter) exportElement(v goja.Value) (any, error) {
	if isFunc(v) {
		return nil, nil
	}
	return c.export(v)
}

func isFunc(v goja.Value) bool {
	obj, ok := v.(*goja.Object)
	return ok && obj.ExportType() == functionType
}

// copySource copies a value toJS was given into what fromJS would have
// made of it.
func (c *converter) copySource(v any) any {
	switch t := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(t))
		for k, e := range t {
			out[k] = c.copySource(e)
		}
		return out
	case []any:
		out := make([]any, len(t))
		for i, e := range t {
			out[i] = c.copySource(e)
		}
		return out
	case []byte:
		return append([]byte{}, t...)
	case string, float64, bool, nil:
		return v
	default:
		return leaf(c.vm.ToValue(v).Export())
	}
}

// leaf brings a value exported by goja into the shape fromJS returns.
func leaf(v any) any {
	switch t := v.(type) {
	case int64:
		return float64(t)
	case goja.ArrayBuffer:
		return append([]byte{}, t.Bytes()...)
	case []byte: // a Uint8Array, exported without copying
		return append([]byte{}, t...)
	default:
		return v
	}
}

// pathSegments splits a context key such as "a.b[2].c" into its segments.
// A key without dots or brackets is one segment.
func pathSegments(key string) []string {
	if !strings.ContainsAny(key, ".[") {
		return []string{key}
	}
	var out []string
	for _, part := range strings.Split(key, ".") {
		for part != "" {
			open := strings.IndexByte(part, '[')
			if open < 0 {
				out = append(out, part)
				break
			}
			if open > 0 {
				out = append(out, part[:open])
			}
			end := strings.IndexByte(part[open:], ']')
			if end < 0 {
				out = append(out, part[open:])
				break
			}
			out = append(out, strings.Trim(part[open+1:open+end], `"'`))
			part = part[open+end+1:]
		}
	}
	return out
}

// getPath reads segments below root (a map or slice).
func getPath(root any, segments []string) (any, bool) {
	cur := root
	for _, seg := range segments {
		switch c := cur.(type) {
		case map[string]any:
			v, ok := c[seg]
			if !ok {
				return nil, false
			}
			cur = v
		case []any:
			i, err := strconv.Atoi(seg)
			if err != nil || i < 0 || i >= len(c) {
				return nil, false
			}
			cur = c[i]
		default:
			return nil, false
		}
	}
	return cur, true
}

// setPath writes value at segments below root, creating maps on the way;
// a nil value deletes the last segment from its map.
func setPath(root map[string]any, segments []string, value any) {
	cur := root
	for _, seg := range segments[:len(segments)-1] {
		next, ok := cur[seg].(map[string]any)
		if !ok {
			next = map[string]any{}
			cur[seg] = next
		}
		cur = next
	}
	last := segments[len(segments)-1]
	if value == nil {
		delete(cur, last)
		return
	}
	cur[last] = value
}
