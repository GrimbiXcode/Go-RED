package typedvalue

import (
	"fmt"
	"reflect"
	"strconv"
	"strings"
	"unsafe"
)

// Segment is one step of a property path: a key into an object, or an
// index into an array (IsIndex).
type Segment struct {
	Key     string
	Index   int
	IsIndex bool
}

// ParsePath splits a property expression the way Node-RED's
// RED.util.normalisePropertyExpression does: dots separate keys, and
// brackets hold an array index (`parts[0]`) or a quoted key
// (`a["b c"]`, `a['x.y']`). "payload.items[0].name" is payload, items,
// index 0, name. An empty path has no segments (the whole message).
func ParsePath(path string) ([]Segment, error) {
	var segs []Segment
	i, n := 0, len(path)
	expectKey := true // at the start or after a dot
	for i < n {
		c := path[i]
		switch {
		case c == '.':
			if expectKey {
				return nil, fmt.Errorf("typedvalue: invalid property expression %q: empty key at %d", path, i)
			}
			expectKey = true
			i++
			if i == n {
				return nil, fmt.Errorf("typedvalue: invalid property expression %q: ends with a dot", path)
			}
		case c == '[':
			if len(segs) == 0 && expectKey && i == 0 {
				// "[0]" at the start indexes the root; Node-RED rejects it.
				return nil, fmt.Errorf("typedvalue: invalid property expression %q: starts with a bracket", path)
			}
			if expectKey && i > 0 {
				return nil, fmt.Errorf("typedvalue: invalid property expression %q: bracket after a dot at %d", path, i)
			}
			seg, next, err := parseBracket(path, i)
			if err != nil {
				return nil, err
			}
			segs = append(segs, seg)
			i = next
			expectKey = false
			if i < n && path[i] != '.' && path[i] != '[' {
				return nil, fmt.Errorf("typedvalue: invalid property expression %q: unexpected %q at %d", path, path[i], i)
			}
		default:
			if !expectKey {
				return nil, fmt.Errorf("typedvalue: invalid property expression %q: unexpected %q at %d", path, c, i)
			}
			start := i
			for i < n && path[i] != '.' && path[i] != '[' {
				if path[i] == ']' || path[i] == '"' || path[i] == '\'' {
					return nil, fmt.Errorf("typedvalue: invalid property expression %q: unexpected %q at %d", path, path[i], i)
				}
				i++
			}
			segs = append(segs, Segment{Key: path[start:i]})
			expectKey = false
		}
	}
	return segs, nil
}

// parseBracket reads "[0]", "['key']" or "[\"key\"]" starting at path[i]
// == '[' and returns the index after the closing bracket.
func parseBracket(path string, i int) (Segment, int, error) {
	n := len(path)
	j := i + 1
	if j < n && (path[j] == '"' || path[j] == '\'') {
		quote := path[j]
		var b strings.Builder
		j++
		for j < n && path[j] != quote {
			if path[j] == '\\' && j+1 < n {
				j++
			}
			b.WriteByte(path[j])
			j++
		}
		if j+1 >= n || path[j] != quote || path[j+1] != ']' {
			return Segment{}, 0, fmt.Errorf("typedvalue: invalid property expression %q: unterminated quoted key at %d", path, i)
		}
		return Segment{Key: b.String()}, j + 2, nil
	}
	end := strings.IndexByte(path[j:], ']')
	if end < 0 {
		return Segment{}, 0, fmt.Errorf("typedvalue: invalid property expression %q: missing ] at %d", path, i)
	}
	idx, err := strconv.Atoi(strings.TrimSpace(path[j : j+end]))
	if err != nil || idx < 0 {
		return Segment{}, 0, fmt.Errorf("typedvalue: invalid property expression %q: %q is not an array index", path, path[j:j+end])
	}
	return Segment{Index: idx, IsIndex: true}, j + end + 1, nil
}

// segmentsOf parses path for the lookup helpers, which treat an invalid
// expression as a missing property (nil) rather than an error; Validate
// reports it when the node is configured.
func segmentsOf(path string) []Segment {
	segs, err := ParsePath(path)
	if err != nil {
		return nil
	}
	return segs
}

// get walks segs from root. A step that does not fit (a key on a
// non-object, an index on a non-array or out of range) resolves to
// (nil, false), like JavaScript's undefined.
func get(root interface{}, segs []Segment) (interface{}, bool) {
	cur := root
	for _, s := range segs {
		if s.IsIndex {
			arr, ok := cur.([]interface{})
			if !ok || s.Index >= len(arr) {
				return nil, false
			}
			cur = arr[s.Index]
			continue
		}
		m, ok := cur.(map[string]interface{})
		if !ok {
			return nil, false
		}
		cur, ok = m[s.Key]
		if !ok {
			return nil, false
		}
	}
	return cur, true
}

// set writes value at segs below cur and returns the (possibly new)
// container: missing or mistyped containers on the way are created (an
// array when the next step is an index, else an object), and arrays grow
// with nil entries to reach an index, as Node-RED's setMessageProperty
// does.
func set(cur interface{}, segs []Segment, value interface{}) interface{} {
	if len(segs) == 0 {
		return value
	}
	s := segs[0]
	if s.IsIndex {
		arr, _ := cur.([]interface{})
		for len(arr) <= s.Index {
			arr = append(arr, nil)
		}
		arr[s.Index] = set(arr[s.Index], segs[1:], value)
		return arr
	}
	m, ok := cur.(map[string]interface{})
	if !ok {
		m = map[string]interface{}{}
	}
	m[s.Key] = set(m[s.Key], segs[1:], value)
	return m
}

// innermost returns the last object or array that exists on the way to
// segs, the one set changes.
func innermost(root interface{}, segs []Segment) interface{} {
	last := root
	for i := 1; i < len(segs); i++ {
		v, _ := get(root, segs[:i])
		if identity(v) == nil {
			break
		}
		last = v
	}
	return last
}

// contains reports whether container is v or somewhere inside it: the same
// object or array, not an equal one.
func contains(v, container interface{}) bool {
	id := identity(container)
	return id != nil && containsIdentity(v, id)
}

func containsIdentity(v interface{}, id unsafe.Pointer) bool {
	switch c := v.(type) {
	case map[string]interface{}:
		if identity(c) == id {
			return true
		}
		for _, e := range c {
			if containsIdentity(e, id) {
				return true
			}
		}
	case []interface{}:
		if identity(c) == id {
			return true
		}
		for _, e := range c {
			if containsIdentity(e, id) {
				return true
			}
		}
	}
	return false
}

// identity returns a pointer that tells objects and arrays apart, nil for
// other values and arrays without memory. For an array it is the end of its
// memory, which slices of the same array share.
func identity(v interface{}) unsafe.Pointer {
	switch c := v.(type) {
	case map[string]interface{}:
		return reflect.ValueOf(c).UnsafePointer()
	case []interface{}:
		if n := cap(c); n > 0 {
			return unsafe.Pointer(&c[:n][n-1])
		}
	}
	return nil
}

// del removes segs below cur; a missing step is a no-op. Removing an
// array element shortens the array, as JavaScript's delete would leave a
// hole that JSON drops.
func del(cur interface{}, segs []Segment) interface{} {
	if len(segs) == 0 {
		return cur
	}
	s := segs[0]
	last := len(segs) == 1
	if s.IsIndex {
		arr, ok := cur.([]interface{})
		if !ok || s.Index >= len(arr) {
			return cur
		}
		if last {
			return append(arr[:s.Index:s.Index], arr[s.Index+1:]...)
		}
		arr[s.Index] = del(arr[s.Index], segs[1:])
		return arr
	}
	m, ok := cur.(map[string]interface{})
	if !ok {
		return cur
	}
	if last {
		delete(m, s.Key)
		return m
	}
	if child, has := m[s.Key]; has {
		m[s.Key] = del(child, segs[1:])
	}
	return m
}

// copyContainers returns cur with every object and array on the path segs
// copied, so a write through the copy leaves cur unchanged (context values
// are shared with readers that hold the old value).
func copyContainers(cur interface{}, segs []Segment) interface{} {
	if len(segs) == 0 {
		return cur
	}
	s := segs[0]
	switch c := cur.(type) {
	case []interface{}:
		out := append([]interface{}(nil), c...)
		if s.IsIndex && s.Index < len(out) {
			out[s.Index] = copyContainers(out[s.Index], segs[1:])
		}
		return out
	case map[string]interface{}:
		out := make(map[string]interface{}, len(c)+1)
		for k, v := range c {
			out[k] = v
		}
		if !s.IsIndex {
			if child, has := out[s.Key]; has {
				out[s.Key] = copyContainers(child, segs[1:])
			}
		}
		return out
	default:
		return cur
	}
}
