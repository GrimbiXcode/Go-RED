package jsonata

import (
	"time"
	"unicode/utf16"
	"unicode/utf8"

	"github.com/dlclark/regexp2/v2"
)

// regexDef is a compiled regular expression literal. JSONata regexes are
// JavaScript regexes; regexp2 in ECMAScript mode follows their syntax and
// semantics (lookarounds, back references) far more closely than RE2.
type regexDef struct {
	source string
	flags  string
	re     *regexp2.Regexp
}

// regexTimeout ends a match that keeps backtracking, with an error. A
// cancelled context is only noticed between two matches.
const regexTimeout = 5 * time.Second

func compileRegex(pattern, flags string) (*regexDef, error) {
	opts := regexp2.ECMAScript
	for _, f := range flags {
		switch f {
		case 'i':
			opts |= regexp2.IgnoreCase
		case 'm':
			opts |= regexp2.Multiline
		}
	}
	re, err := regexp2.Compile(pattern, opts, regexp2.OptionMaintainCaptureOrder())
	if err != nil {
		return nil, &Error{Code: "S0302", Message: "Invalid regular expression: /" + pattern + "/: " + err.Error()}
	}
	re.MatchTimeout = regexTimeout
	return &regexDef{source: pattern, flags: flags + "g", re: re}, nil
}

// regexMatch is one match, with offsets in UTF-16 code units.
type regexMatch struct {
	match      string
	start, end int
	groups     []any
}

// exec finds the first match at or after the UTF-16 offset from.
func (d *regexDef) exec(str string, from int) (*regexMatch, error) {
	runes := []rune(str)
	astral := hasAstral(runes)
	start := from
	if astral {
		start = u16ToRuneIndex(runes, from)
	}
	if start > len(runes) {
		return nil, nil
	}
	m, err := d.re.FindRunesMatchStartingAt(runes, start)
	if err != nil || m == nil {
		return nil, err
	}
	conv := func(i int) int {
		if !astral {
			return i
		}
		return runeToU16Index(runes, i)
	}
	out := &regexMatch{match: m.String(), start: conv(m.RuneIndex), end: conv(m.RuneIndex + m.RuneLength)}
	groups := m.Groups()
	out.groups = make([]any, 0, len(groups)-1)
	for _, g := range groups[1:] {
		if len(g.Captures) == 0 {
			out.groups = append(out.groups, nil)
		} else {
			out.groups = append(out.groups, g.String())
		}
	}
	return out, nil
}

func hasAstral(runes []rune) bool {
	for _, r := range runes {
		if r >= 0x10000 {
			return true
		}
	}
	return false
}

func runeToU16Index(runes []rune, i int) int {
	n := 0
	for _, r := range runes[:i] {
		if r >= 0x10000 {
			n += 2
		} else {
			n++
		}
	}
	return n
}

func u16ToRuneIndex(runes []rune, u int) int {
	n := 0
	for i, r := range runes {
		if n >= u {
			return i
		}
		if r >= 0x10000 {
			n += 2
		} else {
			n++
		}
	}
	return len(runes)
}

// len16 is a string's length in UTF-16 code units (JavaScript's length).
func len16(s string) int {
	n := 0
	for i := 0; i < len(s); {
		c := s[i]
		if c < utf8.RuneSelf {
			n++
			i++
			continue
		}
		r, size := utf8.DecodeRuneInString(s[i:])
		if r >= 0x10000 {
			n += 2
		} else {
			n++
		}
		i += size
	}
	return n
}

func isASCII(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] >= utf8.RuneSelf {
			return false
		}
	}
	return true
}

// substr16 is JavaScript's String#substring with UTF-16 offsets.
func substr16(s string, from, to int) string {
	n := len16(s)
	clamp := func(i int) int {
		if i < 0 {
			return 0
		}
		if i > n {
			return n
		}
		return i
	}
	from, to = clamp(from), clamp(to)
	if from > to {
		from, to = to, from
	}
	if isASCII(s) {
		return s[from:to]
	}
	u := utf16.Encode([]rune(s))
	return string(utf16.Decode(u[from:to]))
}

func (ev *evaluator) evaluateRegex(expr *node) any {
	def := expr.value.(*regexDef)
	var closure func(str string, from int) (any, error)
	closure = func(str string, from int) (any, error) {
		m, err := def.exec(str, from)
		if err != nil {
			return nil, &Error{Code: "D1004", Message: err.Error()}
		}
		if m == nil {
			return nil, nil
		}
		res := newObject()
		res.set("match", m.match)
		res.set("start", float64(m.start))
		res.set("end", float64(m.end))
		res.set("groups", &array{items: m.groups})
		lastIndex := m.end
		res.set("next", &native{raw: true, name: "next", fn: func(c *call, args []any) (any, error) {
			if lastIndex >= len16(str) {
				return nil, nil
			}
			next, err := closure(str, lastIndex)
			if err != nil {
				return nil, err
			}
			if no, ok := next.(*object); ok {
				if mm, _ := no.get("match"); mm == "" {
					e := newErr("D1004", expr.position)
					e.value, e.hasValue = def.source, true
					return nil, e
				}
			}
			return next, nil
		}})
		return res, nil
	}
	return &native{
		raw:    true,
		name:   "regex",
		arity:  2,
		params: []string{"str", "fromIndex"},
		fn: func(c *call, args []any) (any, error) {
			var str string
			if len(args) > 0 {
				if s, ok := args[0].(string); ok {
					str = s
				} else {
					str = jsToString(args[0])
				}
			} else {
				str = "undefined"
			}
			from := 0
			if len(args) > 1 {
				if f, ok := args[1].(float64); ok && f > 0 {
					from = int(f)
				}
			}
			return closure(str, from)
		},
	}
}

// jsToString is String(v).
func jsToString(v any) string {
	switch x := v.(type) {
	case nil:
		return "undefined"
	case string:
		return x
	case float64:
		return numberToString(x)
	case bool:
		if x {
			return "true"
		}
		return "false"
	case *nullType:
		return "null"
	case *array:
		var parts []byte
		for i, e := range x.items {
			if i > 0 {
				parts = append(parts, ',')
			}
			if e != nil && e != any(jnull) {
				parts = append(parts, jsToString(e)...)
			}
		}
		return string(parts)
	case *lambda, *native:
		return "function"
	}
	return "[object Object]"
}
