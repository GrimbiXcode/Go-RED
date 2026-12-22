package jsonata

import (
	"math"
	"strconv"
	"unicode/utf16"
)

// node is a node of the syntax tree, a port of the objects the reference
// parser (parser.js) builds. One struct serves every node type; the
// fields a node uses depend on typ.
type node struct {
	id       string // symbol id while parsing
	typ      string
	value    any // operator or name (string), literal value, regex (*regexDef)
	position int

	lhs, rhs    *node
	lhsPairs    [][2]*node // object constructor (unary '{')
	rhsPairs    [][2]*node // grouping (binary '{')
	rhsTerms    []*sortTerm
	expression  *node
	expressions []*node
	arguments   []*node
	procedure   *node
	body        *node
	signature   *signature
	condition   *node
	then, els   *node
	pattern     *node
	update, del *node
	parts       []templatePart
	steps       []*node
	terms       []*sortTerm

	keepArray          bool
	keepSingletonArray bool
	consarray          bool
	tuple              bool
	thunk              bool
	focus              string
	index              string
	ancestor           *slot
	slot               *slot
	seekingParent      *[]*slot
	predicate          []*stage
	stages             []*stage
	group              *groupExpr
}

type stage struct {
	typ      string // "filter" or "index"
	expr     *node
	value    string
	position int
}

type slot struct {
	label string
	level int
	index int
}

type groupExpr struct {
	pairs    [][2]*node
	position int
}

type sortTerm struct {
	descending bool
	expr       *node
}

type templatePart struct {
	text     string
	isExpr   bool
	expr     *node
	position int
}

func (n *node) str() string {
	s, _ := n.value.(string)
	return s
}

var operators = map[string]int{
	".": 75, "[": 80, "]": 0, "{": 70, "}": 0, "(": 80, ")": 0, ",": 0, "@": 80, "#": 80, ";": 80,
	":": 80, "?": 20, "+": 50, "-": 50, "*": 60, "/": 60, "%": 60, "|": 20, "=": 40, "<": 40, ">": 40,
	"^": 40, "**": 60, "..": 20, ":=": 10, "!=": 40, "<=": 40, ">=": 40, "~>": 40, "?:": 40, "??": 40,
	"and": 30, "or": 25, "in": 40, "&": 50, "!": 0, "~": 0,
}

// lbp is the left binding power of each symbol in the reference's symbol
// table; ids that are missing are unknown operators (S0204).
var lbp = map[string]int{
	"(end)": 0, "(name)": 0, "(literal)": 0, "(regex)": 0, ":": 0, ";": 0, ",": 0, ")": 0, "]": 0, "}": 0,
	"..": 0, "(template-text)": 0, "(template-end)": 0, "(template)": 0,
	".": 75, "+": 50, "-": 50, "*": 60, "/": 60, "%": 60, "=": 40, "<": 40, ">": 40, "!=": 40, "<=": 40,
	">=": 40, "&": 50, "and": 30, "or": 25, "in": 40, "~>": 40, "??": 40, "**": 0, "(": 80, "[": 80,
	"^": 40, "{": 70, ":=": 10, "@": 80, "#": 80, "?": 20, "?:": 40, "|": 0,
}

var escapes = map[uint16]string{'"': "\"", '\\': "\\", '/': "/", 'b': "\b", 'f': "\f", 'n': "\n", 'r': "\r", 't': "\t"}

var templateDelimiters = map[string]string{"\u00AB": "\u00BB", "<<": ">>"}

type token struct {
	typ      string
	value    any
	position int
}

type template struct {
	close []uint16
	depth int
}

// lexer is the reference tokenizer, working on UTF-16 code units so that
// positions match.
type lexer struct {
	path      []uint16
	position  int
	templates []*template
}

func u16(s string) []uint16 { return utf16.Encode([]rune(s)) }

func s16(u []uint16) string { return string(utf16.Decode(u)) }

func (l *lexer) at(i int) uint16 {
	if i < 0 || i >= len(l.path) {
		return 0
	}
	return l.path[i]
}

func (l *lexer) create(typ string, value any) *token {
	return &token{typ: typ, value: value, position: l.position}
}

func isWS(c uint16) bool { return c == ' ' || c == '\t' || c == '\n' || c == '\r' || c == '\v' }

func isOperatorChar(c uint16) bool {
	if c >= 128 {
		return false
	}
	_, ok := operators[string(rune(c))]
	return ok
}

func (l *lexer) hasPrefix(i int, s string) bool {
	for j := 0; j < len(s); j++ {
		if l.at(i+j) != uint16(s[j]) || i+j >= len(l.path) {
			return false
		}
	}
	return true
}

func (l *lexer) scanRegex() *regexDef {
	start := l.position
	depth := 0
	isClosingSlash := func(pos int) bool {
		if l.at(pos) == '/' && depth == 0 {
			backslashes := 0
			for l.at(pos-(backslashes+1)) == '\\' {
				backslashes++
			}
			return backslashes%2 == 0
		}
		return false
	}
	for l.position < len(l.path) {
		c := l.at(l.position)
		if isClosingSlash(l.position) {
			pattern := s16(l.path[start:l.position])
			if pattern == "" {
				panic(newErr("S0301", l.position))
			}
			l.position++
			fstart := l.position
			for c = l.at(l.position); l.position < len(l.path) && (c == 'i' || c == 'm'); c = l.at(l.position) {
				l.position++
			}
			flags := s16(l.path[fstart:l.position])
			re, err := compileRegex(pattern, flags)
			if err != nil {
				panic(err)
			}
			return re
		}
		if (c == '(' || c == '[' || c == '{') && l.at(l.position-1) != '\\' {
			depth++
		}
		if (c == ')' || c == ']' || c == '}') && l.at(l.position-1) != '\\' {
			depth--
		}
		l.position++
	}
	panic(newErr("S0302", l.position))
}

func isHex(c uint16) bool {
	return (c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')
}

// scanEscape decodes the escape whose backslash has been scanned.
func (l *lexer) scanEscape(extra string) []uint16 {
	c := l.at(l.position)
	if l.position < len(l.path) {
		if e, ok := escapes[c]; ok {
			return u16(e)
		}
		for _, x := range extra {
			if uint16(x) == c {
				return []uint16{c}
			}
		}
	}
	if c == 'u' && l.position < len(l.path) {
		if l.position+5 <= len(l.path) {
			oct := l.path[l.position+1 : l.position+5]
			if isHex(oct[0]) && isHex(oct[1]) && isHex(oct[2]) && isHex(oct[3]) {
				n, _ := strconv.ParseUint(string(utf16.Decode(oct)), 16, 16)
				l.position += 4
				return []uint16{uint16(n)}
			}
		}
		panic(newErr("S0104", l.position))
	}
	e := newErr("S0103", l.position)
	if l.position < len(l.path) {
		e.setToken(s16([]uint16{c}))
	} else {
		e.setToken("")
	}
	panic(e)
}

const templateEscapes = "{}<>\u00AB\u00BB"

func (l *lexer) isTemplateClose(t *template) bool {
	if l.position+len(t.close) > len(l.path) {
		return false
	}
	for i, c := range t.close {
		if l.path[l.position+i] != c {
			return false
		}
	}
	return true
}

func (l *lexer) nextTemplateToken(t *template) *token {
	if l.position >= len(l.path) {
		return nil
	}
	if l.isTemplateClose(t) {
		l.position += len(t.close)
		l.templates = l.templates[:len(l.templates)-1]
		return l.create("template-end", s16(t.close))
	}
	var text []uint16
	for l.position < len(l.path) && l.at(l.position) != '{' && !l.isTemplateClose(t) {
		c := l.at(l.position)
		if c == '\\' {
			l.position++
			text = append(text, l.scanEscape(templateEscapes)...)
		} else if c == '}' {
			e := newErr("S0108", l.position+1)
			e.setToken("}")
			panic(e)
		} else {
			text = append(text, c)
		}
		l.position++
	}
	return l.create("template-text", s16(text))
}

// next returns the next token, or nil at the end. With infix set, a '/'
// is division rather than the start of a regex and '<<' is not a
// template.
func (l *lexer) next(infix bool) *token {
	var tmpl *template
	if len(l.templates) > 0 {
		tmpl = l.templates[len(l.templates)-1]
	}
	if tmpl != nil && tmpl.depth == 0 && l.at(l.position) != '{' {
		return l.nextTemplateToken(tmpl)
	}
	if tmpl != nil && tmpl.depth == 0 && l.position >= len(l.path) {
		return l.nextTemplateToken(tmpl)
	}
	if l.position >= len(l.path) {
		return nil
	}
	c := l.at(l.position)
	for l.position < len(l.path) && isWS(c) {
		l.position++
		c = l.at(l.position)
	}
	if c == '/' && l.at(l.position+1) == '*' {
		commentStart := l.position
		l.position += 2
		c = l.at(l.position)
		for !(c == '*' && l.at(l.position+1) == '/') {
			l.position++
			c = l.at(l.position)
			if l.position >= len(l.path) {
				panic(newErr("S0106", commentStart))
			}
		}
		l.position += 2
		return l.next(infix)
	}
	if !infix && c == '/' && l.position < len(l.path) {
		l.position++
		return l.create("regex", l.scanRegex())
	}
	var open string
	if c == '<' {
		if !infix && l.hasPrefix(l.position, "<<") {
			open = "<<"
		}
	} else if c == 0xAB && l.position < len(l.path) {
		open = "\u00AB"
	}
	if open != "" {
		l.position += len(u16(open))
		l.templates = append(l.templates, &template{close: u16(templateDelimiters[open])})
		return l.create("template", open)
	}
	if l.position >= len(l.path) {
		// whitespace at the end of the input
		return nil
	}
	n := l.at(l.position + 1)
	two := func(op string) *token {
		l.position += 2
		return l.create("operator", op)
	}
	switch {
	case c == '.' && n == '.':
		return two("..")
	case c == ':' && n == '=':
		return two(":=")
	case c == '!' && n == '=':
		return two("!=")
	case c == '>' && n == '=':
		return two(">=")
	case c == '<' && n == '=':
		return two("<=")
	case c == '*' && n == '*':
		return two("**")
	case c == '~' && n == '>':
		return two("~>")
	case c == '?' && n == ':':
		return two("?:")
	case c == '?' && n == '?':
		return two("??")
	}
	if isOperatorChar(c) {
		l.position++
		if tmpl != nil {
			if c == '{' {
				tmpl.depth++
			} else if c == '}' {
				tmpl.depth--
			}
		}
		return l.create("operator", string(rune(c)))
	}
	if c == '"' || c == '\'' {
		quote := c
		l.position++
		var q []uint16
		for l.position < len(l.path) {
			c = l.at(l.position)
			if c == '\\' {
				l.position++
				q = append(q, l.scanEscape("")...)
			} else if c == quote {
				l.position++
				return l.create("string", s16(q))
			} else {
				q = append(q, c)
			}
			l.position++
		}
		panic(newErr("S0101", l.position))
	}
	if m := l.matchNumber(); m > 0 {
		lit := s16(l.path[l.position : l.position+m])
		f, err := strconv.ParseFloat(lit, 64)
		if err == nil && !math.IsInf(f, 0) && !math.IsNaN(f) {
			l.position += m
			return l.create("number", f)
		}
		e := newErr("S0102", l.position)
		e.setToken(lit)
		panic(e)
	}
	if c == '`' {
		l.position++
		for end := l.position; end < len(l.path); end++ {
			if l.path[end] == '`' {
				name := s16(l.path[l.position:end])
				l.position = end + 1
				return l.create("name", name)
			}
		}
		l.position = len(l.path)
		panic(newErr("S0105", l.position))
	}
	i := l.position
	for {
		ch := l.at(i)
		if i == len(l.path) || isWS(ch) || isOperatorChar(ch) {
			if l.at(l.position) == '$' && l.position < len(l.path) {
				name := s16(l.path[l.position+1 : i])
				l.position = i
				return l.create("variable", name)
			}
			name := s16(l.path[l.position:i])
			l.position = i
			switch name {
			case "or", "in", "and":
				return l.create("operator", name)
			case "true":
				return l.create("value", true)
			case "false":
				return l.create("value", false)
			case "null":
				return l.create("value", jnull)
			}
			if l.position == len(l.path) && name == "" {
				return nil
			}
			return l.create("name", name)
		}
		i++
	}
}

// matchNumber matches /^-?(0|([1-9][0-9]*))(\.[0-9]+)?([Ee][-+]?[0-9]+)?/
// at the current position and returns its length.
func (l *lexer) matchNumber() int {
	p := l.position
	isDigit := func(i int) bool { return i < len(l.path) && l.path[i] >= '0' && l.path[i] <= '9' }
	if l.at(p) == '-' && p < len(l.path) {
		p++
	}
	if !isDigit(p) {
		return 0
	}
	if l.path[p] == '0' {
		p++
	} else {
		for isDigit(p) {
			p++
		}
	}
	if l.at(p) == '.' && p < len(l.path) && isDigit(p+1) {
		p++
		for isDigit(p) {
			p++
		}
	}
	if (l.at(p) == 'e' || l.at(p) == 'E') && p < len(l.path) {
		q := p + 1
		if (l.at(q) == '+' || l.at(q) == '-') && q < len(l.path) {
			q++
		}
		if isDigit(q) {
			for isDigit(q) {
				q++
			}
			p = q
		}
	}
	return p - l.position
}

// parser is the reference's Pratt parser.
type parser struct {
	source   []uint16
	lex      *lexer
	node     *node
	ancLbl   int
	ancIdx   int
	ancestry []*node
}

// parse parses source into a processed syntax tree.
func parse(source string) (ast *node, err error) {
	defer func() {
		if r := recover(); r != nil {
			e, ok := r.(*Error)
			if !ok {
				panic(r)
			}
			e.populateMessage()
			ast, err = nil, e
		}
	}()
	src := u16(source)
	p := &parser{source: src, lex: &lexer{path: src}}
	p.advance("", false)
	expr := p.expression(0)
	if p.node.id != "(end)" {
		e := newErr("S0201", p.node.position)
		e.setToken(tokenString(p.node.value))
		panic(e)
	}
	expr = p.processAST(expr)
	if expr.typ == "parent" || expr.seekingParent != nil {
		e := newErr("S0217", expr.position)
		e.setToken(expr.typ)
		panic(e)
	}
	return expr, nil
}

// tokenString renders a token value for an error's token field.
func tokenString(v any) string {
	switch x := v.(type) {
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
	case *regexDef:
		return x.source
	}
	return ""
}

func (p *parser) advance(id string, infix bool) *node {
	if id != "" && p.node.id != id {
		code := "S0202"
		if p.node.id == "(end)" {
			code = "S0203"
		}
		e := newErr(code, p.node.position)
		e.setToken(tokenString(p.node.value))
		e.value, e.hasValue = id, true
		panic(e)
	}
	t := p.lex.next(infix)
	if t == nil {
		p.node = &node{id: "(end)", value: "(end)", position: len(p.source)}
		return p.node
	}
	var sid string
	switch t.typ {
	case "name", "variable":
		sid = "(name)"
	case "operator":
		sid = t.value.(string)
		if _, ok := lbp[sid]; !ok {
			e := newErr("S0204", t.position)
			e.setToken(sid)
			panic(e)
		}
	case "string", "number", "value":
		sid = "(literal)"
	case "regex":
		sid = "(regex)"
	case "template", "template-text", "template-end":
		sid = "(" + t.typ + ")"
	default:
		e := newErr("S0205", t.position)
		e.setToken(tokenString(t.value))
		panic(e)
	}
	p.node = &node{id: sid, value: t.value, typ: t.typ, position: t.position}
	return p.node
}

var startsOperand = map[string]bool{"-": true, "(": true, "[": true, "{": true, "|": true}

func (p *parser) expression(rbp int) *node {
	t := p.node
	p.advance("", !(t.typ == "operator" && startsOperand[t.str()]))
	left := p.nud(t)
	for rbp < lbp[p.node.id] {
		t = p.node
		p.advance("", false)
		left = p.led(t, left)
	}
	return left
}

func (p *parser) nud(t *node) *node {
	switch t.id {
	case "(end)", "(name)", "(literal)", "(regex)", "and", "or", "in":
		return t
	case "-":
		t.expression = p.expression(70)
		t.typ = "unary"
		return t
	case "(template)":
		t.typ = "template"
		for {
			switch p.node.id {
			case "(template-text)":
				t.parts = append(t.parts, templatePart{text: p.node.str()})
				p.advance("", false)
			case "{":
				pos := p.node.position
				p.advance("", false)
				if p.node.id != "}" {
					t.parts = append(t.parts, templatePart{isExpr: true, expr: p.expression(0), position: pos})
				}
				p.advance("}", false)
			case "(template-end)":
				p.advance("", true)
				return t
			case "(end)":
				e := newErr("S0107", p.node.position)
				e.value, e.hasValue = templateDelimiters[t.str()], true
				panic(e)
			default:
				return t
			}
		}
	case "*":
		t.typ = "wildcard"
		return t
	case "**":
		t.typ = "descendant"
		return t
	case "%":
		t.typ = "parent"
		return t
	case "(":
		var exprs []*node
		for p.node.id != ")" {
			exprs = append(exprs, p.expression(0))
			if p.node.id != ";" {
				break
			}
			p.advance(";", false)
		}
		p.advance(")", true)
		t.typ = "block"
		t.expressions = exprs
		return t
	case "[":
		var a []*node
		if p.node.id != "]" {
			for {
				item := p.expression(0)
				if p.node.id == ".." {
					rng := &node{typ: "binary", value: "..", position: p.node.position, lhs: item}
					p.advance("..", false)
					rng.rhs = p.expression(0)
					item = rng
				}
				a = append(a, item)
				if p.node.id != "," {
					break
				}
				p.advance(",", false)
			}
		}
		p.advance("]", true)
		t.expressions = a
		t.typ = "unary"
		return t
	case "{":
		return p.objectParser(t, nil)
	case "|":
		t.typ = "transform"
		t.pattern = p.expression(0)
		p.advance("|", false)
		t.update = p.expression(0)
		if p.node.id == "," {
			p.advance(",", false)
			t.del = p.expression(0)
		}
		p.advance("|", false)
		return t
	}
	e := newErr("S0211", t.position)
	e.setToken(tokenString(t.value))
	panic(e)
}

func (p *parser) objectParser(t *node, left *node) *node {
	var a [][2]*node
	if p.node.id != "}" {
		for {
			n := p.expression(0)
			p.advance(":", false)
			v := p.expression(0)
			a = append(a, [2]*node{n, v})
			if p.node.id != "," {
				break
			}
			p.advance(",", false)
		}
	}
	p.advance("}", true)
	if left == nil {
		t.lhsPairs = a
		t.typ = "unary"
	} else {
		t.lhs = left
		t.rhsPairs = a
		t.typ = "binary"
	}
	return t
}

func (p *parser) led(t *node, left *node) *node {
	switch t.id {
	case ".", "+", "-", "*", "/", "%", "=", "<", ">", "!=", "<=", ">=", "&", "and", "or", "in", "~>":
		t.lhs = left
		t.rhs = p.expression(operators[t.id])
		t.typ = "binary"
		return t
	case "??":
		t.typ = "condition"
		t.condition = &node{typ: "function", value: "(", procedure: &node{typ: "variable", value: "exists"},
			arguments: []*node{cloneNode(left)}}
		t.then = left
		t.els = p.expression(0)
		return t
	case "(":
		t.procedure = left
		t.typ = "function"
		if p.node.id != ")" {
			for {
				if p.node.typ == "operator" && p.node.id == "?" {
					t.typ = "partial"
					t.arguments = append(t.arguments, p.node)
					p.advance("?", false)
				} else {
					t.arguments = append(t.arguments, p.expression(0))
				}
				if p.node.id != "," {
					break
				}
				p.advance(",", false)
			}
		}
		p.advance(")", true)
		if left.typ == "name" && (left.str() == "function" || left.str() == "\u03BB") {
			for i, arg := range t.arguments {
				if arg.typ != "variable" {
					e := newErr("S0208", arg.position)
					e.setToken(tokenString(arg.value))
					e.value, e.hasValue = float64(i+1), true
					panic(e)
				}
			}
			t.typ = "lambda"
			if p.node.id == "<" {
				sigPos := p.node.position
				depth := 1
				sig := "<"
				for depth > 0 && p.node.id != "{" && p.node.id != "(end)" {
					tok := p.advance("", false)
					if tok.id == ">" {
						depth--
					} else if tok.id == "<" {
						depth++
					}
					sig += tokenString(tok.value)
				}
				p.advance(">", false)
				s, err := parseSignature(sig)
				if err != nil {
					e := err.(*Error)
					e.setPos(sigPos + e.Position)
					panic(e)
				}
				t.signature = s
			}
			p.advance("{", false)
			t.body = p.expression(0)
			p.advance("}", false)
		}
		return t
	case "[":
		if p.node.id == "]" {
			step := left
			for step != nil && step.typ == "binary" && step.str() == "[" {
				step = step.lhs
			}
			step.keepArray = true
			p.advance("]", false)
			return left
		}
		t.lhs = left
		t.rhs = p.expression(operators["]"])
		t.typ = "binary"
		p.advance("]", true)
		return t
	case "^":
		p.advance("(", false)
		var terms []*sortTerm
		for {
			term := &sortTerm{}
			if p.node.id == "<" {
				p.advance("<", false)
			} else if p.node.id == ">" {
				term.descending = true
				p.advance(">", false)
			}
			term.expr = p.expression(0)
			terms = append(terms, term)
			if p.node.id != "," {
				break
			}
			p.advance(",", false)
		}
		p.advance(")", false)
		t.lhs = left
		t.rhsTerms = terms
		t.typ = "binary"
		return t
	case "{":
		return p.objectParser(t, left)
	case ":=":
		if left.typ != "variable" {
			e := newErr("S0212", left.position)
			e.setToken(tokenString(left.value))
			panic(e)
		}
		t.lhs = left
		t.rhs = p.expression(operators[":="] - 1)
		t.typ = "binary"
		return t
	case "@", "#":
		t.lhs = left
		t.rhs = p.expression(operators[t.id])
		if t.rhs.typ != "variable" {
			e := newErr("S0214", t.rhs.position)
			e.setToken(t.id)
			panic(e)
		}
		t.typ = "binary"
		return t
	case "?":
		t.typ = "condition"
		t.condition = left
		t.then = p.expression(0)
		if p.node.id == ":" {
			p.advance(":", false)
			t.els = p.expression(0)
		}
		return t
	case "?:":
		t.typ = "condition"
		t.condition = cloneNode(left)
		t.then = left
		t.els = p.expression(0)
		return t
	}
	e := newErr("S0201", t.position)
	e.setToken(tokenString(t.value))
	panic(e)
}

// cloneNode deep-copies a parse tree, as the reference does with
// JSON.parse(JSON.stringify(left)); like that copy, it drops the symbol id.
func cloneNode(n *node) *node {
	if n == nil {
		return nil
	}
	c := *n
	c.id = ""
	c.lhs = cloneNode(n.lhs)
	c.rhs = cloneNode(n.rhs)
	c.expression = cloneNode(n.expression)
	c.procedure = cloneNode(n.procedure)
	c.body = cloneNode(n.body)
	c.condition = cloneNode(n.condition)
	c.then = cloneNode(n.then)
	c.els = cloneNode(n.els)
	c.pattern = cloneNode(n.pattern)
	c.update = cloneNode(n.update)
	c.del = cloneNode(n.del)
	c.expressions = cloneNodes(n.expressions)
	c.arguments = cloneNodes(n.arguments)
	c.lhsPairs = clonePairs(n.lhsPairs)
	c.rhsPairs = clonePairs(n.rhsPairs)
	if n.rhsTerms != nil {
		c.rhsTerms = make([]*sortTerm, len(n.rhsTerms))
		for i, t := range n.rhsTerms {
			c.rhsTerms[i] = &sortTerm{descending: t.descending, expr: cloneNode(t.expr)}
		}
	}
	if n.parts != nil {
		c.parts = make([]templatePart, len(n.parts))
		for i, pt := range n.parts {
			pt.expr = cloneNode(pt.expr)
			c.parts[i] = pt
		}
	}
	return &c
}

func cloneNodes(ns []*node) []*node {
	if ns == nil {
		return nil
	}
	out := make([]*node, len(ns))
	for i, n := range ns {
		out[i] = cloneNode(n)
	}
	return out
}

func clonePairs(ps [][2]*node) [][2]*node {
	if ps == nil {
		return nil
	}
	out := make([][2]*node, len(ps))
	for i, pr := range ps {
		out[i] = [2]*node{cloneNode(pr[0]), cloneNode(pr[1])}
	}
	return out
}

// tailCallOptimize replaces a function call in tail position with a thunk
// that the trampoline in apply evaluates.
func tailCallOptimize(expr *node) *node {
	switch {
	case expr.predicate != nil || expr.group != nil || expr.keepArray:
		return expr
	case expr.typ == "function":
		return &node{typ: "lambda", thunk: true, position: expr.position, body: expr}
	case expr.typ == "condition":
		expr.then = tailCallOptimize(expr.then)
		if expr.els != nil {
			expr.els = tailCallOptimize(expr.els)
		}
		return expr
	case expr.typ == "block":
		if n := len(expr.expressions); n > 0 {
			expr.expressions[n-1] = tailCallOptimize(expr.expressions[n-1])
		}
		return expr
	}
	return expr
}

func (p *parser) seekParent(n *node, s *slot) *slot {
	switch n.typ {
	case "name", "wildcard":
		s.level--
		if s.level == 0 {
			if n.ancestor == nil {
				n.ancestor = s
			} else {
				p.ancestry[s.index].slot.label = n.ancestor.label
				n.ancestor = s
			}
			n.tuple = true
		}
	case "parent":
		s.level++
	case "block":
		if len(n.expressions) > 0 {
			n.tuple = true
			s = p.seekParent(n.expressions[len(n.expressions)-1], s)
		}
	case "path":
		n.tuple = true
		index := len(n.steps) - 1
		s = p.seekParent(n.steps[index], s)
		index--
		for s.level > 0 && index >= 0 {
			s = p.seekParent(n.steps[index], s)
			index--
		}
	default:
		e := newErr("S0217", n.position)
		e.setToken(n.typ)
		panic(e)
	}
	return s
}

func pushAncestry(result, value *node) {
	if value.seekingParent != nil || value.typ == "parent" {
		slots := value.seekingParent
		if slots == nil {
			slots = &[]*slot{}
		}
		if value.typ == "parent" {
			*slots = append(*slots, value.slot)
		}
		if result.seekingParent == nil {
			result.seekingParent = slots
		} else {
			*result.seekingParent = append(*result.seekingParent, *slots...)
		}
	}
}

func blockExpression(block, part *node) *node {
	pushAncestry(block, part)
	if part.consarray || (part.typ == "path" && part.steps[0].consarray) {
		block.consarray = true
	}
	return part
}

func (p *parser) resolveAncestry(path *node) {
	index := len(path.steps) - 1
	last := path.steps[index]
	slots := last.seekingParent
	if slots == nil {
		slots = &[]*slot{}
	}
	if last.typ == "parent" {
		*slots = append(*slots, last.slot)
	}
	for is := 0; is < len(*slots); is++ {
		s := (*slots)[is]
		index = len(path.steps) - 2
		for s.level > 0 {
			if index < 0 {
				if path.seekingParent == nil {
					path.seekingParent = &[]*slot{s}
				} else {
					*path.seekingParent = append(*path.seekingParent, s)
				}
				break
			}
			step := path.steps[index]
			index--
			for index >= 0 && step.focus != "" && path.steps[index].focus != "" {
				step = path.steps[index]
				index--
			}
			s = p.seekParent(step, s)
		}
	}
}

func (p *parser) processAST(expr *node) *node {
	var result *node
	switch expr.typ {
	case "binary":
		switch expr.str() {
		case ".":
			lstep := p.processAST(expr.lhs)
			if lstep.typ == "path" && lstep.group != nil {
				block := &node{typ: "block", position: expr.lhs.position}
				block.expressions = []*node{blockExpression(block, lstep)}
				result = &node{typ: "path", steps: []*node{block}}
				pushAncestry(result, block)
			} else if lstep.typ == "path" {
				result = lstep
			} else {
				result = &node{typ: "path", steps: []*node{lstep}}
			}
			if lstep.typ == "parent" {
				result.seekingParent = &[]*slot{lstep.slot}
			}
			rest := p.processAST(expr.rhs)
			if rest.typ == "path" {
				result.steps = append(result.steps, rest.steps...)
			} else {
				if rest.predicate != nil {
					rest.stages = rest.predicate
					rest.predicate = nil
				}
				result.steps = append(result.steps, rest)
			}
			for _, step := range result.steps {
				if step.typ == "number" || step.typ == "value" {
					e := newErr("S0213", step.position)
					e.value, e.hasValue = step.value, true
					panic(e)
				}
			}
			for _, step := range result.steps {
				if step.typ == "string" {
					step.typ = "name"
				}
			}
			for _, step := range result.steps {
				if step.keepArray {
					result.keepSingletonArray = true
					break
				}
			}
			first := result.steps[0]
			if first.typ == "unary" && first.str() == "[" {
				first.consarray = true
			}
			last := result.steps[len(result.steps)-1]
			if last.typ == "unary" && last.str() == "[" {
				last.consarray = true
			}
			p.resolveAncestry(result)
		case "[":
			result = p.processAST(expr.lhs)
			step := result
			usesStages := false
			if result.typ == "path" {
				step = result.steps[len(result.steps)-1]
				usesStages = true
			}
			if step.group != nil {
				panic(newErr("S0209", expr.position))
			}
			predicate := p.processAST(expr.rhs)
			if predicate.seekingParent != nil {
				for _, s := range *predicate.seekingParent {
					if s.level == 1 {
						p.seekParent(step, s)
					} else {
						s.level--
					}
				}
				pushAncestry(step, predicate)
			}
			st := &stage{typ: "filter", expr: predicate, position: expr.position}
			if usesStages {
				step.stages = append(step.stages, st)
			} else {
				step.predicate = append(step.predicate, st)
			}
		case "{":
			result = p.processAST(expr.lhs)
			if result.group != nil {
				panic(newErr("S0210", expr.position))
			}
			g := &groupExpr{position: expr.position}
			for _, pr := range expr.rhsPairs {
				g.pairs = append(g.pairs, [2]*node{p.processAST(pr[0]), p.processAST(pr[1])})
			}
			result.group = g
		case "^":
			result = p.processAST(expr.lhs)
			if result.typ != "path" {
				result = &node{typ: "path", steps: []*node{result}}
			}
			sortStep := &node{typ: "sort", position: expr.position}
			for _, t := range expr.rhsTerms {
				e := p.processAST(t.expr)
				pushAncestry(sortStep, e)
				sortStep.terms = append(sortStep.terms, &sortTerm{descending: t.descending, expr: e})
			}
			result.steps = append(result.steps, sortStep)
			p.resolveAncestry(result)
		case ":=":
			result = &node{typ: "bind", value: expr.value, position: expr.position}
			result.lhs = p.processAST(expr.lhs)
			result.rhs = p.processAST(expr.rhs)
			pushAncestry(result, result.rhs)
		case "@":
			result = p.processAST(expr.lhs)
			step := result
			if result.typ == "path" {
				step = result.steps[len(result.steps)-1]
			}
			if step.stages != nil || step.predicate != nil {
				panic(newErr("S0215", expr.position))
			}
			if step.typ == "sort" {
				panic(newErr("S0216", expr.position))
			}
			if expr.keepArray {
				step.keepArray = true
			}
			step.focus = expr.rhs.str()
			step.tuple = true
		case "#":
			result = p.processAST(expr.lhs)
			step := result
			if result.typ == "path" {
				step = result.steps[len(result.steps)-1]
			} else {
				result = &node{typ: "path", steps: []*node{result}}
				if step.predicate != nil {
					step.stages = step.predicate
					step.predicate = nil
				}
			}
			if step.stages == nil {
				step.index = expr.rhs.str()
			} else {
				step.stages = append(step.stages, &stage{typ: "index", value: expr.rhs.str(), position: expr.position})
			}
			step.tuple = true
		case "~>":
			result = &node{typ: "apply", value: expr.value, position: expr.position}
			result.lhs = p.processAST(expr.lhs)
			result.rhs = p.processAST(expr.rhs)
			result.keepArray = result.lhs.keepArray || result.rhs.keepArray
		default:
			result = &node{typ: expr.typ, value: expr.value, position: expr.position}
			result.lhs = p.processAST(expr.lhs)
			result.rhs = p.processAST(expr.rhs)
			pushAncestry(result, result.lhs)
			pushAncestry(result, result.rhs)
		}
	case "unary":
		result = &node{typ: expr.typ, value: expr.value, position: expr.position}
		switch expr.str() {
		case "[":
			result.expressions = []*node{}
			for _, item := range expr.expressions {
				v := p.processAST(item)
				pushAncestry(result, v)
				result.expressions = append(result.expressions, v)
			}
		case "{":
			result.lhsPairs = [][2]*node{}
			for _, pr := range expr.lhsPairs {
				k := p.processAST(pr[0])
				pushAncestry(result, k)
				v := p.processAST(pr[1])
				pushAncestry(result, v)
				result.lhsPairs = append(result.lhsPairs, [2]*node{k, v})
			}
		default:
			result.expression = p.processAST(expr.expression)
			if expr.str() == "-" && result.expression.typ == "number" {
				result = result.expression
				result.value = -result.value.(float64)
			} else {
				pushAncestry(result, result.expression)
			}
		}
	case "function", "partial":
		result = &node{typ: expr.typ, value: expr.value, position: expr.position}
		for _, arg := range expr.arguments {
			a := p.processAST(arg)
			pushAncestry(result, a)
			result.arguments = append(result.arguments, a)
		}
		result.procedure = p.processAST(expr.procedure)
	case "lambda":
		result = &node{typ: expr.typ, arguments: expr.arguments, signature: expr.signature, position: expr.position}
		body := p.processAST(expr.body)
		result.body = tailCallOptimize(body)
	case "template":
		result = &node{typ: expr.typ, value: expr.value, position: expr.position}
		for _, part := range expr.parts {
			if !part.isExpr {
				result.parts = append(result.parts, part)
				continue
			}
			a := p.processAST(part.expr)
			pushAncestry(result, a)
			result.parts = append(result.parts, templatePart{isExpr: true, expr: a, position: part.position})
		}
	case "condition":
		result = &node{typ: expr.typ, position: expr.position}
		result.condition = p.processAST(expr.condition)
		pushAncestry(result, result.condition)
		result.then = p.processAST(expr.then)
		pushAncestry(result, result.then)
		if expr.els != nil {
			result.els = p.processAST(expr.els)
			pushAncestry(result, result.els)
		}
	case "transform":
		result = &node{typ: expr.typ, position: expr.position}
		result.pattern = p.processAST(expr.pattern)
		result.update = p.processAST(expr.update)
		if expr.del != nil {
			result.del = p.processAST(expr.del)
		}
	case "block":
		result = &node{typ: expr.typ, position: expr.position}
		for _, item := range expr.expressions {
			result.expressions = append(result.expressions, blockExpression(result, p.processAST(item)))
		}
	case "name":
		result = &node{typ: "path", steps: []*node{expr}}
		if expr.keepArray {
			result.keepSingletonArray = true
		}
	case "parent":
		result = &node{typ: "parent", slot: &slot{label: "!" + strconv.Itoa(p.ancLbl), level: 1, index: p.ancIdx}}
		p.ancLbl++
		p.ancIdx++
		p.ancestry = append(p.ancestry, result)
	case "string", "number", "value", "wildcard", "descendant", "variable", "regex":
		result = expr
	case "operator":
		v := expr.str()
		if v == "and" || v == "or" || v == "in" {
			expr.typ = "name"
			result = p.processAST(expr)
		} else if v == "?" {
			result = expr
		} else {
			e := newErr("S0201", expr.position)
			e.setToken(v)
			panic(e)
		}
	default:
		code := "S0206"
		if expr.id == "(end)" {
			code = "S0207"
		}
		e := newErr(code, expr.position)
		e.setToken(tokenString(expr.value))
		panic(e)
	}
	if expr.keepArray {
		result.keepArray = true
	}
	return result
}
