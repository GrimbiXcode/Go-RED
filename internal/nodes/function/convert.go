package function

import (
	"sort"
	"strconv"
	"strings"

	"github.com/dop251/goja"
)

// toJS converts a Go message value into a native JavaScript value: maps
// become plain objects (keys in sorted order, so JSON.stringify is stable),
// slices become arrays and []byte an ArrayBuffer. Other values (numbers,
// strings, handles such as an HTTP response) go through vm.ToValue, so a Go
// handle comes back unchanged when the object is exported again.
func toJS(vm *goja.Runtime, v any) goja.Value {
	switch t := v.(type) {
	case map[string]any:
		obj := vm.NewObject()
		keys := make([]string, 0, len(t))
		for k := range t {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			_ = obj.Set(k, toJS(vm, t[k]))
		}
		return obj
	case []any:
		items := make([]any, len(t))
		for i, e := range t {
			items[i] = toJS(vm, e)
		}
		return vm.NewArray(items...)
	case []byte:
		return vm.ToValue(vm.NewArrayBuffer(append([]byte(nil), t...)))
	case nil:
		return goja.Null()
	default:
		return vm.ToValue(v)
	}
}

// fromJS exports a JavaScript value as a Go message value of the shape the
// rest of the engine expects (encoding/json's): integers become float64,
// ArrayBuffers []byte, and functions are dropped. Exported objects are fresh
// maps, so the result never aliases the VM's objects.
func fromJS(v goja.Value) any {
	if v == nil || goja.IsUndefined(v) || goja.IsNull(v) {
		return nil
	}
	return normalize(v.Export())
}

func normalize(v any) any {
	switch t := v.(type) {
	case map[string]any:
		for k, e := range t {
			if isFunc(e) {
				delete(t, k)
				continue
			}
			t[k] = normalize(e)
		}
		return t
	case []any:
		for i, e := range t {
			if isFunc(e) {
				t[i] = nil
				continue
			}
			t[i] = normalize(e)
		}
		return t
	case int64:
		return float64(t)
	case int:
		return float64(t)
	case int32:
		return float64(t)
	case goja.ArrayBuffer:
		return t.Bytes()
	default:
		return v
	}
}

func isFunc(v any) bool {
	_, ok := v.(func(goja.FunctionCall) goja.Value)
	return ok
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
