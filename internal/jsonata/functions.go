package jsonata

import (
	"encoding/base64"
	"math"
	"math/rand/v2"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf16"
	"unicode/utf8"
)

// This file ports the built-in functions of the reference's functions.js
// and their registration in jsonata.js.

// builtins is the static frame: the functions every expression sees.
var builtins = map[string]any{}

func def(name, sig string, arity int, params string, fn func(c *call, args []any) (any, error)) {
	n := &native{name: name, fn: fn, arity: arity, global: true}
	if sig != "" {
		n.sig = mustSignature(sig)
	}
	if params == "" {
		n.params = []string{""}
	} else {
		n.params = strings.Split(params, ",")
	}
	builtins[name] = n
}

func init() {
	def("sum", "<a<n>:n>", 1, "args", fnSum)
	def("count", "<a:n>", 1, "args", fnCount)
	def("max", "<a<n>:n>", 1, "args", fnMax)
	def("min", "<a<n>:n>", 1, "args", fnMin)
	def("average", "<a<n>:n>", 1, "args", fnAverage)
	def("string", "<x-b?:s>", 1, "arg, prettify = false", func(c *call, a []any) (any, error) {
		return fnString(arg(a, 0), truthy(arg(a, 1)))
	})
	def("substring", "<s-nn?:s>", 3, "str, start, length", fnSubstring)
	def("substringBefore", "<s-s:s>", 2, "str, chars", fnSubstringBefore)
	def("substringAfter", "<s-s:s>", 2, "str, chars", fnSubstringAfter)
	def("lowercase", "<s-:s>", 1, "str", fnLowercase)
	def("uppercase", "<s-:s>", 1, "str", fnUppercase)
	def("length", "<s-:n>", 1, "str", fnLength)
	def("trim", "<s-:s>", 1, "str", fnTrim)
	def("pad", "<s-ns?:s>", 3, "str, width, char", fnPad)
	def("match", "<s-f<s:o>n?:a<o>>", 3, "str, regex, limit", fnMatch)
	def("contains", "<s-(sf):b>", 2, "str, token", fnContains)
	def("replace", "<s-(sf)(sf)n?:s>", 4, "str, pattern, replacement, limit", fnReplace)
	def("split", "<s-(sf)n?:a<s>>", 3, "str, separator, limit", fnSplit)
	def("join", "<a<s>s?:s>", 2, "strs, separator", fnJoin)
	def("formatNumber", "<n-so?:s>", 3, "value, picture, options", fnFormatNumber)
	def("formatBase", "<n-n?:s>", 2, "value, radix", fnFormatBase)
	def("formatInteger", "<n-s:s>", 2, "value, picture", fnFormatInteger)
	def("parseInteger", "<s-s:n>", 2, "value, picture", fnParseInteger)
	def("number", "<(nsb)-:n>", 1, "arg", fnNumber)
	def("floor", "<n-:n>", 1, "arg", mathFn(math.Floor))
	def("ceil", "<n-:n>", 1, "arg", mathFn(math.Ceil))
	def("round", "<n-n?:n>", 2, "arg, precision", fnRound)
	def("abs", "<n-:n>", 1, "arg", mathFn(math.Abs))
	def("sqrt", "<n-:n>", 1, "arg", fnSqrt)
	def("power", "<n-n:n>", 2, "arg, exp", fnPower)
	def("random", "<:n>", 0, "", func(c *call, a []any) (any, error) { return rand.Float64(), nil })
	def("boolean", "<x-:b>", 1, "arg", func(c *call, a []any) (any, error) { return fnBoolean(arg(a, 0)) })
	def("not", "<x-:b>", 1, "arg", fnNot)
	def("map", "<af>", 2, "arr, func", fnMap)
	def("zip", "<a+>", 0, "", fnZip)
	def("filter", "<af>", 2, "arr, func", fnFilter)
	def("single", "<af?>", 2, "arr, func", fnSingle)
	def("reduce", "<afj?:j>", 3, "sequence, func, init", fnFoldLeft)
	def("sift", "<o-f?:o>", 2, "arg, func", fnSift)
	def("keys", "<x-:a<s>>", 1, "arg", func(c *call, a []any) (any, error) { return fnKeys(arg(a, 0)), nil })
	def("lookup", "<x-s:x>", 2, "input, key", func(c *call, a []any) (any, error) {
		k, _ := arg(a, 1).(string)
		return fnLookup(arg(a, 0), k), nil
	})
	def("append", "<xx:a>", 2, "arg1, arg2", func(c *call, a []any) (any, error) { return fnAppend(arg(a, 0), arg(a, 1)), nil })
	def("exists", "<x:b>", 1, "arg", func(c *call, a []any) (any, error) { return arg(a, 0) != nil, nil })
	def("spread", "<x-:a<o>>", 1, "arg", func(c *call, a []any) (any, error) { return fnSpread(arg(a, 0)), nil })
	def("merge", "<a<o>:o>", 1, "arg", fnMerge)
	def("reverse", "<a:a>", 1, "arr", fnReverse)
	def("each", "<o-f:a>", 2, "obj, func", fnEach)
	def("error", "<s?:x>", 1, "message", fnError)
	def("assert", "<bs?:x>", 2, "condition, message", fnAssert)
	def("type", "<x:s>", 1, "value", fnType)
	def("sort", "<af?:a>", 2, "arr, comparator", fnSort)
	def("shuffle", "<a:a>", 1, "arr", fnShuffle)
	def("distinct", "<x:x>", 1, "arr", fnDistinct)
	def("base64encode", "<s-:s>", 1, "str", fnBase64Encode)
	def("base64decode", "<s-:s>", 1, "str", fnBase64Decode)
	def("encodeUrlComponent", "<s-:s>", 1, "str", urlFn("encodeUrlComponent", encodeURIComponent))
	def("encodeUrl", "<s-:s>", 1, "str", urlFn("encodeUrl", encodeURI))
	def("decodeUrlComponent", "<s-:s>", 1, "str", urlFn("decodeUrlComponent", decodeURIComponent))
	def("decodeUrl", "<s-:s>", 1, "str", urlFn("decodeUrl", decodeURI))
	def("eval", "<sx?:x>", 2, "expr, focus", fnEval)
	def("toMillis", "<s-s?:n>", 2, "timestamp, picture", fnToMillis)
	def("fromMillis", "<n-s?s?:s>", 3, "millis, picture, timezone", fnFromMillis)
	def("clone", "<(oa)-:o>", 1, "arg", fnClone)
	def("now", "<s?s?:s>", 2, "picture, timezone", fnNow)
	def("millis", "<:n>", 0, "", func(c *call, a []any) (any, error) {
		return float64(c.ev.timestamp.UnixMilli()), nil
	})
}

func arg(a []any, i int) any {
	if i < len(a) {
		return a[i]
	}
	return nil
}

// num converts an argument to a number as JavaScript arithmetic would
// for the values that reach a function without signature validation.
func num(v any) float64 {
	switch x := v.(type) {
	case float64:
		return x
	case bool:
		if x {
			return 1
		}
		return 0
	case *nullType:
		return 0
	case string:
		f, err := strconv.ParseFloat(strings.TrimSpace(x), 64)
		if err != nil {
			if strings.TrimSpace(x) == "" {
				return 0
			}
			return math.NaN()
		}
		return f
	}
	return math.NaN()
}

func str(v any) string {
	if s, ok := v.(string); ok {
		return s
	}
	return jsToString(v)
}

// callFunc invokes a function argument the way the reference's natives
// do with func.apply(this, args).
func (c *call) callFunc(f any, args []any) (any, error) {
	switch fn := f.(type) {
	case *native:
		if fn.raw {
			return fn.fn(c, args)
		}
		return c.ev.apply(fn, args, nil, c.env, nil)
	case *lambda:
		return c.ev.apply(fn, args, fn.input, c.env, nil)
	}
	return nil, &Error{Code: "T1006"}
}

func fnSum(c *call, a []any) (any, error) {
	v := arg(a, 0)
	if v == nil {
		return nil, nil
	}
	total := 0.0
	for _, n := range items(v) {
		total += num(n)
	}
	return total, nil
}

func fnCount(c *call, a []any) (any, error) {
	v := arg(a, 0)
	if v == nil {
		return 0.0, nil
	}
	return float64(len(items(v))), nil
}

func fnMax(c *call, a []any) (any, error) {
	list := items(arg(a, 0))
	if len(list) == 0 {
		return nil, nil
	}
	m := math.Inf(-1)
	for _, v := range list {
		f := num(v)
		if math.IsNaN(f) {
			return math.NaN(), nil
		}
		if f > m {
			m = f
		}
	}
	return m, nil
}

func fnMin(c *call, a []any) (any, error) {
	list := items(arg(a, 0))
	if len(list) == 0 {
		return nil, nil
	}
	m := math.Inf(1)
	for _, v := range list {
		f := num(v)
		if math.IsNaN(f) {
			return math.NaN(), nil
		}
		if f < m {
			m = f
		}
	}
	return m, nil
}

func fnAverage(c *call, a []any) (any, error) {
	list := items(arg(a, 0))
	if len(list) == 0 {
		return nil, nil
	}
	total := 0.0
	for _, v := range list {
		total += num(v)
	}
	return total / float64(len(list)), nil
}

// fnString is $string: strings as they are, functions as "", other
// values as JSON.
func fnString(v any, prettify bool) (any, error) {
	switch x := v.(type) {
	case nil:
		return nil, nil
	case string:
		return x, nil
	case *lambda, *native:
		return "", nil
	case float64:
		if math.IsInf(x, 0) || math.IsNaN(x) {
			return nil, errValue("D3001", x)
		}
	case *array:
		if x.outerWrapper && len(x.items) > 0 {
			v = x.items[0]
		}
	}
	if hasCycle(v) {
		return nil, &Error{Message: "Converting circular structure to JSON"}
	}
	if inf, ok := findInfinite(v); ok {
		return nil, errValue("D1001", inf)
	}
	indent := 0
	if prettify {
		indent = 2
	}
	var sb strings.Builder
	if !writeJSON(&sb, v, indent, 0, true) {
		return nil, nil
	}
	return sb.String(), nil
}

// findInfinite finds an infinite number inside a value, which the
// reference's JSON replacer rejects (D1001).
func findInfinite(v any) (float64, bool) { return findInfiniteAt(v, 0) }

func findInfiniteAt(v any, level int) (float64, bool) {
	tooDeep(level)
	switch x := v.(type) {
	case float64:
		return x, math.IsInf(x, 0)
	case *array:
		for _, e := range x.items {
			if f, ok := findInfiniteAt(e, level+1); ok {
				return f, true
			}
		}
	case *object, map[string]any:
		for _, k := range objKeys(x) {
			e, _ := objGet(x, k)
			if f, ok := findInfiniteAt(e, level+1); ok {
				return f, true
			}
		}
	}
	return 0, false
}

func sliceIndex(index float64, length int) int {
	if index < 0 {
		index = math.Ceil(index)
	} else {
		index = math.Floor(index)
	}
	if math.IsNaN(index) {
		index = 0
	}
	if index < 0 {
		return int(math.Max(float64(length)+index, 0))
	}
	return int(math.Min(index, float64(length)))
}

func fnSubstring(c *call, a []any) (any, error) {
	sv := arg(a, 0)
	if sv == nil {
		return nil, nil
	}
	s := str(sv)
	runes := []rune(s)
	strLength := len(runes)
	start := num(arg(a, 1))
	if arg(a, 1) == nil {
		start = math.NaN()
	}
	if float64(strLength)+start < 0 {
		start = 0
	}
	end := float64(strLength)
	if l := arg(a, 2); l != nil {
		length := num(l)
		if length <= 0 {
			return "", nil
		}
		if start >= 0 {
			end = start + length
		} else {
			end = float64(strLength) + start + length
		}
	}
	from := sliceIndex(start, strLength)
	to := sliceIndex(end, strLength)
	if from < to {
		return string(runes[from:to]), nil
	}
	return "", nil
}

func fnSubstringBefore(c *call, a []any) (any, error) {
	sv := arg(a, 0)
	if sv == nil {
		return nil, nil
	}
	s, chars := str(sv), str(arg(a, 1))
	if i := strings.Index(s, chars); i > -1 {
		return s[:i], nil
	}
	return s, nil
}

func fnSubstringAfter(c *call, a []any) (any, error) {
	sv := arg(a, 0)
	if sv == nil {
		return nil, nil
	}
	s, chars := str(sv), str(arg(a, 1))
	if i := strings.Index(s, chars); i > -1 {
		return s[i+len(chars):], nil
	}
	return s, nil
}

func fnLowercase(c *call, a []any) (any, error) {
	sv := arg(a, 0)
	if sv == nil {
		return nil, nil
	}
	return jsLower(str(sv)), nil
}

func fnUppercase(c *call, a []any) (any, error) {
	sv := arg(a, 0)
	if sv == nil {
		return nil, nil
	}
	return jsUpper(str(sv)), nil
}

func jsUpper(s string) string {
	if isASCII(s) {
		return strings.ToUpper(s)
	}
	var sb strings.Builder
	for _, r := range s {
		switch r {
		case 'ß':
			sb.WriteString("SS")
		case 'ŉ':
			sb.WriteString("ʼN")
		default:
			sb.WriteString(strings.ToUpper(string(r)))
		}
	}
	return sb.String()
}

func jsLower(s string) string {
	if isASCII(s) {
		return strings.ToLower(s)
	}
	var sb strings.Builder
	for _, r := range s {
		if r == 'İ' {
			sb.WriteString("i\u0307")
		} else {
			sb.WriteString(strings.ToLower(string(r)))
		}
	}
	return sb.String()
}

func fnLength(c *call, a []any) (any, error) {
	sv := arg(a, 0)
	if sv == nil {
		return nil, nil
	}
	return float64(utf8.RuneCountInString(str(sv))), nil
}

var whitespaceRun = regexp.MustCompile(`[ \t\n\r]+`)

func fnTrim(c *call, a []any) (any, error) {
	sv := arg(a, 0)
	if sv == nil {
		return nil, nil
	}
	r := whitespaceRun.ReplaceAllString(str(sv), " ")
	r = strings.TrimPrefix(r, " ")
	r = strings.TrimSuffix(r, " ")
	return r, nil
}

func fnPad(c *call, a []any) (any, error) {
	sv := arg(a, 0)
	if sv == nil {
		return nil, nil
	}
	s := str(sv)
	char := " "
	if cv, ok := arg(a, 2).(string); ok && cv != "" {
		char = cv
	}
	width := math.Trunc(num(arg(a, 1)))
	padLength := math.Abs(width) - float64(utf8.RuneCountInString(s))
	if !(padLength > 0) {
		return s, nil
	}
	if padLength > 1e7 {
		return nil, errValue("D2016", padLength)
	}
	cr := []rune(char)
	n := int(padLength)
	padding := strings.Repeat(char, n/len(cr)) + string(cr[:n%len(cr)])
	if width > 0 {
		return s + padding, nil
	}
	return padding + s, nil
}

// field reads a property of a matcher result.
func field(v any, k string) any {
	r, _ := objGet(v, k)
	return r
}

func (c *call) evaluateMatcher(matcher any, s any) (any, error) {
	result, err := c.callFunc(matcher, []any{s})
	if err != nil {
		return nil, err
	}
	if truthy(result) {
		_, startNum := field(result, "start").(float64)
		_, groupsArr := field(result, "groups").(*array)
		if !(startNum || groupsArr || isFunction(field(result, "next"))) {
			return nil, &Error{Code: "T1010"}
		}
	}
	return result, nil
}

func fnContains(c *call, a []any) (any, error) {
	sv, token := arg(a, 0), arg(a, 1)
	if sv == nil || token == nil {
		return nil, nil
	}
	s := str(sv)
	if t, ok := token.(string); ok {
		return strings.Contains(s, t), nil
	}
	m, err := c.evaluateMatcher(token, s)
	if err != nil {
		return nil, err
	}
	return m != nil, nil
}

func limitArg(v any) (float64, bool) {
	if v == nil {
		return 0, false
	}
	return num(v), true
}

func fnMatch(c *call, a []any) (any, error) {
	sv := arg(a, 0)
	if sv == nil {
		return nil, nil
	}
	limit, hasLimit := limitArg(arg(a, 2))
	if hasLimit && limit < 0 {
		e := errValue("D3040", limit)
		e.index = 3
		return nil, e
	}
	result := newSeq()
	if !hasLimit || limit > 0 {
		count := 0.0
		matches, err := c.evaluateMatcher(arg(a, 1), str(sv))
		if err != nil {
			return nil, err
		}
		for matches != nil && (!hasLimit || count < limit) {
			o := newObject()
			o.set("match", field(matches, "match"))
			o.set("index", field(matches, "start"))
			o.set("groups", field(matches, "groups"))
			result.push(o)
			matches, err = c.evaluateMatcher(field(matches, "next"), nil)
			if err != nil {
				return nil, err
			}
			count++
		}
	}
	return result, nil
}

func fnReplace(c *call, a []any) (any, error) {
	sv, pattern, replacement := arg(a, 0), arg(a, 1), arg(a, 2)
	if sv == nil || pattern == nil {
		return nil, nil
	}
	s := str(sv)
	if pattern == "" {
		e := errValue("D3010", pattern)
		e.index = 2
		return nil, e
	}
	limit, hasLimit := limitArg(arg(a, 3))
	if hasLimit && limit < 0 {
		e := errValue("D3011", limit)
		e.index = 4
		return nil, e
	}
	var replacer func(m any) (any, error)
	if rs, ok := replacement.(string); ok {
		replacer = func(m any) (any, error) { return substituteGroups(rs, m), nil }
	} else {
		replacer = func(m any) (any, error) { return c.callFunc(replacement, []any{m}) }
	}
	if hasLimit && !(limit > 0) {
		return s, nil
	}
	count := 0.0
	if p, ok := pattern.(string); ok {
		rs := str(replacement)
		var sb strings.Builder
		pos := 0
		for {
			i := strings.Index(s[pos:], p)
			if i < 0 || (hasLimit && count >= limit) {
				break
			}
			sb.WriteString(s[pos : pos+i])
			sb.WriteString(rs)
			pos += i + len(p)
			count++
		}
		sb.WriteString(s[pos:])
		return sb.String(), nil
	}
	matches, err := c.evaluateMatcher(pattern, s)
	if err != nil {
		return nil, err
	}
	if matches == nil {
		return s, nil
	}
	var sb strings.Builder
	position := 0
	for matches != nil && (!hasLimit || count < limit) {
		start := int(num(field(matches, "start")))
		sb.WriteString(substr16(s, position, start))
		with, err := replacer(matches)
		if err != nil {
			return nil, err
		}
		ws, ok := with.(string)
		if !ok {
			return nil, errValue("D3012", with)
		}
		sb.WriteString(ws)
		position = start + len16(str(field(matches, "match")))
		count++
		matches, err = c.evaluateMatcher(field(matches, "next"), nil)
		if err != nil {
			return nil, err
		}
	}
	sb.WriteString(substr16(s, position, len16(s)))
	return sb.String(), nil
}

// substituteGroups expands $0, $n and $$ in a replacement string.
func substituteGroups(replacement string, m any) string {
	groups := items(field(m, "groups"))
	var sb strings.Builder
	position := 0
	index := strings.IndexByte(replacement, '$')
	for index != -1 && position < len(replacement) {
		sb.WriteString(replacement[position:index])
		position = index + 1
		var dollar byte
		if position < len(replacement) {
			dollar = replacement[position]
		}
		switch {
		case dollar == '$':
			sb.WriteByte('$')
			position++
		case dollar == '0':
			sb.WriteString(str(field(m, "match")))
			position++
		default:
			maxDigits := 1
			if len(groups) > 0 {
				maxDigits = int(math.Floor(math.Log(float64(len(groups)))*math.Log10E)) + 1
			}
			end := min(position+maxDigits, len(replacement))
			idx, ok := parseIntPrefix(replacement[position:end])
			if maxDigits > 1 && idx > len(groups) {
				end = min(position+maxDigits-1, len(replacement))
				idx, ok = parseIntPrefix(replacement[position:end])
			}
			if ok {
				if len(groups) > 0 && idx-1 >= 0 && idx-1 < len(groups) {
					if g, isStr := groups[idx-1].(string); isStr {
						sb.WriteString(g)
					}
				}
				position += len(strconv.Itoa(idx))
			} else {
				sb.WriteByte('$')
			}
		}
		next := strings.IndexByte(replacement[position:], '$')
		if next < 0 {
			index = -1
		} else {
			index = position + next
		}
	}
	if position < len(replacement) {
		sb.WriteString(replacement[position:])
	}
	return sb.String()
}

// parseIntPrefix is parseInt(s, 10).
func parseIntPrefix(s string) (int, bool) {
	s = strings.TrimLeft(s, " \t\n\r\v\f")
	neg := false
	if s != "" && (s[0] == '+' || s[0] == '-') {
		neg = s[0] == '-'
		s = s[1:]
	}
	n, digits := 0, 0
	for digits < len(s) && s[digits] >= '0' && s[digits] <= '9' {
		n = n*10 + int(s[digits]-'0')
		digits++
	}
	if digits == 0 {
		return 0, false
	}
	if neg {
		n = -n
	}
	return n, true
}

func fnSplit(c *call, a []any) (any, error) {
	sv, sep := arg(a, 0), arg(a, 1)
	if sv == nil || sep == nil {
		return nil, nil
	}
	s := str(sv)
	limit, hasLimit := limitArg(arg(a, 2))
	if hasLimit && limit < 0 {
		e := errValue("D3020", limit)
		e.index = 3
		return nil, e
	}
	result := &array{items: []any{}}
	if hasLimit && !(limit > 0) {
		return result, nil
	}
	if p, ok := sep.(string); ok {
		var parts []string
		if p == "" {
			for _, u := range utf16.Encode([]rune(s)) {
				parts = append(parts, string(utf16.Decode([]uint16{u})))
			}
		} else {
			parts = strings.Split(s, p)
		}
		for i, part := range parts {
			if hasLimit && float64(i) >= math.Floor(limit) {
				break
			}
			result.items = append(result.items, part)
		}
		return result, nil
	}
	count := 0.0
	matches, err := c.evaluateMatcher(sep, s)
	if err != nil {
		return nil, err
	}
	if matches == nil {
		result.items = append(result.items, s)
		return result, nil
	}
	start := 0
	for matches != nil && (!hasLimit || count < limit) {
		ms := int(num(field(matches, "start")))
		result.items = append(result.items, substr16(s, start, ms))
		start = int(num(field(matches, "end")))
		matches, err = c.evaluateMatcher(field(matches, "next"), nil)
		if err != nil {
			return nil, err
		}
		count++
	}
	if !hasLimit || count < limit {
		result.items = append(result.items, substr16(s, start, len16(s)))
	}
	return result, nil
}

func fnJoin(c *call, a []any) (any, error) {
	v := arg(a, 0)
	if v == nil {
		return nil, nil
	}
	sep := ""
	if s := arg(a, 1); s != nil {
		sep = str(s)
	}
	parts := make([]string, 0, len(items(v)))
	for _, e := range items(v) {
		if e == nil || e == any(jnull) {
			parts = append(parts, "")
		} else {
			parts = append(parts, str(e))
		}
	}
	return strings.Join(parts, sep), nil
}

func fnFormatBase(c *call, a []any) (any, error) {
	v := arg(a, 0)
	if v == nil {
		return nil, nil
	}
	value := jsRound(num(v), 0)
	radix := 10.0
	if r := arg(a, 1); r != nil {
		radix = jsRound(num(r), 0)
	}
	if radix < 2 || radix > 36 || math.IsNaN(radix) {
		return nil, errValue("D3100", radix)
	}
	return formatRadix(value, int(radix)), nil
}

var (
	decimalNumber = regexp.MustCompile(`^-?[0-9]+(\.[0-9]+)?([Ee][-+]?[0-9]+)?$`)
	prefixNumber  = regexp.MustCompile(`^(0[xX][0-9A-Fa-f]+)|(0[oO][0-7]+)|(0[bB][0-1]+)$`)
)

func fnNumber(c *call, a []any) (any, error) {
	v := arg(a, 0)
	switch x := v.(type) {
	case nil:
		return nil, nil
	case float64:
		return x, nil
	case bool:
		if x {
			return 1.0, nil
		}
		return 0.0, nil
	case string:
		if decimalNumber.MatchString(x) {
			f, err := strconv.ParseFloat(x, 64)
			if err == nil && !math.IsInf(f, 0) {
				return f, nil
			}
		}
		if prefixNumber.MatchString(x) {
			return jsNumberFromPrefixed(x), nil
		}
	}
	e := errValue("D3030", v)
	e.index = 1
	return nil, e
}

// jsNumberFromPrefixed is Number(s) for 0x, 0o and 0b literals.
func jsNumberFromPrefixed(s string) float64 {
	t := strings.TrimSpace(s)
	if len(t) < 3 {
		return math.NaN()
	}
	base := 0
	switch t[1] {
	case 'x', 'X':
		base = 16
	case 'o', 'O':
		base = 8
	case 'b', 'B':
		base = 2
	}
	if t[0] != '0' || base == 0 {
		return math.NaN()
	}
	f := 0.0
	for _, ch := range t[2:] {
		d, err := strconv.ParseInt(string(ch), base, 64)
		if err != nil {
			return math.NaN()
		}
		f = f*float64(base) + float64(d)
	}
	return f
}

func mathFn(f func(float64) float64) func(c *call, a []any) (any, error) {
	return func(c *call, a []any) (any, error) {
		v := arg(a, 0)
		if v == nil {
			return nil, nil
		}
		return f(num(v)), nil
	}
}

// jsMathRound is JavaScript's Math.round (halves round up).
func jsMathRound(x float64) float64 {
	if math.IsNaN(x) || math.IsInf(x, 0) {
		return x
	}
	f := math.Floor(x)
	if x-f >= 0.5 {
		f++
	}
	if f == 0 && (x < 0 || math.Signbit(x)) {
		return math.Copysign(0, -1)
	}
	return f
}

// jsRound is $round: half to even, at precision decimal places, shifting
// the decimal point in the number's text to avoid binary rounding errors.
func jsRound(x float64, precision float64) float64 {
	usePrecision := precision != 0 && !math.IsNaN(precision)
	if usePrecision {
		x = shiftDecimal(x, precision)
	}
	result := jsMathRound(x)
	diff := result - x
	if math.Abs(diff) == 0.5 && math.Abs(math.Mod(result, 2)) == 1 {
		result--
	}
	if usePrecision {
		result = shiftDecimal(result, -precision)
	}
	if result == 0 {
		result = 0
	}
	return result
}

func shiftDecimal(x, by float64) float64 {
	s := numberToString(x)
	mant, exp, hasExp := strings.Cut(s, "e")
	e := by
	if hasExp {
		n, _ := strconv.ParseFloat(exp, 64)
		e = n + by
	}
	f, err := strconv.ParseFloat(mant+"e"+numberToString(e), 64)
	if err != nil {
		if ne, ok := err.(*strconv.NumError); ok && ne.Err == strconv.ErrRange {
			return f
		}
		return math.NaN()
	}
	return f
}

func fnRound(c *call, a []any) (any, error) {
	v := arg(a, 0)
	if v == nil {
		return nil, nil
	}
	p := 0.0
	if pv := arg(a, 1); pv != nil {
		p = num(pv)
	}
	return jsRound(num(v), p), nil
}

func fnSqrt(c *call, a []any) (any, error) {
	v := arg(a, 0)
	if v == nil {
		return nil, nil
	}
	x := num(v)
	if x < 0 {
		e := errValue("D3060", x)
		e.index = 1
		return nil, e
	}
	return math.Sqrt(x), nil
}

func fnPower(c *call, a []any) (any, error) {
	v := arg(a, 0)
	if v == nil {
		return nil, nil
	}
	base, exp := num(v), num(arg(a, 1))
	r := math.Pow(base, exp)
	if (base == 1 || base == -1) && math.IsInf(exp, 0) {
		r = math.NaN()
	}
	if math.IsInf(r, 0) || math.IsNaN(r) {
		e := errValue("D3061", base)
		e.index = 1
		e.exp = exp
		return nil, e
	}
	return r, nil
}

// fnBoolean casts to the effective boolean value; undefined stays
// undefined (nil).
func fnBoolean(v any) (any, error) {
	switch x := v.(type) {
	case nil:
		return nil, nil
	case *array:
		if len(x.items) == 1 {
			return fnBoolean(x.items[0])
		}
		for _, e := range x.items {
			b, err := fnBoolean(e)
			if err != nil {
				return nil, err
			}
			if b == true {
				return true, nil
			}
		}
		return false, nil
	case string:
		return x != "", nil
	case float64:
		ok, err := isNumeric(x)
		if err != nil {
			return nil, err
		}
		return ok && x != 0, nil
	case bool:
		return x, nil
	case *object, map[string]any:
		return objLen(x) > 0, nil
	}
	return false, nil
}

func fnNot(c *call, a []any) (any, error) {
	v := arg(a, 0)
	if v == nil {
		return nil, nil
	}
	b, err := fnBoolean(v)
	if err != nil {
		return nil, err
	}
	return b != true, nil
}

func hofArgs(fn any, a1, a2, a3 any) []any {
	args := []any{a1}
	n := arity(fn)
	if n >= 2 {
		args = append(args, a2)
	}
	if n >= 3 {
		args = append(args, a3)
	}
	return args
}

func fnMap(c *call, a []any) (any, error) {
	arr, fn := arg(a, 0), arg(a, 1)
	if arr == nil {
		return nil, nil
	}
	result := newSeq()
	for i, v := range items(arr) {
		res, err := c.callFunc(fn, hofArgs(fn, v, float64(i), arr))
		if err != nil {
			return nil, err
		}
		if res != nil {
			result.push(res)
		}
	}
	return result, nil
}

func fnFilter(c *call, a []any) (any, error) {
	arr, fn := arg(a, 0), arg(a, 1)
	if arr == nil {
		return nil, nil
	}
	result := newSeq()
	for i, v := range items(arr) {
		res, err := c.callFunc(fn, hofArgs(fn, v, float64(i), arr))
		if err != nil {
			return nil, err
		}
		b, err := fnBoolean(res)
		if err != nil {
			return nil, err
		}
		if b == true {
			result.push(v)
		}
	}
	return result, nil
}

func fnSingle(c *call, a []any) (any, error) {
	arr, fn := arg(a, 0), arg(a, 1)
	if arr == nil {
		return nil, nil
	}
	found := false
	var result any
	for i, v := range items(arr) {
		positive := true
		if fn != nil {
			res, err := c.callFunc(fn, hofArgs(fn, v, float64(i), arr))
			if err != nil {
				return nil, err
			}
			b, err := fnBoolean(res)
			if err != nil {
				return nil, err
			}
			positive = b == true
		}
		if positive {
			if found {
				return nil, &Error{Code: "D3138", index: i}
			}
			result = v
			found = true
		}
	}
	if !found {
		return nil, &Error{Code: "D3139"}
	}
	return result, nil
}

func fnZip(c *call, a []any) (any, error) {
	length := math.MaxInt
	for _, v := range a {
		if arr, ok := v.(*array); ok {
			length = min(length, len(arr.items))
		} else {
			length = 0
		}
	}
	if len(a) == 0 {
		length = 0
	}
	result := &array{items: []any{}}
	for i := 0; i < length; i++ {
		t := make([]any, len(a))
		for j, v := range a {
			t[j] = v.(*array).items[i]
		}
		result.items = append(result.items, &array{items: t})
	}
	return result, nil
}

func fnFoldLeft(c *call, a []any) (any, error) {
	seq, fn, init := arg(a, 0), arg(a, 1), arg(a, 2)
	if seq == nil {
		return nil, nil
	}
	n := arity(fn)
	if n < 2 {
		return nil, &Error{Code: "D3050", index: 1}
	}
	list := items(seq)
	var result any
	index := 0
	if init == nil && len(list) > 0 {
		result = list[0]
		index = 1
	} else {
		result = init
	}
	for ; index < len(list); index++ {
		args := []any{result, list[index]}
		if n >= 3 {
			args = append(args, float64(index))
		}
		if n >= 4 {
			args = append(args, seq)
		}
		var err error
		result, err = c.callFunc(fn, args)
		if err != nil {
			return nil, err
		}
	}
	return result, nil
}

func fnKeys(v any) any {
	result := newSeq()
	if arr, ok := v.(*array); ok {
		merge := newObject()
		for _, e := range arr.items {
			for _, k := range items(fnKeys(e)) {
				merge.set(k.(string), true)
			}
		}
		return fnKeys(merge)
	}
	if isObject(v) {
		for _, k := range objKeys(v) {
			result.push(k)
		}
	}
	return result
}

// fnLookup is $lookup and the evaluation of a name step.
func fnLookup(input any, key string) any {
	if arr, ok := input.(*array); ok {
		result := newSeq()
		for _, e := range arr.items {
			res := fnLookup(e, key)
			if res == nil {
				continue
			}
			if ra, ok := res.(*array); ok {
				result.items = append(result.items, ra.items...)
			} else {
				result.items = append(result.items, res)
			}
		}
		return result
	}
	v, _ := objGet(input, key)
	return v
}

// fnAppend is $append; like Array#concat its result is a new plain array.
func fnAppend(a1, a2 any) any {
	if a1 == nil {
		return a2
	}
	if a2 == nil {
		return a1
	}
	var l, r []any
	if a, ok := a1.(*array); ok {
		l = a.items
	} else {
		l = []any{a1}
	}
	if a, ok := a2.(*array); ok {
		r = a.items
	} else {
		r = []any{a2}
	}
	out := make([]any, 0, len(l)+len(r))
	out = append(out, l...)
	out = append(out, r...)
	return &array{items: out}
}

func fnSpread(v any) any {
	result := any(newSeq())
	if arr, ok := v.(*array); ok {
		for _, e := range arr.items {
			result = fnAppend(result, fnSpread(e))
		}
		return result
	}
	if isObject(v) {
		r := result.(*array)
		for _, k := range objKeys(v) {
			o := newObject()
			val, _ := objGet(v, k)
			o.set(k, val)
			r.push(o)
		}
		return r
	}
	return v
}

func fnMerge(c *call, a []any) (any, error) {
	v := arg(a, 0)
	if v == nil {
		return nil, nil
	}
	result := newObject()
	for _, o := range items(v) {
		for _, k := range objKeys(o) {
			val, _ := objGet(o, k)
			result.set(k, val)
		}
	}
	return result, nil
}

func fnReverse(c *call, a []any) (any, error) {
	v := arg(a, 0)
	if v == nil {
		return nil, nil
	}
	arr, ok := v.(*array)
	if !ok || len(arr.items) <= 1 {
		return v, nil
	}
	out := make([]any, len(arr.items))
	for i, e := range arr.items {
		out[len(out)-1-i] = e
	}
	return &array{items: out}, nil
}

func fnEach(c *call, a []any) (any, error) {
	obj, fn := arg(a, 0), arg(a, 1)
	result := newSeq()
	for _, k := range objKeys(obj) {
		val, ok := objGet(obj, k)
		if !ok {
			continue
		}
		res, err := c.callFunc(fn, hofArgs(fn, val, k, obj))
		if err != nil {
			return nil, err
		}
		if res != nil {
			result.push(res)
		}
	}
	return result, nil
}

func fnSift(c *call, a []any) (any, error) {
	obj, fn := arg(a, 0), arg(a, 1)
	result := newObject()
	for _, k := range objKeys(obj) {
		val, ok := objGet(obj, k)
		if !ok {
			continue
		}
		res, err := c.callFunc(fn, hofArgs(fn, val, k, obj))
		if err != nil {
			return nil, err
		}
		b, err := fnBoolean(res)
		if err != nil {
			return nil, err
		}
		if b == true {
			result.set(k, val)
		}
	}
	if len(result.keys) == 0 {
		return nil, nil
	}
	return result, nil
}

func fnError(c *call, a []any) (any, error) {
	msg := "$error() function evaluated"
	if m := arg(a, 0); truthy(m) {
		msg = str(m)
	}
	return nil, &Error{Code: "D3137", Message: msg}
}

func fnAssert(c *call, a []any) (any, error) {
	if !truthy(arg(a, 0)) {
		msg := "$assert() statement failed"
		if m := arg(a, 1); truthy(m) {
			msg = str(m)
		}
		return nil, &Error{Code: "D3141", Message: msg}
	}
	return nil, nil
}

func fnType(c *call, a []any) (any, error) {
	v := arg(a, 0)
	switch x := v.(type) {
	case nil:
		return nil, nil
	case *nullType:
		return "null", nil
	case float64:
		ok, err := isNumeric(x)
		if err != nil {
			return nil, err
		}
		if ok {
			return "number", nil
		}
		return "object", nil
	case string:
		return "string", nil
	case bool:
		return "boolean", nil
	case *array:
		return "array", nil
	case *lambda, *native:
		return "function", nil
	}
	return "object", nil
}

func fnSort(c *call, a []any) (any, error) {
	v, comparator := arg(a, 0), arg(a, 1)
	if v == nil {
		return nil, nil
	}
	arr, ok := v.(*array)
	if !ok || len(arr.items) <= 1 {
		return v, nil
	}
	var swap func(x, y any) (bool, error)
	if comparator == nil {
		nums, err := isArrayOfNumbers(arr)
		if err != nil {
			return nil, err
		}
		if !nums && !isArrayOfStrings(arr) {
			return nil, &Error{Code: "D3070", index: 1}
		}
		swap = func(x, y any) (bool, error) { return compareValues(x, y) == 1, nil }
	} else {
		swap = func(x, y any) (bool, error) {
			r, err := c.callFunc(comparator, []any{x, y})
			if err != nil {
				return false, err
			}
			return truthy(r), nil
		}
	}
	return sortArray(arr, swap)
}

func fnShuffle(c *call, a []any) (any, error) {
	v := arg(a, 0)
	if v == nil {
		return nil, nil
	}
	arr, ok := v.(*array)
	if !ok || len(arr.items) <= 1 {
		return v, nil
	}
	out := make([]any, len(arr.items))
	for i, e := range arr.items {
		j := rand.IntN(i + 1)
		if i != j {
			out[i] = out[j]
		}
		out[j] = e
	}
	return &array{items: out}, nil
}

func fnDistinct(c *call, a []any) (any, error) {
	v := arg(a, 0)
	if v == nil {
		return nil, nil
	}
	arr, ok := v.(*array)
	if !ok || len(arr.items) <= 1 {
		return v, nil
	}
	results := &array{items: []any{}, sequence: arr.sequence}
	for _, e := range arr.items {
		dup := false
		for _, r := range results.items {
			if deepEqual(e, r) {
				dup = true
				break
			}
		}
		if !dup {
			results.items = append(results.items, e)
		}
	}
	return results, nil
}

func fnBase64Encode(c *call, a []any) (any, error) {
	v := arg(a, 0)
	if v == nil {
		return nil, nil
	}
	// Buffer.from(str, 'binary') keeps the low byte of each code unit.
	u := utf16.Encode([]rune(str(v)))
	b := make([]byte, len(u))
	for i, cu := range u {
		b[i] = byte(cu)
	}
	return base64.StdEncoding.EncodeToString(b), nil
}

func fnBase64Decode(c *call, a []any) (any, error) {
	v := arg(a, 0)
	if v == nil {
		return nil, nil
	}
	// Buffer.from(str, 'base64') skips characters outside the alphabet
	// and stops at padding.
	var clean []byte
	for _, ch := range []byte(str(v)) {
		switch {
		case ch >= 'A' && ch <= 'Z', ch >= 'a' && ch <= 'z', ch >= '0' && ch <= '9', ch == '+', ch == '/':
			clean = append(clean, ch)
		case ch == '-':
			clean = append(clean, '+')
		case ch == '_':
			clean = append(clean, '/')
		case ch == '=':
			goto done
		}
	}
done:
	if len(clean)%4 == 1 {
		clean = clean[:len(clean)-1]
	}
	b, err := base64.RawStdEncoding.DecodeString(string(clean))
	if err != nil {
		return nil, err
	}
	r := make([]rune, len(b))
	for i, x := range b {
		r[i] = rune(x)
	}
	return string(r), nil
}

func urlFn(name string, f func(string) (string, bool)) func(c *call, a []any) (any, error) {
	return func(c *call, a []any) (any, error) {
		v := arg(a, 0)
		if v == nil {
			return nil, nil
		}
		s := str(v)
		out, ok := f(s)
		if !ok {
			e := errValue("D3140", s)
			e.functionName = name
			return nil, e
		}
		return out, nil
	}
}

const (
	uriUnreserved = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789-_.!~*'()"
	uriReserved   = ";/?:@&=+$,#"
)

func uriEncode(s, keep string) (string, bool) {
	var sb strings.Builder
	for _, r := range s {
		if r < 128 && strings.ContainsRune(keep, r) {
			sb.WriteRune(r)
			continue
		}
		if r == utf8.RuneError {
			return "", false
		}
		var buf [4]byte
		n := utf8.EncodeRune(buf[:], r)
		for _, b := range buf[:n] {
			sb.WriteByte('%')
			sb.WriteByte("0123456789ABCDEF"[b>>4])
			sb.WriteByte("0123456789ABCDEF"[b&0xF])
		}
	}
	return sb.String(), true
}

func encodeURIComponent(s string) (string, bool) { return uriEncode(s, uriUnreserved) }

func encodeURI(s string) (string, bool) { return uriEncode(s, uriUnreserved+uriReserved) }

func unhex(c byte) (byte, bool) {
	switch {
	case c >= '0' && c <= '9':
		return c - '0', true
	case c >= 'a' && c <= 'f':
		return c - 'a' + 10, true
	case c >= 'A' && c <= 'F':
		return c - 'A' + 10, true
	}
	return 0, false
}

// uriDecode is JavaScript's decodeURI(Component): escapes of characters in
// reserved stay as they are.
func uriDecode(s, reserved string) (string, bool) {
	var sb strings.Builder
	for i := 0; i < len(s); {
		if s[i] != '%' {
			sb.WriteByte(s[i])
			i++
			continue
		}
		readByte := func(at int) (byte, bool) {
			if at+2 >= len(s) || s[at] != '%' {
				return 0, false
			}
			h, ok1 := unhex(s[at+1])
			l, ok2 := unhex(s[at+2])
			if !ok1 || !ok2 {
				return 0, false
			}
			return h<<4 | l, true
		}
		b, ok := readByte(i)
		if !ok {
			return "", false
		}
		if b < 0x80 {
			if strings.IndexByte(reserved, b) >= 0 {
				sb.WriteString(s[i : i+3])
			} else {
				sb.WriteByte(b)
			}
			i += 3
			continue
		}
		n := 0
		switch {
		case b&0xE0 == 0xC0:
			n = 2
		case b&0xF0 == 0xE0:
			n = 3
		case b&0xF8 == 0xF0:
			n = 4
		default:
			return "", false
		}
		buf := []byte{b}
		for k := 1; k < n; k++ {
			nb, ok := readByte(i + 3*k)
			if !ok || nb&0xC0 != 0x80 {
				return "", false
			}
			buf = append(buf, nb)
		}
		r, size := utf8.DecodeRune(buf)
		if r == utf8.RuneError || size != n {
			return "", false
		}
		sb.Write(buf)
		i += 3 * n
	}
	return sb.String(), true
}

func decodeURIComponent(s string) (string, bool) { return uriDecode(s, "") }

func decodeURI(s string) (string, bool) { return uriDecode(s, uriReserved) }

func fnEval(c *call, a []any) (any, error) {
	ev := arg(a, 0)
	if ev == nil {
		return nil, nil
	}
	input := c.input
	if len(a) > 1 && a[1] != nil {
		input = a[1]
		if arr, ok := input.(*array); ok && !arr.sequence {
			input = &array{items: []any{arr}, sequence: true, outerWrapper: true}
		}
	}
	ast, err := parse(str(ev))
	if err != nil {
		e := err.(*Error)
		e.populateMessage()
		return nil, &Error{Code: "D3120", value: e.Message, hasValue: true}
	}
	env := c.env
	if env == nil {
		env = c.ev.root
	}
	result, err := c.ev.eval(ast, input, env)
	if err != nil {
		e, ok := err.(*Error)
		if !ok {
			return nil, err
		}
		e.populateMessage()
		return nil, &Error{Code: "D3121", value: e.Message, hasValue: true}
	}
	return result, nil
}

func fnClone(c *call, a []any) (any, error) {
	v := arg(a, 0)
	if v == nil {
		return nil, nil
	}
	s, err := fnString(v, false)
	if err != nil {
		return nil, err
	}
	return parseJSON(s.(string))
}
