package jsonata

import (
	"context"
	"math"
	"reflect"
	"strings"
	"sync"
	"time"
)

// This file is a port of the evaluator in the reference's jsonata.js.
// Exceptions become error results; an *Error is mutable, so the places
// where the reference adds a position or token to an error in flight do
// the same here.

// evaluator holds the state of one evaluation.
type evaluator struct {
	ctx       context.Context
	depth     int
	maxDepth  int // 0: unbounded
	ticks     int
	timestamp time.Time
	root      *frame
}

// frame is a scope of variable bindings.
type frame struct {
	vars   map[string]any
	parent *frame
	ev     *evaluator
}

func (ev *evaluator) newFrame(parent *frame) *frame {
	return &frame{parent: parent, ev: ev}
}

func (f *frame) bind(name string, v any) {
	if f.vars == nil {
		f.vars = make(map[string]any, 4)
	}
	f.vars[name] = v
}

func (f *frame) lookup(name string) any {
	for fr := f; fr != nil; fr = fr.parent {
		if v, ok := fr.vars[name]; ok {
			return v
		}
	}
	if b, ok := builtins[name]; ok {
		return b
	}
	return nil
}

// tuple is one binding of a tuple stream: '@' is the context, the other
// keys are variables (focus, index and ancestor labels).
type tuple map[string]any

func (ev *evaluator) frameFromTuple(env *frame, t tuple) *frame {
	f := ev.newFrame(env)
	if len(t) > 0 {
		f.vars = make(map[string]any, len(t))
		for k, v := range t {
			f.vars[k] = v
		}
	}
	return f
}

// lambda is a function defined in an expression (or a partial
// application, whose body may be a native function).
type lambda struct {
	input      any
	env        *frame
	params     []*node
	sig        *signature
	body       *node
	nativeBody *native
	thunk      bool

	token    string
	tokenSet bool
	position int
}

// native is a function implemented in Go: a built-in, a regex matcher,
// a transform, or the wrapper the evaluator puts around a function
// passed as an argument.
type native struct {
	name   string
	sig    *signature
	fn     func(c *call, args []any) (any, error)
	arity  int      // JavaScript's Function#length of the implementation
	params []string // parameter names, for partial application
	global bool     // a shared built-in: call sites are not recorded on it
	// raw marks a plain JavaScript function in the reference (not a
	// _jsonata_function definition): called with the input as this.
	raw bool

	token    string
	tokenSet bool
	position int
}

// partialASTs caches, per shared built-in, the lambda that partial
// application parses from its parameter names.
var partialASTs sync.Map

// call is the "this" of a native function.
type call struct {
	ev    *evaluator
	env   *frame
	input any
}

// placeholder stands for a '?' argument of a partial application.
type placeholderT struct{}

var placeholder = &placeholderT{}

func (ev *evaluator) eval(expr *node, input any, env *frame) (any, error) {
	ev.depth++
	if ev.maxDepth > 0 && ev.depth > ev.maxDepth {
		e := newErr("U1001", expr.position)
		return nil, e
	}
	if err := ev.tick(); err != nil {
		return nil, err
	}
	var result any
	var err error
	switch expr.typ {
	case "path":
		result, err = ev.evaluatePath(expr, input, env)
	case "binary":
		result, err = ev.evaluateBinary(expr, input, env)
	case "unary":
		result, err = ev.evaluateUnary(expr, input, env)
	case "name":
		result = fnLookup(input, expr.str())
	case "string", "number", "value":
		result = expr.value
	case "wildcard":
		result = evaluateWildcard(input)
	case "descendant":
		result = evaluateDescendants(input)
	case "parent":
		result = env.lookup(expr.slot.label)
	case "condition":
		result, err = ev.evaluateCondition(expr, input, env)
	case "template":
		result, err = ev.evaluateTemplate(expr, input, env)
	case "block":
		result, err = ev.evaluateBlock(expr, input, env)
	case "bind":
		result, err = ev.eval(expr.rhs, input, env)
		if err == nil {
			env.bind(expr.lhs.str(), result)
		}
	case "regex":
		result = ev.evaluateRegex(expr)
	case "function":
		result, err = ev.evaluateFunction(expr, input, env, nil, false)
	case "variable":
		if expr.str() == "" {
			if a, ok := input.(*array); ok && a.outerWrapper {
				result = arrAt(a, 0)
			} else {
				result = input
			}
		} else {
			result = env.lookup(expr.str())
		}
	case "lambda":
		l := &lambda{input: input, env: env, params: expr.arguments, sig: expr.signature, body: expr.body, thunk: expr.thunk}
		result = l
	case "partial":
		result, err = ev.evaluatePartialApplication(expr, input, env)
	case "apply":
		result, err = ev.evaluateApplyExpression(expr, input, env)
	case "transform":
		result = ev.evaluateTransformExpression(expr, env)
	}
	if err != nil {
		ev.depth--
		return nil, err
	}
	if expr.predicate != nil {
		for ii, p := range expr.predicate {
			result, err = ev.evaluateFilter(p.expr, result, env, ii < len(expr.predicate)-1)
			if err != nil {
				ev.depth--
				return nil, err
			}
		}
	}
	if expr.typ != "path" && expr.group != nil {
		result, err = ev.evaluateGroupExpression(expr.group.pairs, expr.group.position, result, env)
		if err != nil {
			ev.depth--
			return nil, err
		}
	}
	if a, ok := result.(*array); ok && a.sequence && !a.tupleStream {
		if expr.keepArray {
			a.keepSingleton = true
		}
		if len(a.items) == 0 {
			result = nil
		} else if len(a.items) == 1 && !a.keepSingleton {
			result = a.items[0]
		}
	}
	ev.depth--
	return result, nil
}

// tick counts work and checks for cancellation every 256 steps.
func (ev *evaluator) tick() error {
	ev.ticks++
	if ev.ticks&255 == 0 {
		return ev.ctx.Err()
	}
	return nil
}

func arrAt(a *array, i int) any {
	if i < 0 || i >= len(a.items) {
		return nil
	}
	return a.items[i]
}

// items returns the elements of an array value; anything else has none.
func items(v any) []any {
	if a, ok := v.(*array); ok {
		return a.items
	}
	return nil
}

func (ev *evaluator) evaluatePath(expr *node, input any, env *frame) (any, error) {
	var inputSequence *array
	if a, ok := input.(*array); ok && expr.steps[0].typ != "variable" {
		inputSequence = a
	} else {
		inputSequence = newSeq(input)
	}
	var resultSequence any
	isTupleStream := false
	var tupleBindings *array
	var err error
	for ii, step := range expr.steps {
		if step.tuple {
			isTupleStream = true
		}
		if ii == 0 && step.consarray {
			resultSequence, err = ev.eval(step, inputSequence, env)
		} else if isTupleStream {
			tupleBindings, err = ev.evaluateTupleStep(step, items(inputSequence), tupleBindings, env)
		} else {
			resultSequence, err = ev.evaluateStep(step, inputSequence, env, ii == len(expr.steps)-1)
		}
		if err != nil {
			return nil, err
		}
		if !isTupleStream {
			if resultSequence == nil {
				break
			}
			if a, ok := resultSequence.(*array); ok && len(a.items) == 0 {
				break
			}
		}
		if step.focus == "" {
			if a, ok := resultSequence.(*array); ok {
				inputSequence = a
			} else {
				inputSequence = &array{}
			}
		}
	}
	if isTupleStream {
		if expr.tuple {
			resultSequence = tupleBindings
		} else {
			rs := newSeq()
			if tupleBindings != nil {
				for _, t := range tupleBindings.items {
					rs.push(t.(tuple)["@"])
				}
			}
			resultSequence = rs
		}
	}
	if expr.keepSingletonArray {
		if a, ok := resultSequence.(*array); ok && a.cons && !a.sequence {
			resultSequence = newSeq(a)
		}
		if a, ok := resultSequence.(*array); ok {
			a.keepSingleton = true
		}
	}
	if expr.group != nil {
		in := resultSequence
		if isTupleStream {
			in = tupleBindings
		}
		return ev.evaluateGroupExpression(expr.group.pairs, expr.group.position, in, env)
	}
	return resultSequence, nil
}

func (ev *evaluator) evaluateStep(expr *node, input *array, env *frame, lastStep bool) (any, error) {
	if expr.typ == "sort" {
		result, err := ev.evaluateSortExpression(expr, input, env)
		if err != nil {
			return nil, err
		}
		if expr.stages != nil {
			return ev.evaluateStages(expr.stages, result, env)
		}
		return result, nil
	}
	result := make([]any, 0, len(input.items))
	for _, item := range input.items {
		if err := ev.tick(); err != nil {
			return nil, err
		}
		res, err := ev.eval(expr, item, env)
		if err != nil {
			return nil, err
		}
		for ss, st := range expr.stages {
			res, err = ev.evaluateFilter(st.expr, res, env, ss < len(expr.stages)-1)
			if err != nil {
				return nil, err
			}
		}
		if res != nil {
			result = append(result, res)
		}
	}
	if lastStep && len(result) == 1 {
		if a, ok := result[0].(*array); ok && !a.sequence {
			return a, nil
		}
	}
	rs := newSeq()
	for _, res := range result {
		if a, ok := res.(*array); ok && !a.cons {
			rs.items = append(rs.items, a.items...)
		} else {
			rs.items = append(rs.items, res)
		}
	}
	return rs, nil
}

func (ev *evaluator) evaluateStages(stages []*stage, input any, env *frame) (any, error) {
	result := input
	var err error
	for ss, st := range stages {
		switch st.typ {
		case "filter":
			result, err = ev.evaluateFilter(st.expr, result, env, ss < len(stages)-1 && stages[ss+1].typ == "filter")
			if err != nil {
				return nil, err
			}
		case "index":
			for ee, t := range items(result) {
				if tp, ok := t.(tuple); ok {
					tp[st.value] = float64(ee)
				}
			}
		}
	}
	return result, nil
}

func (ev *evaluator) evaluateTupleStep(expr *node, input []any, tupleBindings *array, env *frame) (*array, error) {
	if expr.typ == "sort" {
		var result *array
		if tupleBindings != nil {
			sorted, err := ev.evaluateSortExpression(expr, tupleBindings, env)
			if err != nil {
				return nil, err
			}
			result, _ = sorted.(*array)
		} else {
			sorted, err := ev.evaluateSortExpression(expr, &array{items: input}, env)
			if err != nil {
				return nil, err
			}
			result = newSeq()
			result.tupleStream = true
			for ss, v := range items(sorted) {
				t := tuple{"@": v}
				if expr.index != "" {
					t[expr.index] = float64(ss)
				}
				result.push(t)
			}
		}
		if expr.stages != nil {
			r, err := ev.evaluateStages(expr.stages, result, env)
			if err != nil {
				return nil, err
			}
			result, _ = r.(*array)
		}
		return result, nil
	}
	result := newSeq()
	result.tupleStream = true
	var bindings []any
	if tupleBindings == nil {
		bindings = make([]any, len(input))
		for i, item := range input {
			bindings[i] = tuple{"@": item}
		}
	} else {
		bindings = tupleBindings.items
	}
	for _, b := range bindings {
		tb := b.(tuple)
		stepEnv := ev.frameFromTuple(env, tb)
		res, err := ev.eval(expr, tb["@"], stepEnv)
		if err != nil {
			return nil, err
		}
		if res == nil {
			continue
		}
		ra, ok := res.(*array)
		if !ok || (ra.cons && expr.stages == nil) {
			ra = &array{items: []any{res}}
		}
		for bb, rv := range ra.items {
			t := make(tuple, len(tb)+2)
			for k, v := range tb {
				t[k] = v
			}
			if ra.tupleStream {
				for k, v := range rv.(tuple) {
					t[k] = v
				}
			} else {
				if expr.focus != "" {
					t[expr.focus] = rv
					t["@"] = tb["@"]
				} else {
					t["@"] = rv
				}
				if expr.index != "" {
					t[expr.index] = float64(bb)
				}
				if expr.ancestor != nil {
					t[expr.ancestor.label] = tb["@"]
				}
			}
			result.push(t)
		}
	}
	if expr.stages != nil {
		r, err := ev.evaluateStages(expr.stages, result, env)
		if err != nil {
			return nil, err
		}
		result, _ = r.(*array)
	}
	return result, nil
}

func (ev *evaluator) evaluateFilter(predicate *node, input any, env *frame, chained bool) (any, error) {
	results := newSeq()
	in, isArr := input.(*array)
	if isArr && in.tupleStream {
		results.tupleStream = true
	}
	if !isArr {
		in = newSeq(input)
	}
	if predicate.typ == "number" {
		index := int(math.Floor(predicate.value.(float64)))
		if index < 0 {
			index = len(in.items) + index
		}
		item := arrAt(in, index)
		if item != nil {
			if a, ok := item.(*array); ok {
				return a, nil
			}
			results.push(item)
		}
		return results, nil
	}
	position := 0
	samePosition := true
	for index, item := range in.items {
		context := item
		fenv := env
		if in.tupleStream {
			t := item.(tuple)
			context = t["@"]
			fenv = ev.frameFromTuple(env, t)
		}
		res, err := ev.eval(predicate, context, fenv)
		if err != nil {
			return nil, err
		}
		num, err := isNumeric(res)
		if err != nil {
			return nil, err
		}
		if num {
			res = &array{items: []any{res}}
		} else {
			samePosition = false
		}
		nums, err := isArrayOfNumbers(res)
		if err != nil {
			return nil, err
		}
		if nums {
			for _, ires := range res.(*array).items {
				ii := int(math.Floor(ires.(float64)))
				if ii < 0 {
					ii = len(in.items) + ii
				}
				if index > 0 && ii != position {
					samePosition = false
				}
				position = ii
				if ii == index {
					results.push(item)
				}
			}
		} else {
			b, err := fnBoolean(res)
			if err != nil {
				return nil, err
			}
			if b == true {
				results.push(item)
			}
		}
	}
	if chained && samePosition && len(results.items) == 1 {
		if a, ok := results.items[0].(*array); ok {
			return a, nil
		}
	}
	return results, nil
}

func (ev *evaluator) evaluateBinary(expr *node, input any, env *frame) (any, error) {
	lhs, err := ev.eval(expr.lhs, input, env)
	if err != nil {
		return nil, err
	}
	op := expr.str()
	if op == "and" || op == "or" {
		res, err := ev.evaluateBooleanExpression(lhs, expr, input, env, op)
		if err != nil {
			if e, ok := err.(*Error); ok {
				if !e.posSet {
					e.setPos(expr.position)
				}
				if !e.tokenSet {
					e.setToken(op)
				}
			}
			return nil, err
		}
		return res, nil
	}
	rhs, err := ev.eval(expr.rhs, input, env)
	if err != nil {
		return nil, err
	}
	var result any
	switch op {
	case "+", "-", "*", "/", "%":
		result, err = evaluateNumericExpression(lhs, rhs, op)
	case "=", "!=":
		if lhs == nil || rhs == nil {
			result = false
		} else {
			eq := deepEqual(lhs, rhs)
			result = eq == (op == "=")
		}
	case "<", "<=", ">", ">=":
		result, err = evaluateComparisonExpression(lhs, rhs, op)
	case "&":
		var l, r string
		l, err = castString(lhs)
		if err == nil {
			r, err = castString(rhs)
			result = l + r
		}
	case "..":
		result, err = ev.evaluateRangeExpression(lhs, rhs)
	case "in":
		result = evaluateIncludesExpression(lhs, rhs)
	}
	if err != nil {
		if e, ok := err.(*Error); ok {
			e.setPos(expr.position)
			e.setToken(op)
		}
		return nil, err
	}
	return result, nil
}

func (ev *evaluator) evaluateBooleanExpression(lhs any, expr *node, input any, env *frame, op string) (any, error) {
	lb, err := boolize(lhs)
	if err != nil {
		return nil, err
	}
	if op == "and" {
		if !lb {
			return false, nil
		}
	} else if lb {
		return true, nil
	}
	rhs, err := ev.eval(expr.rhs, input, env)
	if err != nil {
		return nil, err
	}
	return boolize(rhs)
}

func boolize(v any) (bool, error) {
	b, err := fnBoolean(v)
	if err != nil {
		return false, err
	}
	return b == true, nil
}

func castString(v any) (string, error) {
	if v == nil {
		return "", nil
	}
	s, err := fnString(v, false)
	if err != nil {
		return "", err
	}
	str, _ := s.(string)
	return str, nil
}

func evaluateNumericExpression(lhs, rhs any, op string) (any, error) {
	if lhs != nil {
		ok, err := isNumeric(lhs)
		if err != nil {
			return nil, err
		}
		if !ok {
			return nil, errValue("T2001", lhs)
		}
	}
	if rhs != nil {
		ok, err := isNumeric(rhs)
		if err != nil {
			return nil, err
		}
		if !ok {
			return nil, errValue("T2002", rhs)
		}
	}
	if lhs == nil || rhs == nil {
		return nil, nil
	}
	l, r := lhs.(float64), rhs.(float64)
	switch op {
	case "+":
		return l + r, nil
	case "-":
		return l - r, nil
	case "*":
		return l * r, nil
	case "/":
		return l / r, nil
	case "%":
		return math.Mod(l, r), nil
	}
	return nil, nil
}

func jsTypeOf(v any) string {
	switch v.(type) {
	case nil:
		return "undefined"
	case string:
		return "string"
	case float64:
		return "number"
	case bool:
		return "boolean"
	case *lambda, *native:
		return "function"
	}
	return "object"
}

func evaluateComparisonExpression(lhs, rhs any, op string) (any, error) {
	lt, rt := jsTypeOf(lhs), jsTypeOf(rhs)
	lcomp := lt == "undefined" || lt == "string" || lt == "number"
	rcomp := rt == "undefined" || rt == "string" || rt == "number"
	if !lcomp || !rcomp {
		v := rhs
		if !(lt == "string" || lt == "number") {
			v = lhs
		}
		return nil, errValue("T2010", v)
	}
	if lt == "undefined" || rt == "undefined" {
		return nil, nil
	}
	if lt != rt {
		e := errValue("T2009", lhs)
		e.value2 = rhs
		return nil, e
	}
	c := compareValues(lhs, rhs)
	switch op {
	case "<":
		return c < 0, nil
	case "<=":
		return c <= 0 && c != 2, nil
	case ">":
		return c > 0 && c != 2, nil
	case ">=":
		return c >= 0 && c != 2, nil
	}
	return nil, nil
}

// compareValues compares two numbers or two strings: -1, 0, 1, or 2 when
// they are unordered (NaN).
func compareValues(a, b any) int {
	if x, ok := a.(float64); ok {
		y := b.(float64)
		switch {
		case x < y:
			return -1
		case x > y:
			return 1
		case x == y:
			return 0
		}
		return 2
	}
	return compareStrings(a.(string), b.(string))
}

// compareStrings compares strings by UTF-16 code units, as JavaScript does.
func compareStrings(a, b string) int {
	if a == b {
		return 0
	}
	ra, rb := []rune(a), []rune(b)
	for i := 0; i < len(ra) && i < len(rb); i++ {
		if ra[i] == rb[i] {
			continue
		}
		ka, kb := u16key(ra[i]), u16key(rb[i])
		if ka < kb {
			return -1
		}
		return 1
	}
	if len(ra) < len(rb) {
		return -1
	}
	return 1
}

func u16key(r rune) uint32 {
	if r < 0x10000 {
		return uint32(r) << 16
	}
	r -= 0x10000
	hi := 0xD800 + (r >> 10)
	lo := 0xDC00 + (r & 0x3FF)
	return uint32(hi)<<16 | uint32(lo)
}

func evaluateIncludesExpression(lhs, rhs any) any {
	if lhs == nil || rhs == nil {
		return false
	}
	list := []any{rhs}
	if a, ok := rhs.(*array); ok {
		list = a.items
	}
	for _, v := range list {
		if strictEquals(v, lhs) {
			return true
		}
	}
	return false
}

// strictEquals is JavaScript's ===.
func strictEquals(a, b any) bool {
	switch x := a.(type) {
	case float64:
		y, ok := b.(float64)
		return ok && x == y
	case string:
		y, ok := b.(string)
		return ok && x == y
	case bool:
		y, ok := b.(bool)
		return ok && x == y
	case nil:
		return b == nil
	case map[string]any:
		y, ok := b.(map[string]any)
		return ok && reflect.ValueOf(x).UnsafePointer() == reflect.ValueOf(y).UnsafePointer()
	case tuple:
		return false
	}
	if _, ok := b.(map[string]any); ok {
		return false
	}
	if _, ok := b.(tuple); ok {
		return false
	}
	return a == b
}

func (ev *evaluator) evaluateRangeExpression(lhs, rhs any) (any, error) {
	isInt := func(v any) bool {
		f, ok := v.(float64)
		return ok && f == math.Trunc(f) && !math.IsInf(f, 0)
	}
	if lhs != nil && !isInt(lhs) {
		return nil, errValue("T2003", lhs)
	}
	if rhs != nil && !isInt(rhs) {
		return nil, errValue("T2004", rhs)
	}
	if lhs == nil || rhs == nil {
		return nil, nil
	}
	l, r := lhs.(float64), rhs.(float64)
	if l > r {
		return nil, nil
	}
	size := r - l + 1
	if size > 1e7 {
		return nil, errValue("D2014", size)
	}
	out := make([]any, int(size))
	for i := range out {
		if i&0xFFFF == 0xFFFF {
			if err := ev.ctx.Err(); err != nil {
				return nil, err
			}
		}
		out[i] = l + float64(i)
	}
	return &array{items: out, sequence: true}, nil
}

func (ev *evaluator) evaluateUnary(expr *node, input any, env *frame) (any, error) {
	switch expr.str() {
	case "-":
		result, err := ev.eval(expr.expression, input, env)
		if err != nil {
			return nil, err
		}
		if result == nil {
			return nil, nil
		}
		ok, err := isNumeric(result)
		if err != nil {
			return nil, err
		}
		if ok {
			return -result.(float64), nil
		}
		e := newErr("D1002", expr.position)
		e.setToken(expr.str())
		e.value, e.hasValue = result, true
		return nil, e
	case "[":
		result := &array{items: []any{}}
		var cur any = result
		for _, item := range expr.expressions {
			value, err := ev.eval(item, input, env)
			if err != nil {
				return nil, err
			}
			if value == nil {
				continue
			}
			if item.str() == "[" {
				a := cur.(*array)
				a.items = append(a.items, value)
			} else {
				cur = fnAppend(cur, value)
			}
		}
		a := cur.(*array)
		if expr.consarray {
			a.cons = true
		}
		return a, nil
	case "{":
		return ev.evaluateGroupExpression(expr.lhsPairs, expr.position, input, env)
	}
	return nil, nil
}

func evaluateWildcard(input any) any {
	results := any(newSeq())
	if a, ok := input.(*array); ok && a.outerWrapper && len(a.items) > 0 {
		input = a.items[0]
	}
	var values []any
	if a, ok := input.(*array); ok {
		values = a.items
	} else if isObject(input) {
		for _, k := range objKeys(input) {
			v, _ := objGet(input, k)
			values = append(values, v)
		}
	}
	{
		for _, v := range values {
			if a, ok := v.(*array); ok {
				results = fnAppend(results, &array{items: flatten(a, nil)})
			} else {
				r := results.(*array)
				r.items = append(r.items, v)
			}
		}
	}
	return results
}

func flatten(v any, out []any) []any { return flattenAt(v, out, 0) }

func flattenAt(v any, out []any, level int) []any {
	tooDeep(level)
	if a, ok := v.(*array); ok {
		for _, e := range a.items {
			out = flattenAt(e, out, level+1)
		}
		return out
	}
	return append(out, v)
}

func evaluateDescendants(input any) any {
	if input == nil {
		return nil
	}
	rs := newSeq()
	recurseDescendants(input, rs, 0)
	if len(rs.items) == 1 {
		return rs.items[0]
	}
	return rs
}

func recurseDescendants(input any, results *array, level int) {
	tooDeep(level)
	a, isArr := input.(*array)
	if !isArr && !isFunction(input) {
		results.push(input)
	}
	if isArr {
		for _, m := range a.items {
			recurseDescendants(m, results, level+1)
		}
	} else if isObject(input) {
		for _, k := range objKeys(input) {
			v, _ := objGet(input, k)
			recurseDescendants(v, results, level+1)
		}
	}
}

func (ev *evaluator) evaluateTemplate(expr *node, input any, env *frame) (any, error) {
	var sb strings.Builder
	for _, part := range expr.parts {
		if !part.isExpr {
			sb.WriteString(part.text)
			continue
		}
		v, err := ev.eval(part.expr, input, env)
		if err != nil {
			return nil, err
		}
		s, err := castString(v)
		if err != nil {
			if e, ok := err.(*Error); ok {
				e.setPos(part.position)
				e.setToken("{")
			}
			return nil, err
		}
		sb.WriteString(s)
	}
	return sb.String(), nil
}

type groupEntry struct {
	data      any
	exprIndex int
}

func (ev *evaluator) evaluateGroupExpression(pairs [][2]*node, position int, input any, env *frame) (any, error) {
	result := newObject()
	groups := map[string]*groupEntry{}
	var order []string
	in, isArr := input.(*array)
	reduce := isArr && in.tupleStream
	var list []any
	if isArr {
		list = in.items
	} else {
		list = []any{input}
	}
	if len(list) == 0 && !reduce {
		list = []any{nil}
	}
	for _, item := range list {
		genv := env
		ctx := item
		if reduce {
			t := item.(tuple)
			genv = ev.frameFromTuple(env, t)
			ctx = t["@"]
		}
		for pairIndex, pair := range pairs {
			key, err := ev.eval(pair[0], ctx, genv)
			if err != nil {
				return nil, err
			}
			if key == nil {
				continue
			}
			ks, ok := key.(string)
			if !ok {
				e := newErr("T1003", position)
				e.value, e.hasValue = key, true
				return nil, e
			}
			if ks == "_jsonata_lambda" || ks == "_jsonata_function" {
				e := newErr("D1013", position)
				e.value, e.hasValue = ks, true
				return nil, e
			}
			if g, ok := groups[ks]; ok {
				if g.exprIndex != pairIndex {
					e := newErr("D1009", position)
					e.value, e.hasValue = ks, true
					return nil, e
				}
				g.data = fnAppend(g.data, item)
			} else {
				groups[ks] = &groupEntry{data: item, exprIndex: pairIndex}
				order = append(order, ks)
			}
		}
	}
	for _, key := range jsKeyOrder(order) {
		entry := groups[key]
		ctx := entry.data
		genv := env
		if reduce {
			t := reduceTupleStream(entry.data)
			ctx = t["@"]
			delete(t, "@")
			genv = ev.frameFromTuple(env, t)
		}
		value, err := ev.eval(pairs[entry.exprIndex][1], ctx, genv)
		if err != nil {
			return nil, err
		}
		if value != nil {
			result.set(key, value)
		}
	}
	return result, nil
}

func reduceTupleStream(ts any) tuple {
	a, ok := ts.(*array)
	if !ok {
		t := ts.(tuple)
		out := make(tuple, len(t))
		for k, v := range t {
			out[k] = v
		}
		return out
	}
	out := tuple{}
	if len(a.items) == 0 {
		return out
	}
	for k, v := range a.items[0].(tuple) {
		out[k] = v
	}
	for _, t := range a.items[1:] {
		for k, v := range t.(tuple) {
			out[k] = fnAppend(out[k], v)
		}
	}
	return out
}

func (ev *evaluator) evaluateCondition(expr *node, input any, env *frame) (any, error) {
	cond, err := ev.eval(expr.condition, input, env)
	if err != nil {
		return nil, err
	}
	b, err := fnBoolean(cond)
	if err != nil {
		return nil, err
	}
	if b == true {
		return ev.eval(expr.then, input, env)
	}
	if expr.els != nil {
		return ev.eval(expr.els, input, env)
	}
	return nil, nil
}

func (ev *evaluator) evaluateBlock(expr *node, input any, env *frame) (any, error) {
	f := ev.newFrame(env)
	var result any
	var err error
	for _, e := range expr.expressions {
		result, err = ev.eval(e, input, f)
		if err != nil {
			return nil, err
		}
	}
	return result, nil
}

func (ev *evaluator) evaluateSortExpression(expr *node, input *array, env *frame) (any, error) {
	isTupleSort := input.tupleStream
	comparator := func(a, b any) (bool, error) {
		comp := 0
		for _, term := range expr.terms {
			if comp != 0 {
				break
			}
			ctx, cenv := a, env
			if isTupleSort {
				t := a.(tuple)
				ctx, cenv = t["@"], ev.frameFromTuple(env, t)
			}
			aa, err := ev.eval(term.expr, ctx, cenv)
			if err != nil {
				return false, err
			}
			ctx, cenv = b, env
			if isTupleSort {
				t := b.(tuple)
				ctx, cenv = t["@"], ev.frameFromTuple(env, t)
			}
			bb, err := ev.eval(term.expr, ctx, cenv)
			if err != nil {
				return false, err
			}
			at, bt := jsTypeOf(aa), jsTypeOf(bb)
			if at == "undefined" {
				if bt == "undefined" {
					comp = 0
				} else {
					comp = 1
				}
				continue
			}
			if bt == "undefined" {
				comp = -1
				continue
			}
			if !(at == "string" || at == "number") || !(bt == "string" || bt == "number") {
				v := bb
				if !(at == "string" || at == "number") {
					v = aa
				}
				e := newErr("T2008", expr.position)
				e.value, e.hasValue = v, true
				return false, e
			}
			if at != bt {
				e := newErr("T2007", expr.position)
				e.value, e.hasValue = aa, true
				e.value2 = bb
				return false, e
			}
			c := compareValues(aa, bb)
			if c == 0 {
				continue
			} else if c == -1 {
				comp = -1
			} else {
				comp = 1
			}
			if term.descending {
				comp = -comp
			}
		}
		return comp == 1, nil
	}
	result, err := sortArray(input, comparator)
	if err != nil {
		return nil, err
	}
	if isTupleSort {
		if a, ok := result.(*array); ok {
			a.tupleStream = true
		}
	}
	return result, nil
}

// sortArray is the reference's stable merge sort; swap reports whether a
// should come after b.
func sortArray(arr *array, swap func(a, b any) (bool, error)) (any, error) {
	if len(arr.items) <= 1 {
		return arr, nil
	}
	var msort func(a []any) ([]any, error)
	msort = func(a []any) ([]any, error) {
		if len(a) <= 1 {
			return a, nil
		}
		mid := len(a) / 2
		l, err := msort(append([]any(nil), a[:mid]...))
		if err != nil {
			return nil, err
		}
		r, err := msort(append([]any(nil), a[mid:]...))
		if err != nil {
			return nil, err
		}
		merged := make([]any, 0, len(a))
		li, ri := 0, 0
		for li < len(l) && ri < len(r) {
			s, err := swap(l[li], r[ri])
			if err != nil {
				return nil, err
			}
			if s {
				merged = append(merged, r[ri])
				ri++
			} else {
				merged = append(merged, l[li])
				li++
			}
		}
		merged = append(merged, l[li:]...)
		merged = append(merged, r[ri:]...)
		return merged, nil
	}
	out, err := msort(arr.items)
	if err != nil {
		return nil, err
	}
	return &array{items: out}, nil
}

// identity returns a key for the identity of an object or array.
func identity(v any) (uintptr, bool) {
	switch x := v.(type) {
	case *object:
		return uintptr(reflect.ValueOf(x).Pointer()), true
	case *array:
		return uintptr(reflect.ValueOf(x).Pointer()), true
	case map[string]any:
		return uintptr(reflect.ValueOf(x).Pointer()), true
	}
	return 0, false
}

func objectsWithin(v any) map[uintptr]bool {
	seen := map[uintptr]bool{}
	pending := []any{v}
	for len(pending) > 0 {
		item := pending[len(pending)-1]
		pending = pending[:len(pending)-1]
		id, ok := identity(item)
		if !ok || seen[id] {
			continue
		}
		seen[id] = true
		if a, isArr := item.(*array); isArr {
			pending = append(pending, a.items...)
		} else {
			for _, k := range objKeys(item) {
				val, _ := objGet(item, k)
				pending = append(pending, val)
			}
		}
	}
	return seen
}

var transformSig = mustSignature("<(oa):o>")

func mustSignature(s string) *signature {
	sig, err := parseSignature(s)
	if err != nil {
		panic(err)
	}
	return sig
}

func (ev *evaluator) evaluateTransformExpression(expr *node, env *frame) any {
	transformer := func(c *call, args []any) (any, error) {
		var obj any
		if len(args) > 0 {
			obj = args[0]
		}
		if obj == nil {
			return nil, nil
		}
		cloneFn := ev.root.lookup("clone")
		if !isFunction(cloneFn) {
			return nil, newErr("T2013", expr.position)
		}
		result, err := ev.apply(cloneFn, []any{obj}, nil, env, nil)
		if err != nil {
			return nil, err
		}
		matches, err := ev.eval(expr.pattern, result, env)
		if err != nil {
			return nil, err
		}
		if matches == nil {
			return result, nil
		}
		list := []any{matches}
		if a, ok := matches.(*array); ok {
			list = a.items
		}
		copySet := objectsWithin(result)
		for _, m := range list {
			if id, ok := identity(m); ok {
				if !copySet[id] {
					return nil, newErr("D1014", expr.position)
				}
			} else if isFunction(m) {
				return nil, newErr("D1014", expr.position)
			}
		}
		for _, match := range list {
			update, err := ev.eval(expr.update, match, env)
			if err != nil {
				return nil, err
			}
			if update != nil {
				if !isObject(update) {
					e := newErr("T2011", expr.update.position)
					if !isFunction(update) {
						e.value, e.hasValue = update, true
					}
					return nil, e
				}
				if mo, ok := match.(*object); ok {
					for _, k := range objKeys(update) {
						v, _ := objGet(update, k)
						mo.set(k, v)
					}
				}
			}
			if expr.del != nil {
				deletions, err := ev.eval(expr.del, match, env)
				if err != nil {
					return nil, err
				}
				if deletions != nil {
					val := deletions
					if _, ok := deletions.(*array); !ok {
						deletions = &array{items: []any{deletions}}
					}
					if !isArrayOfStrings(deletions) {
						e := newErr("T2012", expr.del.position)
						e.value, e.hasValue = val, true
						return nil, e
					}
					if mo, ok := match.(*object); ok {
						for _, d := range deletions.(*array).items {
							mo.del(d.(string))
						}
					}
				}
			}
		}
		return result, nil
	}
	return &native{name: "transform", sig: transformSig, fn: transformer, arity: 1, params: []string{"obj"}}
}

var chainAST = func() *node {
	n, err := parse("function($f, $g) { function($x){ $g($f($x)) } }")
	if err != nil {
		panic(err)
	}
	return n
}()

func (ev *evaluator) evaluateApplyExpression(expr *node, input any, env *frame) (any, error) {
	lhs, err := ev.eval(expr.lhs, input, env)
	if err != nil {
		return nil, err
	}
	if expr.rhs.typ == "function" {
		return ev.evaluateFunction(expr.rhs, input, env, lhs, true)
	}
	fn, err := ev.eval(expr.rhs, input, env)
	if err != nil {
		return nil, err
	}
	if !isFunction(fn) {
		e := newErr("T2006", expr.position)
		e.value, e.hasValue = fn, true
		return nil, e
	}
	if isFunction(lhs) {
		chain, err := ev.eval(chainAST, jnull, env)
		if err != nil {
			return nil, err
		}
		return ev.apply(chain, []any{lhs, fn}, jnull, env, nil)
	}
	return ev.apply(fn, []any{lhs}, jnull, env, nil)
}

// callSite records where a shared built-in is called, which the
// reference records on the function object itself.
type callSite struct {
	token    string
	tokenSet bool
	position int
}

// procName is the name of the procedure of a function call node.
func procName(expr *node) (string, bool) {
	if expr.procedure.typ == "path" {
		s, ok := expr.procedure.steps[0].value.(string)
		return s, ok
	}
	s, ok := expr.procedure.value.(string)
	return s, ok
}

func (ev *evaluator) evaluateFunction(expr *node, input any, env *frame, applyto any, hasApplyto bool) (any, error) {
	proc, err := ev.eval(expr.procedure, input, env)
	if err != nil {
		return nil, err
	}
	if proc == nil && expr.procedure.typ == "path" {
		if name, ok := expr.procedure.steps[0].value.(string); ok && truthy(env.lookup(name)) {
			e := newErr("T1005", expr.position)
			e.setToken(name)
			return nil, e
		}
	}
	args := make([]any, 0, len(expr.arguments)+1)
	if hasApplyto {
		args = append(args, applyto)
	}
	for _, a := range expr.arguments {
		arg, err := ev.eval(a, input, env)
		if err != nil {
			return nil, err
		}
		if isFunction(arg) {
			args = append(args, ev.wrap(arg, env))
		} else {
			args = append(args, arg)
		}
	}
	name, nameOK := procName(expr)
	var site *callSite
	switch p := proc.(type) {
	case *lambda:
		p.token, p.tokenSet = name, nameOK
		p.position = expr.position
	case *native:
		if p.global {
			site = &callSite{token: name, tokenSet: nameOK, position: expr.position}
		} else {
			p.token, p.tokenSet = name, nameOK
			p.position = expr.position
		}
	}
	result, err := ev.apply(proc, args, input, env, site)
	if err != nil {
		if e, ok := err.(*Error); ok {
			if !e.posSet || e.Position == 0 {
				e.setPos(expr.position)
			}
			if !e.tokenSet || e.Token == "" {
				if nameOK {
					e.setToken(name)
				}
			}
		}
		return nil, err
	}
	return result, nil
}

// wrap is the closure the reference puts around a function passed as an
// argument: a plain function with the arity of the wrapped one.
func (ev *evaluator) wrap(fn any, env *frame) *native {
	return &native{
		raw:   true,
		arity: arity(fn),
		fn: func(c *call, params []any) (any, error) {
			return ev.apply(fn, params, nil, env, nil)
		},
		params: paramsOf(fn),
	}
}

func paramsOf(fn any) []string {
	switch f := fn.(type) {
	case *lambda:
		out := make([]string, len(f.params))
		for i, p := range f.params {
			out[i] = p.str()
		}
		return out
	case *native:
		return f.params
	}
	return nil
}

// arity is the reference's getFunctionArity.
func arity(fn any) int {
	switch f := fn.(type) {
	case *lambda:
		if f.nativeBody != nil && f.body == nil {
			return len(f.params)
		}
		return len(f.params)
	case *native:
		return f.arity
	}
	return 0
}

func truthy(v any) bool {
	switch x := v.(type) {
	case nil, *nullType:
		return false
	case bool:
		return x
	case float64:
		return x != 0 && !math.IsNaN(x)
	case string:
		return x != ""
	}
	return true
}

func (ev *evaluator) apply(proc any, args []any, input any, env *frame, site *callSite) (any, error) {
	result, err := ev.applyInner(proc, args, input, env, site)
	if err != nil {
		return nil, err
	}
	for {
		l, ok := result.(*lambda)
		if !ok || !l.thunk {
			break
		}
		next, err := ev.eval(l.body.procedure, l.input, l.env)
		if err != nil {
			return nil, err
		}
		var nsite *callSite
		tok, tokOK := "", false
		if l.body.procedure.typ == "variable" {
			tok, tokOK = l.body.procedure.str(), true
		}
		pos := l.body.procedure.position
		switch p := next.(type) {
		case *lambda:
			if tokOK {
				p.token, p.tokenSet = tok, true
			}
			p.position = pos
		case *native:
			if p.global {
				nsite = &callSite{token: tok, tokenSet: tokOK, position: pos}
			} else {
				if tokOK {
					p.token, p.tokenSet = tok, true
				}
				p.position = pos
			}
		}
		evaluated := make([]any, 0, len(l.body.arguments))
		for _, a := range l.body.arguments {
			v, err := ev.eval(a, l.input, l.env)
			if err != nil {
				return nil, err
			}
			evaluated = append(evaluated, v)
		}
		result, err = ev.applyInner(next, evaluated, input, env, nsite)
		if err != nil {
			return nil, err
		}
	}
	return result, nil
}

func (ev *evaluator) applyInner(proc any, args []any, input any, env *frame, site *callSite) (any, error) {
	result, err := ev.applyInner2(proc, args, input, env)
	if err != nil {
		if e, ok := err.(*Error); ok && proc != nil {
			tok, tokSet, pos := "", false, 0
			switch p := proc.(type) {
			case *lambda:
				tok, tokSet, pos = p.token, p.tokenSet, p.position
			case *native:
				if p.global {
					if site != nil {
						tok, tokSet, pos = site.token, site.tokenSet, site.position
					}
				} else {
					tok, tokSet, pos = p.token, p.tokenSet, p.position
				}
			}
			if !e.tokenSet && tokSet {
				e.setToken(tok)
			}
			if pos != 0 {
				e.setPos(pos)
			}
		}
		return nil, err
	}
	return result, nil
}

func (ev *evaluator) applyInner2(proc any, args []any, input any, env *frame) (any, error) {
	validated := args
	var err error
	switch p := proc.(type) {
	case *lambda:
		if p.sig != nil {
			if validated, err = p.sig.validate(args, input); err != nil {
				return nil, err
			}
		}
		return ev.applyProcedure(p, validated)
	case *native:
		if p.sig != nil {
			if validated, err = p.sig.validate(args, input); err != nil {
				return nil, err
			}
		}
		return p.fn(&call{ev: ev, env: env, input: input}, validated)
	}
	if truthy(proc) {
		// a truthy non-function has no signature; calling it fails
	}
	return nil, &Error{Code: "T1006"}
}

func (ev *evaluator) applyProcedure(p *lambda, args []any) (any, error) {
	env := ev.newFrame(p.env)
	for i, param := range p.params {
		var a any
		if i < len(args) {
			a = args[i]
		}
		env.bind(param.str(), a)
	}
	if p.nativeBody != nil {
		return ev.applyNativeFunction(p.nativeBody, env)
	}
	return ev.eval(p.body, p.input, env)
}

func (ev *evaluator) partialApplyProcedure(p *lambda, args []any, env *frame) *lambda {
	penv := p.env
	if penv == nil {
		penv = env
	}
	f := ev.newFrame(penv)
	var unbound []*node
	for i, param := range p.params {
		var a any
		if i < len(args) {
			a = args[i]
		}
		if a == placeholder {
			unbound = append(unbound, param)
		} else {
			f.bind(param.str(), a)
		}
	}
	return &lambda{input: p.input, env: f, params: unbound, body: p.body, nativeBody: p.nativeBody}
}

func (ev *evaluator) partialApplyNativeFunction(n *native, args []any, env *frame) (any, error) {
	var ast *node
	if cached, ok := partialASTs.Load(n); ok {
		ast = cached.(*node)
	} else {
		names := make([]string, len(n.params))
		for i, p := range n.params {
			names[i] = "$" + strings.TrimSpace(p)
		}
		var err error
		if ast, err = parse("function(" + strings.Join(names, ", ") + "){ _ }"); err != nil {
			return nil, err
		}
		if n.global {
			partialASTs.Store(n, ast)
		}
	}
	l := &lambda{params: ast.arguments, nativeBody: n}
	return ev.partialApplyProcedure(l, args, env), nil
}

func (ev *evaluator) applyNativeFunction(n *native, env *frame) (any, error) {
	args := make([]any, len(n.params))
	for i, p := range n.params {
		args[i] = env.lookup(strings.TrimSpace(p))
	}
	return n.fn(&call{ev: ev, env: env}, args)
}

func (ev *evaluator) evaluatePartialApplication(expr *node, input any, env *frame) (any, error) {
	args := make([]any, 0, len(expr.arguments))
	for _, a := range expr.arguments {
		if a.typ == "operator" && a.str() == "?" {
			args = append(args, placeholder)
			continue
		}
		v, err := ev.eval(a, input, env)
		if err != nil {
			return nil, err
		}
		args = append(args, v)
	}
	proc, err := ev.eval(expr.procedure, input, env)
	if err != nil {
		return nil, err
	}
	if proc == nil && expr.procedure.typ == "path" {
		if name, ok := expr.procedure.steps[0].value.(string); ok && truthy(env.lookup(name)) {
			e := newErr("T1007", expr.position)
			e.setToken(name)
			return nil, e
		}
	}
	switch p := proc.(type) {
	case *lambda:
		return ev.partialApplyProcedure(p, args, env), nil
	case *native:
		return ev.partialApplyNativeFunction(p, args, env)
	}
	e := newErr("T1008", expr.position)
	if name, ok := procName(expr); ok {
		e.setToken(name)
	}
	return nil, e
}
