package flowmerge

import (
	"bytes"
	"encoding/json"
	"io"
	"maps"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"
)

// maxNesting bounds the depth of a file: indenting a deeper one could take
// far more memory than the file has bytes.
const maxNesting = 100

type missing struct{}

// absent stands for a property or an item that one version does not have,
// as opposed to null.
var absent any = missing{}

func get(object map[string]any, key string) any {
	if v, ok := object[key]; ok {
		return v
	}
	return absent
}

func asValue(object map[string]any) any {
	if object == nil {
		return absent
	}
	return object
}

// asObject reads v as an object; one that is not there is empty.
func asObject(v any) (map[string]any, bool) {
	if v == nil || v == absent {
		return nil, true
	}
	object, ok := v.(map[string]any)
	return object, ok
}

// asList is asObject for lists.
func asList(v any) ([]any, bool) {
	if v == nil || v == absent {
		return nil, true
	}
	list, ok := v.([]any)
	return list, ok
}

// without returns v without some of its properties.
func without(v any, keys []string) any {
	object, ok := v.(map[string]any)
	if !ok || len(keys) == 0 {
		return v
	}
	object = maps.Clone(object)
	for _, key := range keys {
		delete(object, key)
	}
	return object
}

// with returns a copy of object with another value for key.
func with(object map[string]any, key string, v any) map[string]any {
	object = maps.Clone(object)
	object[key] = v
	return object
}

// equal compares by meaning: 1 is 1.0.
func equal(a, b any) bool {
	switch a := a.(type) {
	case map[string]any:
		b, ok := b.(map[string]any)
		return ok && maps.EqualFunc(a, b, equal)
	case []any:
		b, ok := b.([]any)
		return ok && slices.EqualFunc(a, b, equal)
	case json.Number:
		b, ok := b.(json.Number)
		return ok && (a == b || canonical(string(a)) == canonical(string(b)))
	}
	switch b.(type) {
	case map[string]any, []any:
		return false // not comparable with ==
	}
	return a == b
}

// canonical writes a JSON number as digits and an exponent. It never
// expands the exponent, which a foreign file can make huge.
func canonical(number string) string {
	mantissa, exponent, _ := strings.Cut(strings.ToLower(number), "e")
	mantissa, negative := strings.CutPrefix(mantissa, "-")
	whole, fraction, _ := strings.Cut(mantissa, ".")
	digits := strings.TrimLeft(whole+fraction, "0")
	if digits == "" {
		return "0"
	}
	exp := int64(0) // int has 32 bits on small devices
	if exponent != "" {
		var err error
		if exp, err = strconv.ParseInt(exponent, 10, 64); err != nil || exp > 1<<40 || exp < -1<<40 {
			return number
		}
	}
	exp -= int64(len(fraction))
	trimmed := strings.TrimRight(digits, "0")
	exp += int64(len(digits) - len(trimmed))
	if negative {
		trimmed = "-" + trimmed
	}
	return trimmed + "e" + strconv.FormatInt(exp, 10)
}

// file is one version of a file. root is its content if that has the shape
// of its kind.
type file struct {
	data []byte
	root map[string]any
}

func parse(kind Kind, data []byte) file {
	f := file{data: data}
	if data == nil || kind == Other {
		return f
	}
	v, err := decode(data)
	if root, ok := v.(map[string]any); err == nil && ok && hasShape(kind, root) {
		f.root = root
	}
	return f
}

func (f file) same(other file) bool {
	if (f.data == nil) != (other.data == nil) {
		return false
	}
	return bytes.Equal(f.data, other.data) || f.root != nil && other.root != nil && equal(f.root, other.root)
}

// sameButOrder: sorting the tabs changes every flow, which says nothing
// about whether a removed one is still wanted.
func (f file) sameButOrder(other file) bool {
	return f.root != nil && other.root != nil && equal(without(f.root, flowLayout), without(other.root, flowLayout))
}

func (f file) isText() bool { return utf8.Valid(f.data) && bytes.IndexByte(f.data, 0) < 0 }

func (f file) text() any {
	if f.data == nil {
		return nil
	}
	return string(f.data)
}

func decode(data []byte) (any, error) {
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()
	var v any
	if err := decoder.Decode(&v); err != nil {
		return nil, err
	}
	if _, err := decoder.Token(); err != io.EOF {
		return nil, errShape
	}
	if !shallow(v, maxNesting) {
		return nil, errShape
	}
	return v, nil
}

func shallow(v any, depth int) bool {
	switch v := v.(type) {
	case map[string]any:
		for _, child := range v {
			if depth == 0 || !shallow(child, depth-1) {
				return false
			}
		}
	case []any:
		for _, child := range v {
			if depth == 0 || !shallow(child, depth-1) {
				return false
			}
		}
	}
	return true
}

// encode writes a file like projectFile in cmd/go-red.
func encode(root any) ([]byte, error) {
	var out bytes.Buffer
	encoder := json.NewEncoder(&out)
	encoder.SetEscapeHTML(false)
	encoder.SetIndent("", "  ")
	err := encoder.Encode(root)
	return out.Bytes(), err
}

// hasShape checks what the merge of a kind relies on; everything else is
// compared as it is.
func hasShape(kind Kind, root map[string]any) bool {
	switch kind {
	case Flow, Subflow:
		groups, ok := objects(root["groups"])
		if _, nodesOK := objects(root["nodes"]); !ok || !nodesOK {
			return false
		}
		for _, group := range groups {
			if _, ok := stringList(group["nodes"]); !ok {
				return false
			}
		}
		wires, ok := asList(root["connections"])
		return ok && !slices.ContainsFunc(wires, func(v any) bool { return !isWire(v) })
	case Dashboard:
		_, ok := indexBoard(root["sections"])
		return ok
	case Points:
		_, _, ok := indexList(root["points"], "path")
		return ok
	}
	return false
}

func objects(v any) (map[string]map[string]any, bool) {
	all, ok := asObject(v)
	if !ok {
		return nil, false
	}
	out := make(map[string]map[string]any, len(all))
	for key, item := range all {
		object, ok := item.(map[string]any)
		if !ok {
			return nil, false
		}
		out[key] = object
	}
	return out, true
}

func stringList(v any) ([]string, bool) {
	list, ok := asList(v)
	if !ok {
		return nil, false
	}
	out := make([]string, len(list))
	for i, item := range list {
		if out[i], ok = item.(string); !ok {
			return nil, false
		}
	}
	return out, true
}

func isWire(v any) bool {
	wire, ok := v.(map[string]any)
	if !ok {
		return false
	}
	for _, key := range []string{"sourceNode", "targetNode"} {
		if _, ok := wire[key].(string); !ok {
			return false
		}
	}
	for _, key := range []string{"id", "sourcePort", "targetPort"} {
		if _, ok := wire[key].(string); !ok && wire[key] != nil {
			return false
		}
	}
	return true
}

// indexList reads a list of objects that each have a key of their own.
func indexList(v any, key string) (keys []string, items map[string]any, ok bool) {
	list, ok := asList(v)
	if !ok {
		return nil, nil, false
	}
	items = make(map[string]any, len(list))
	for _, item := range list {
		object, _ := item.(map[string]any)
		id, ok := object[key].(string)
		if _, twice := items[id]; !ok || twice {
			return nil, nil, false
		}
		keys = append(keys, id)
		items[id] = item
	}
	return keys, items, true
}

func cmpText(a, b any, key string) int {
	x, _ := a.(map[string]any)
	y, _ := b.(map[string]any)
	return strings.Compare(text(x[key]), text(y[key]))
}
