package jsonata

import (
	"math"
	"strings"
)

// signature is a parsed function signature such as <s-nn?:s>, a port of
// the reference's signature.js: parameters are matched against the types
// of the supplied arguments with a small run-length matcher instead of a
// regular expression.
type signature struct {
	definition string
	params     []sigParam
	atoms      []sigAtom
}

type sigParam struct {
	regex       string
	typ         string
	array       bool
	context     bool
	contextMask int
	subtype     string
	hasSubtype  bool
}

type sigAtom struct {
	mask int
	min  int
	max  int // -1 for unbounded
	lazy bool
}

var arraySignatureMapping = map[string]string{
	"a": "arrays", "b": "booleans", "f": "functions", "n": "numbers", "o": "objects", "s": "strings",
}

// parseSignature parses a signature; errors carry the offset in the
// signature in Position (the parser adds the signature's position).
func parseSignature(sig string) (*signature, error) {
	position := 1
	var params []sigParam
	param := sigParam{}
	prev := -1 // index of the previous param in params, -1 for none
	var pending *sigParam = &param
	next := func() {
		params = append(params, *pending)
		prev = len(params) - 1
		param = sigParam{}
		pending = &param
	}
	prevParam := func() *sigParam {
		if prev < 0 {
			return &sigParam{}
		}
		return &params[prev]
	}
	findClosing := func(start int, open, close byte) int {
		depth := 1
		pos := start
		for pos < len(sig) {
			pos++
			if pos >= len(sig) {
				break
			}
			c := sig[pos]
			if c == close {
				depth--
				if depth == 0 {
					break
				}
			} else if c == open {
				depth++
			}
		}
		return pos
	}
	for position < len(sig) {
		symbol := sig[position]
		if symbol == ':' {
			break
		}
		switch symbol {
		case 's', 'n', 'b', 'l', 'o':
			param.regex = "[" + string(symbol) + "m]"
			param.typ = string(symbol)
			next()
		case 'a':
			param.regex = "[asnblfom]"
			param.typ = "a"
			param.array = true
			next()
		case 'f':
			param.regex = "f"
			param.typ = "f"
			next()
		case 'j':
			param.regex = "[asnblom]"
			param.typ = "j"
			next()
		case 'x':
			param.regex = "[asnblfom]"
			param.typ = "x"
			next()
		case '-':
			p := prevParam()
			p.context = true
			p.contextMask = regexMask(p.regex)
			p.regex += "?"
		case '?', '+':
			p := prevParam()
			p.regex += string(symbol)
		case '(':
			end := findClosing(position, '(', ')')
			if end > len(sig) {
				end = len(sig)
			}
			choice := sig[position+1 : end]
			if strings.Contains(choice, "<") {
				return nil, &Error{Code: "S0402", value: choice, hasValue: true, Position: position}
			}
			param.regex = "[" + choice + "m]"
			param.typ = "(" + choice + ")"
			position = end
			next()
		case '<':
			p := prevParam()
			if p.typ == "a" || p.typ == "f" {
				end := findClosing(position, '<', '>')
				if end > len(sig) {
					end = len(sig)
				}
				p.subtype = sig[position+1 : end]
				p.hasSubtype = true
				position = end
			} else {
				return nil, &Error{Code: "S0401", value: p.typ, hasValue: true, Position: position}
			}
		}
		position++
	}
	s := &signature{definition: sig, params: params}
	for _, p := range params {
		s.atoms = append(s.atoms, toAtom(p.regex))
	}
	return s, nil
}

func symbolBit(c byte) int { return 1 << (int(c) - 97) }

// regexMask returns the mask of the symbols a parameter regex accepts.
func regexMask(re string) int {
	if re == "" {
		return 0
	}
	if re[0] == '[' {
		end := strings.IndexByte(re, ']')
		mask := 0
		for i := 1; i < end; i++ {
			mask |= symbolBit(re[i])
		}
		return mask
	}
	return symbolBit(re[0])
}

func toAtom(re string) sigAtom {
	end := 1
	if re != "" && re[0] == '[' {
		end = strings.IndexByte(re, ']') + 1
	}
	quant := ""
	if end <= len(re) {
		quant = re[end:]
	}
	a := sigAtom{mask: regexMask(re), min: 1, max: 1}
	if len(quant) > 0 {
		if quant[0] == '?' {
			a.min = 0
		}
		if quant[0] == '+' {
			a.max = -1
		}
	}
	if len(quant) > 1 && quant[1] == '?' {
		a.lazy = true
	}
	return a
}

func (a sigAtom) accepts(symbols string, pos int) bool {
	return pos < len(symbols) && a.mask&symbolBit(symbols[pos]) != 0
}

func (a sigAtom) maxRun() int {
	if a.max < 0 {
		return math.MaxInt32
	}
	return a.max
}

func matchAtoms(atoms []sigAtom, symbols string, toEnd bool) []string {
	m := takeRuns(atoms, symbols, toEnd, nil)
	if m == nil {
		fits := fitTable(atoms, symbols, toEnd)
		if fits[0][0] {
			m = takeRuns(atoms, symbols, toEnd, fits)
		}
	}
	return m
}

func takeRuns(atoms []sigAtom, symbols string, toEnd bool, fits [][]bool) []string {
	matched := make([]string, 0, len(atoms))
	start := 0
	for i, atom := range atoms {
		longest := start
		for longest-start < atom.maxRun() && atom.accepts(symbols, longest) {
			longest++
		}
		if longest-start < atom.min {
			return nil
		}
		end := longest
		if atom.lazy {
			end = start + atom.min
		}
		for fits != nil && (end < 0 || end > len(symbols) || !fits[i+1][end]) {
			if atom.lazy {
				end++
			} else {
				end--
			}
			if end < 0 || end > len(symbols) {
				return nil
			}
		}
		matched = append(matched, symbols[start:end])
		start = end
	}
	if toEnd && start != len(symbols) {
		return nil
	}
	return matched
}

func fitTable(atoms []sigAtom, symbols string, toEnd bool) [][]bool {
	length := len(symbols)
	fits := make([][]bool, len(atoms)+1)
	fits[len(atoms)] = make([]bool, length+1)
	for p := 0; p <= length; p++ {
		fits[len(atoms)][p] = !toEnd || p == length
	}
	for i := len(atoms) - 1; i >= 0; i-- {
		atom := atoms[i]
		run := 0
		nextFit := length + 1
		nextFitAfter := length + 1
		fits[i] = make([]bool, length+1)
		for p := length; p >= 0; p-- {
			nextFitAfter = nextFit
			if fits[i+1][p] {
				nextFit = p
			}
			if atom.accepts(symbols, p) {
				run++
			} else {
				run = 0
			}
			nf := nextFitAfter
			if atom.min == 0 {
				nf = nextFit
			}
			r := run
			if atom.maxRun() < r {
				r = atom.maxRun()
			}
			fits[i][p] = nf <= p+r
		}
	}
	return fits
}

// typeSymbol is the signature symbol of a value.
func typeSymbol(v any) byte {
	switch v.(type) {
	case nil:
		return 'm'
	case *lambda, *native:
		return 'f'
	case string:
		return 's'
	case float64:
		return 'n'
	case bool:
		return 'b'
	case *nullType:
		return 'l'
	case *array:
		return 'a'
	case *object, map[string]any:
		return 'o'
	}
	return 'm'
}

// validate checks args against the signature and returns them with the
// context filled in for omitted context parameters and single values
// wrapped where an array is expected.
func (s *signature) validate(args []any, context any) ([]any, error) {
	var sb strings.Builder
	for _, a := range args {
		sb.WriteByte(typeSymbol(a))
	}
	supplied := sb.String()
	isValid := matchAtoms(s.atoms, supplied, true)
	if isValid == nil {
		return nil, s.validationError(args, supplied)
	}
	validated := make([]any, 0, len(s.params))
	argIndex := 0
	for index, param := range s.params {
		var arg any
		if argIndex < len(args) {
			arg = args[argIndex]
		}
		match := isValid[index]
		if match == "" {
			if param.context && param.contextMask != 0 {
				if param.contextMask&symbolBit(typeSymbol(context)) != 0 {
					validated = append(validated, context)
				} else {
					return nil, &Error{Code: "T0411", value: context, hasValue: true, index: argIndex + 1}
				}
			} else {
				validated = append(validated, arg)
				argIndex++
			}
			continue
		}
		for i := 0; i < len(match); i++ {
			single := match[i]
			arg = nil
			if argIndex < len(args) {
				arg = args[argIndex]
			}
			if param.typ == "a" {
				if single == 'm' {
					arg = nil
				} else {
					ok := true
					if param.hasSubtype {
						if single != 'a' && match != param.subtype {
							ok = false
						} else if single == 'a' {
							arr := arg.(*array)
							if len(arr.items) > 0 {
								itemType := typeSymbol(arr.items[0])
								if param.subtype == "" || itemType != param.subtype[0] {
									ok = false
								} else {
									for _, v := range arr.items {
										if typeSymbol(v) != itemType {
											ok = false
											break
										}
									}
								}
							}
						}
					}
					if !ok {
						return nil, &Error{Code: "T0412", value: arg, hasValue: true, index: argIndex + 1, typ: arraySignatureMapping[param.subtype]}
					}
					if single != 'a' {
						arg = &array{items: []any{arg}}
					}
				}
			}
			validated = append(validated, arg)
			argIndex++
		}
	}
	return validated, nil
}

func (s *signature) validationError(args []any, supplied string) error {
	low, high := 0, len(s.atoms)
	for low < high {
		middle := (low + high) / 2
		if matchAtoms(s.atoms[:middle+1], supplied, false) == nil {
			high = middle
		} else {
			low = middle + 1
		}
	}
	goodTo := 0
	if low != 0 {
		goodTo = len(strings.Join(matchAtoms(s.atoms[:low], supplied, false), ""))
	}
	var v any
	if goodTo < len(args) {
		v = args[goodTo]
	}
	return &Error{Code: "T0410", value: v, hasValue: true, index: goodTo + 1}
}
