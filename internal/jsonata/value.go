package jsonata

import (
	"encoding/json"
	"math"
	"math/big"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"
)

// The evaluator works on these values, mirroring JavaScript's types:
//
//	undefined  Go nil (never stored inside an array or object)
//	null       null (the value jnull)
//	number     float64
//	string     string
//	boolean    bool
//	array      *array (input []any is wrapped when it is read)
//	object     *object (ordered) or map[string]any (input, read in place)
//	function   *lambda or *native
//
// Values that come from the caller (the message) are converted lazily by
// norm when they are read, so a large message costs nothing until an
// expression looks into it. Results are converted back by export.

// nullType is JSON null; undefined is Go nil.
type nullType struct{}

var jnull = &nullType{}

// array is a JavaScript array with the flags the reference implementation
// sets on it: sequence (a result sequence that collapses to its single
// item), keepSingleton, outerWrapper, tupleStream and cons (built by an
// array constructor).
type array struct {
	items         []any
	sequence      bool
	keepSingleton bool
	outerWrapper  bool
	tupleStream   bool
	cons          bool
}

func newSeq(items ...any) *array {
	return &array{items: items, sequence: true}
}

func (a *array) push(v any) { a.items = append(a.items, v) }

func (a *array) Len() int { return len(a.items) }

// object is a JavaScript object: keys keep insertion order, except that
// keys that are array indexes come first in ascending numeric order, as
// JavaScript enumerates them.
type object struct {
	keys    []string
	vals    map[string]any
	indexes bool // some key is an array index, see orderedKeys
}

func newObject() *object { return &object{vals: map[string]any{}} }

func (o *object) get(k string) (any, bool) {
	v, ok := o.vals[k]
	return v, ok
}

func (o *object) set(k string, v any) {
	if _, ok := o.vals[k]; !ok {
		o.keys = append(o.keys, k)
		if !o.indexes && isIndexKey(k) {
			o.indexes = true
		}
	}
	o.vals[k] = v
}

func (o *object) del(k string) {
	if _, ok := o.vals[k]; !ok {
		return
	}
	delete(o.vals, k)
	for i, key := range o.keys {
		if key == k {
			o.keys = append(o.keys[:i:i], o.keys[i+1:]...)
			break
		}
	}
}

func (o *object) orderedKeys() []string {
	if !o.indexes {
		return o.keys
	}
	return jsKeyOrder(o.keys)
}

// isIndexKey reports whether k is a canonical array index ("0", "42"),
// which JavaScript enumerates before other keys.
func isIndexKey(k string) bool {
	if k == "" || len(k) > 10 {
		return false
	}
	if k[0] == '0' && len(k) > 1 {
		return false
	}
	for i := 0; i < len(k); i++ {
		if k[i] < '0' || k[i] > '9' {
			return false
		}
	}
	n, err := strconv.ParseUint(k, 10, 64)
	return err == nil && n < 4294967295
}

// jsKeyOrder orders keys as JavaScript enumerates an object's own keys:
// array indexes ascending, then the rest in the given order.
func jsKeyOrder(keys []string) []string {
	var idx, rest []string
	for _, k := range keys {
		if isIndexKey(k) {
			idx = append(idx, k)
		} else {
			rest = append(rest, k)
		}
	}
	sort.Slice(idx, func(i, j int) bool {
		a, _ := strconv.ParseUint(idx[i], 10, 64)
		b, _ := strconv.ParseUint(idx[j], 10, 64)
		return a < b
	})
	return append(idx, rest...)
}

// mapKeys orders the keys of an input map: there is no insertion order, so
// the non-index keys are sorted to keep results deterministic.
func mapKeys(m map[string]any) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return jsKeyOrder(keys)
}

// objKeys returns the keys of an object value (nil for anything else).
func objKeys(v any) []string {
	switch o := v.(type) {
	case *object:
		return o.orderedKeys()
	case map[string]any:
		return mapKeys(o)
	}
	return nil
}

// objGet reads a property of an object value.
func objGet(v any, k string) (any, bool) {
	switch o := v.(type) {
	case *object:
		r, ok := o.vals[k]
		return r, ok
	case map[string]any:
		r, ok := o[k]
		if !ok {
			return nil, false
		}
		return norm(r), true
	}
	return nil, false
}

func isObject(v any) bool {
	switch v.(type) {
	case *object, map[string]any:
		return true
	}
	return false
}

func objLen(v any) int {
	switch o := v.(type) {
	case *object:
		return len(o.keys)
	case map[string]any:
		return len(o)
	}
	return 0
}

// norm converts a value read from the caller's data into the evaluator's
// representation. Internal values pass through unchanged.
func norm(v any) any {
	switch x := v.(type) {
	case nil:
		return jnull
	case float64, string, bool, *array, *object, map[string]any, *nullType, *lambda, *native:
		return v
	case []any:
		items := make([]any, len(x))
		for i, e := range x {
			items[i] = norm(e)
		}
		return &array{items: items}
	case int:
		return float64(x)
	case int64:
		return float64(x)
	case int32:
		return float64(x)
	case int16:
		return float64(x)
	case int8:
		return float64(x)
	case uint:
		return float64(x)
	case uint64:
		return float64(x)
	case uint32:
		return float64(x)
	case uint16:
		return float64(x)
	case uint8:
		return float64(x)
	case float32:
		return float64(x)
	case json.Number:
		f, _ := strconv.ParseFloat(string(x), 64)
		return f
	case []byte:
		items := make([]any, len(x))
		for i, b := range x {
			items[i] = float64(b)
		}
		return &array{items: items}
	case []string:
		items := make([]any, len(x))
		for i, s := range x {
			items[i] = s
		}
		return &array{items: items}
	case map[string]string:
		o := make(map[string]any, len(x))
		for k, s := range x {
			o[k] = s
		}
		return o
	}
	return normReflect(v)
}

// normReflect handles other slices, maps and pointers by reflection, and
// anything else through its JSON encoding.
func normReflect(v any) any {
	rv := reflect.ValueOf(v)
	switch rv.Kind() {
	case reflect.Slice, reflect.Array:
		items := make([]any, rv.Len())
		for i := range items {
			items[i] = norm(rv.Index(i).Interface())
		}
		return &array{items: items}
	case reflect.Map:
		if rv.Type().Key().Kind() == reflect.String {
			o := make(map[string]any, rv.Len())
			it := rv.MapRange()
			for it.Next() {
				o[it.Key().String()] = it.Value().Interface()
			}
			return o
		}
	case reflect.Pointer, reflect.Interface:
		if rv.IsNil() {
			return jnull
		}
		return norm(rv.Elem().Interface())
	case reflect.String:
		return rv.String()
	case reflect.Bool:
		return rv.Bool()
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		return float64(rv.Int())
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		return float64(rv.Uint())
	case reflect.Float32, reflect.Float64:
		return rv.Float()
	}
	b, err := json.Marshal(v)
	if err != nil {
		return nil
	}
	out, err := parseJSON(string(b))
	if err != nil {
		return nil
	}
	return out
}

// export converts a result for the caller: objects to map[string]any,
// arrays to []any, null to nil, and integral numbers to int64 (as goja
// exported them), other numbers to float64.
func export(v any) any { return exportAt(v, 0) }

func exportAt(v any, level int) any {
	tooDeep(level)
	switch x := v.(type) {
	case nil, *nullType:
		return nil
	case float64:
		return exportNumber(x)
	case *array:
		out := make([]any, len(x.items))
		for i, e := range x.items {
			out[i] = exportAt(e, level+1)
		}
		return out
	case *object:
		out := make(map[string]any, len(x.keys))
		for _, k := range x.keys {
			out[k] = exportAt(x.vals[k], level+1)
		}
		return out
	}
	return v
}

func exportNumber(f float64) any {
	if f == math.Trunc(f) && math.Abs(f) <= 1<<53 && !(f == 0 && math.Signbit(f)) {
		return int64(f)
	}
	return f
}

// Function values.
func isFunction(v any) bool {
	switch v.(type) {
	case *lambda, *native:
		return true
	}
	return false
}

func isArray(v any) bool {
	_, ok := v.(*array)
	return ok
}

func isSequence(v any) bool {
	a, ok := v.(*array)
	return ok && a.sequence
}

// isNumeric reports whether v is a number that is not NaN; an infinite
// number is an error (D1001), as in the reference.
func isNumeric(v any) (bool, error) {
	f, ok := v.(float64)
	if !ok || math.IsNaN(f) {
		return false, nil
	}
	if math.IsInf(f, 0) {
		return false, &Error{Code: "D1001", value: f, hasValue: true}
	}
	return true, nil
}

func isArrayOfStrings(v any) bool {
	a, ok := v.(*array)
	if !ok {
		return false
	}
	for _, e := range a.items {
		if _, ok := e.(string); !ok {
			return false
		}
	}
	return true
}

func isArrayOfNumbers(v any) (bool, error) {
	a, ok := v.(*array)
	if !ok {
		return false, nil
	}
	for _, e := range a.items {
		n, err := isNumeric(e)
		if err != nil {
			return false, err
		}
		if !n {
			return false, nil
		}
	}
	return true, nil
}

// maxNesting bounds the recursion of the helpers that walk values, which
// fail like JavaScript's stack overflow on a value that contains itself.
const maxNesting = 100000

func tooDeep(level int) {
	if level > maxNesting {
		panic(&Error{Message: "Maximum call stack size exceeded"})
	}
}

// deepEqual is the reference's isDeepEqual.
func deepEqual(a, b any) bool { return deepEqualAt(a, b, 0) }

func deepEqualAt(a, b any, level int) bool {
	tooDeep(level)
	switch x := a.(type) {
	case nil:
		return b == nil
	case *nullType:
		_, ok := b.(*nullType)
		return ok
	case float64:
		y, ok := b.(float64)
		return ok && x == y
	case string:
		y, ok := b.(string)
		return ok && x == y
	case bool:
		y, ok := b.(bool)
		return ok && x == y
	case *array:
		y, ok := b.(*array)
		if !ok {
			return false
		}
		if x == y {
			return true
		}
		if len(x.items) != len(y.items) {
			return false
		}
		for i := range x.items {
			if !deepEqualAt(x.items[i], y.items[i], level+1) {
				return false
			}
		}
		return true
	case *object, map[string]any:
		if !isObject(b) {
			return false
		}
		if objLen(a) != objLen(b) {
			return false
		}
		for _, k := range objKeys(a) {
			bv, ok := objGet(b, k)
			if !ok {
				return false
			}
			av, _ := objGet(a, k)
			if !deepEqualAt(av, bv, level+1) {
				return false
			}
		}
		return true
	}
	return a == b
}

// numberToString formats a number as JavaScript's Number#toString does.
func numberToString(f float64) string {
	switch {
	case math.IsNaN(f):
		return "NaN"
	case math.IsInf(f, 1):
		return "Infinity"
	case math.IsInf(f, -1):
		return "-Infinity"
	case f == 0:
		return "0"
	}
	if f == math.Trunc(f) && math.Abs(f) < 1e21 {
		if math.Abs(f) < 1<<63 {
			return strconv.FormatInt(int64(f), 10)
		}
	}
	neg := f < 0
	if neg {
		f = -f
	}
	s := strconv.FormatFloat(f, 'e', -1, 64)
	mant, expStr, _ := strings.Cut(s, "e")
	exp, _ := strconv.Atoi(expStr)
	digits := strings.Replace(mant, ".", "", 1)
	k := len(digits)
	n := exp + 1
	var out string
	switch {
	case k <= n && n <= 21:
		out = digits + strings.Repeat("0", n-k)
	case 0 < n && n <= 21:
		out = digits[:n] + "." + digits[n:]
	case -6 < n && n <= 0:
		out = "0." + strings.Repeat("0", -n) + digits
	default:
		e := n - 1
		sign := "+"
		if e < 0 {
			sign = "-"
			e = -e
		}
		if k == 1 {
			out = digits + "e" + sign + strconv.Itoa(e)
		} else {
			out = digits[:1] + "." + digits[1:] + "e" + sign + strconv.Itoa(e)
		}
	}
	if neg {
		return "-" + out
	}
	return out
}

// toPrecision15 rounds to 15 significant digits, as $string does with
// Number(value.toPrecision(15)).
func toPrecision15(f float64) float64 {
	if f == 0 || math.IsNaN(f) || math.IsInf(f, 0) {
		return f
	}
	r, _ := strconv.ParseFloat(strconv.FormatFloat(f, 'e', 14, 64), 64)
	return r
}

// formatRadix formats an integral number in a radix as Number#toString(radix).
func formatRadix(f float64, radix int) string {
	if math.IsNaN(f) {
		return "NaN"
	}
	if math.IsInf(f, 0) {
		if f > 0 {
			return "Infinity"
		}
		return "-Infinity"
	}
	if radix == 10 {
		return numberToString(f)
	}
	if math.Abs(f) < 1<<63 {
		return strconv.FormatInt(int64(f), radix)
	}
	bf := new(big.Float).SetFloat64(f)
	bi, _ := bf.Int(nil)
	return bi.Text(radix)
}

// stringify is JSON.stringify with the replacer $string uses: numbers that
// are not integers are rounded to 15 significant digits, functions become
// "". indent is the number of spaces (0 for compact output).
func stringify(v any, indent int) string {
	var sb strings.Builder
	writeJSON(&sb, v, indent, 0, true)
	return sb.String()
}

// writeJSON writes v; it returns false (writing nothing) for values that
// JSON.stringify omits (undefined).
func writeJSON(sb *strings.Builder, v any, indent, level int, round bool) bool {
	tooDeep(level)
	switch x := v.(type) {
	case nil:
		return false
	case *nullType:
		sb.WriteString("null")
	case bool:
		if x {
			sb.WriteString("true")
		} else {
			sb.WriteString("false")
		}
	case float64:
		if math.IsNaN(x) || math.IsInf(x, 0) {
			sb.WriteString("null")
			return true
		}
		if round && x != math.Trunc(x) {
			x = toPrecision15(x)
		}
		sb.WriteString(numberToString(x))
	case string:
		writeJSONString(sb, x)
	case *lambda, *native:
		sb.WriteString(`""`)
	case *array:
		if len(x.items) == 0 {
			sb.WriteString("[]")
			return true
		}
		sb.WriteByte('[')
		for i, e := range x.items {
			if i > 0 {
				sb.WriteByte(',')
			}
			newline(sb, indent, level+1)
			if !writeJSON(sb, e, indent, level+1, round) {
				sb.WriteString("null")
			}
		}
		newline(sb, indent, level)
		sb.WriteByte(']')
	case *object, map[string]any:
		keys := objKeys(v)
		first := true
		sb.WriteByte('{')
		for _, k := range keys {
			val, _ := objGet(v, k)
			if val == nil {
				continue
			}
			if !first {
				sb.WriteByte(',')
			}
			first = false
			newline(sb, indent, level+1)
			writeJSONString(sb, k)
			sb.WriteByte(':')
			if indent > 0 {
				sb.WriteByte(' ')
			}
			writeJSON(sb, val, indent, level+1, round)
		}
		if !first {
			newline(sb, indent, level)
		}
		sb.WriteByte('}')
	default:
		return writeJSON(sb, norm(v), indent, level, round)
	}
	return true
}

func newline(sb *strings.Builder, indent, level int) {
	if indent == 0 {
		return
	}
	sb.WriteByte('\n')
	sb.WriteString(strings.Repeat(" ", indent*level))
}

func writeJSONString(sb *strings.Builder, s string) {
	sb.WriteByte('"')
	for i := 0; i < len(s); {
		c := s[i]
		if c < utf8.RuneSelf {
			switch c {
			case '"':
				sb.WriteString(`\"`)
			case '\\':
				sb.WriteString(`\\`)
			case '\b':
				sb.WriteString(`\b`)
			case '\f':
				sb.WriteString(`\f`)
			case '\n':
				sb.WriteString(`\n`)
			case '\r':
				sb.WriteString(`\r`)
			case '\t':
				sb.WriteString(`\t`)
			default:
				if c < 0x20 {
					sb.WriteString(`\u00`)
					sb.WriteByte("0123456789abcdef"[c>>4])
					sb.WriteByte("0123456789abcdef"[c&0xF])
				} else {
					sb.WriteByte(c)
				}
			}
			i++
			continue
		}
		_, size := utf8.DecodeRuneInString(s[i:])
		sb.WriteString(s[i : i+size])
		i += size
	}
	sb.WriteByte('"')
}

// hasCycle reports whether a value contains itself.
func hasCycle(v any) bool {
	onPath := map[uintptr]bool{}
	var walk func(v any) bool
	walk = func(v any) bool {
		id, ok := identity(v)
		if !ok {
			return false
		}
		if onPath[id] {
			return true
		}
		onPath[id] = true
		defer delete(onPath, id)
		if a, isArr := v.(*array); isArr {
			for _, e := range a.items {
				if walk(e) {
					return true
				}
			}
			return false
		}
		if _, isObj := v.(*object); !isObj {
			return false // input maps cannot contain evaluator values
		}
		for _, k := range objKeys(v) {
			e, _ := objGet(v, k)
			if walk(e) {
				return true
			}
		}
		return false
	}
	return walk(v)
}

// parseJSON parses JSON text into evaluator values (ordered objects).
func parseJSON(s string) (any, error) {
	dec := json.NewDecoder(strings.NewReader(s))
	dec.UseNumber()
	v, err := decodeValue(dec)
	if err != nil {
		return nil, err
	}
	if dec.More() {
		return nil, &json.SyntaxError{}
	}
	return v, nil
}

func decodeValue(dec *json.Decoder) (any, error) {
	tok, err := dec.Token()
	if err != nil {
		return nil, err
	}
	switch t := tok.(type) {
	case json.Delim:
		switch t {
		case '{':
			o := newObject()
			for dec.More() {
				kt, err := dec.Token()
				if err != nil {
					return nil, err
				}
				k, _ := kt.(string)
				v, err := decodeValue(dec)
				if err != nil {
					return nil, err
				}
				o.set(k, v)
			}
			if _, err := dec.Token(); err != nil {
				return nil, err
			}
			return o, nil
		case '[':
			a := &array{}
			for dec.More() {
				v, err := decodeValue(dec)
				if err != nil {
					return nil, err
				}
				a.items = append(a.items, v)
			}
			if _, err := dec.Token(); err != nil {
				return nil, err
			}
			return a, nil
		}
	case json.Number:
		f, err := strconv.ParseFloat(string(t), 64)
		if err != nil {
			if ne, ok := err.(*strconv.NumError); ok && ne.Err == strconv.ErrRange {
				return f, nil
			}
			return nil, err
		}
		return f, nil
	case string:
		return t, nil
	case bool:
		return t, nil
	case nil:
		return jnull, nil
	}
	return nil, &json.SyntaxError{}
}
