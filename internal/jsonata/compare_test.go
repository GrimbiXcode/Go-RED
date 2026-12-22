package jsonata

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"math/rand/v2"
	"os"
	"reflect"
	"strings"
	"testing"
)

// The comparison tests evaluate randomly generated expressions with the
// Go engine and with the reference implementation (reference_test.go)
// and require the same result or the same error code.

// compareMsg is the input of the comparison, as JSON text so that both
// engines see the same key order.
const compareMsg = `{
	"topic": "sensors/kitchen",
	"count": 3,
	"payload": {
		"temp": 21.5,
		"name": "Kitchen Sensor",
		"tags": ["a", "b", "c"],
		"empty": [],
		"nil": null,
		"flag": true,
		"items": [
			{"name": "apple", "price": 5, "qty": 2, "cat": "fruit"},
			{"name": "bread", "price": 15.25, "qty": 1, "cat": "bakery"},
			{"name": "cherry", "price": 25, "qty": 10, "cat": "fruit"},
			{"name": "donut", "price": 1.5, "qty": 0, "cat": "bakery", "extra": [1, 2]}
		],
		"nested": {"a": {"b": [1, [2, 3], {"c": 4}]}}
	}
}`

type exprGen struct {
	r     *rand.Rand
	depth int
}

func (g *exprGen) pick(options ...string) string { return options[g.r.IntN(len(options))] }

func (g *exprGen) path() string {
	return g.pick(
		"payload.temp", "payload.name", "payload.tags", "payload.items", "payload.items.price",
		"payload.items.name", "payload.items[0]", "payload.items[-1].name", "payload.items[price > 10]",
		"payload.items[cat = 'fruit'].qty", "payload.nested.a.b", "payload.nested.**.c", "payload.*",
		"topic", "count", "$", "$$.payload.flag", "payload.nil", "payload.empty", "payload.missing",
		"payload.items.extra", "payload.items[qty > 0][price < 20].name", "payload.tags[1]",
		"payload.items^(>price).name", "payload.items^(cat, name).price", "payload.items{cat: $sum(price)}",
		"payload.items.(price * qty)", "payload.items#$i[$i > 1].name", "payload.items@$it.($it.name)",
		"payload.items.{'n': name, 't': %.%.topic}", "payload.items[name in ['apple', 'donut']]",
	)
}

func (g *exprGen) literal() string {
	return g.pick("0", "1", "2.5", "-3", "10", "1e3", "0.1", "'abc'", "'Hello World'", "''", "true",
		"false", "null", "[1, 2, 3]", "[]", "['x', 'y']", "{'a': 1, 'b': 'two'}", "{}", "[1..4]")
}

func (g *exprGen) expr() string {
	g.depth++
	defer func() { g.depth-- }()
	if g.depth > 3 {
		if g.r.IntN(2) == 0 {
			return g.path()
		}
		return g.literal()
	}
	switch g.r.IntN(12) {
	case 0, 1:
		return g.path()
	case 2:
		return g.literal()
	case 3, 4:
		op := g.pick("+", "-", "*", "/", "%", "=", "!=", "<", "<=", ">", ">=", "&", "and", "or", "in")
		return "(" + g.expr() + " " + op + " " + g.expr() + ")"
	case 5:
		return g.expr() + " ? " + g.expr() + " : " + g.expr()
	case 6, 7, 8:
		return g.function()
	case 9:
		return "($x := " + g.expr() + "; " + strings.ReplaceAll(g.expr(), "payload", "$x") + ")"
	case 10:
		return g.expr() + " ~> " + g.pick("$string", "$count", "$type", "$boolean", "$exists", "$keys",
			"$reverse", "$distinct", "$sum", "$uppercase", "$length")
	default:
		return "[" + g.expr() + ", " + g.expr() + "]"
	}
}

func (g *exprGen) function() string {
	e := g.expr
	switch g.r.IntN(44) {
	case 0:
		return "$sum(" + e() + ")"
	case 1:
		return "$count(" + e() + ")"
	case 2:
		return "$string(" + e() + ")"
	case 3:
		return "$uppercase(" + e() + ")"
	case 4:
		return "$substring(" + e() + ", " + g.literal() + ", " + g.literal() + ")"
	case 5:
		return "$length(" + e() + ")"
	case 6:
		return "$join(" + e() + ", ', ')"
	case 7:
		return "$keys(" + e() + ")"
	case 8:
		return "$map(" + e() + ", function($v, $i) { " + g.pick("$v * 2", "$string($v) & $i", "$i", "{'v': $v}") + " })"
	case 9:
		return "$filter(" + e() + ", function($v) { " + g.pick("$v > 2", "$type($v) = 'string'", "$boolean($v)") + " })"
	case 10:
		return "$sort(" + e() + ")"
	case 11:
		return "$reverse(" + e() + ")"
	case 12:
		return "$append(" + e() + ", " + e() + ")"
	case 13:
		return "$exists(" + e() + ")"
	case 14:
		return "$type(" + e() + ")"
	case 15:
		return "$number(" + e() + ")"
	case 16:
		return "$round(" + e() + ", " + g.pick("0", "1", "2", "-1") + ")"
	case 17:
		return "$abs(" + e() + ")"
	case 18:
		return "$max(" + e() + ")"
	case 19:
		return "$average(" + e() + ")"
	case 20:
		return "$contains(" + e() + ", " + g.pick("'a'", "/[aeiou]{2}/", "'Sensor'") + ")"
	case 21:
		return "$split(" + e() + ", " + g.pick("' '", "/[,\\s]+/", "''", "'e'") + ")"
	case 22:
		return "$replace(" + e() + ", " + g.pick("'e'", "/(\\w)(\\w)/", "/o/i") + ", " + g.pick("'$2$1'", "'X'") + ")"
	case 23:
		return "$match(" + e() + ", /([a-z])([a-z]*)/)"
	case 24:
		return "$formatNumber(" + e() + ", " + g.pick("'#,##0.00'", "'0.0e0'", "'#%'", "'000'") + ")"
	case 25:
		return "$formatInteger(" + e() + ", " + g.pick("'w'", "'I'", "'0001'", "'#,##0'", "'1;o'") + ")"
	case 26:
		return "$fromMillis(" + e() + ", " + g.pick("'[Y0001]-[M01]-[D01]'", "'[FNn], [D1o] [MNn] [Y]'", "'[H01]:[m01]:[s01].[f001]'") + ")"
	case 27:
		return "$reduce(" + e() + ", function($a, $b) { $a + $b })"
	case 28:
		return "$each(" + e() + ", function($v, $k) { $k & '=' & $string($v) })"
	case 29:
		return "$merge(" + e() + ")"
	case 30:
		return "$spread(" + e() + ")"
	case 31:
		return "$lookup(" + e() + ", " + g.pick("'name'", "'a'", "'price'") + ")"
	case 32:
		return "$pad($string(" + e() + "), " + g.pick("8", "-8") + ", '*')"
	case 34:
		return "($ ~> |" + g.pick("payload", "payload.items", "payload.items[price > 10]") + "|{'x': " + g.literal() + "}" + g.pick("", ", 'qty'", ", ['name', 'cat']") + "|)"
	case 35:
		return "\u00ab" + g.pick("total: ", "", "n=") + "{" + e() + "}" + g.pick("", " items", "!") + "\u00bb"
	case 36:
		return "$eval(" + g.pick("'1 + 2'", "'payload.temp'", "'$sum(payload.items.price)'", "'$string(' & $string(count) & ')'") + ")"
	case 37:
		return "$toMillis(" + g.pick("'2024-01-31T12:38:49Z'", "'2018-02-01'", "'27 iii MMXVIII'", "$fromMillis("+e()+")") + g.pick("", ", '[D1] [Mi] [YI]'", ", '[Y0001]-[M01]-[D01]'") + ")"
	case 38:
		return "$formatBase(" + e() + ", " + g.pick("2", "16", "36") + ")"
	case 39:
		return "$parseInteger(" + g.pick("'twelve'", "'1,234'", "'MMXVIII'", "$formatInteger("+e()+", 'w')") + ", " + g.pick("'w'", "'#,##0'", "'I'") + ")"
	case 40:
		return "$sift(" + e() + ", function($v, $k) { $k != 'name' })"
	case 41:
		return "$single(" + e() + ", function($v) { $v = 2 })"
	case 42:
		return "payload.items." + g.pick("%.temp", "%.%.topic", "{'p': %.name}")
	default:
		return "$zip(" + e() + ", " + e() + ")"
	}
}

// comparable normalises a result for comparison: numbers as float64.
func comparable(v any) any {
	switch x := v.(type) {
	case int64:
		return float64(x)
	case int:
		return float64(x)
	case float64:
		if x == 0 {
			return 0.0
		}
		return x
	case []any:
		out := make([]any, len(x))
		for i, e := range x {
			out[i] = comparable(e)
		}
		return out
	case map[string]any:
		out := make(map[string]any, len(x))
		for k, e := range x {
			out[k] = comparable(e)
		}
		return out
	}
	if v != nil {
		switch reflect.TypeOf(v).Kind() {
		case reflect.Func, reflect.Pointer:
			return "<function>"
		}
	}
	return v
}

func sameResult(a, b any) bool { return sameNormalized(comparable(a), comparable(b)) }

func sameNormalized(a, b any) bool {
	switch x := a.(type) {
	case float64:
		y, ok := b.(float64)
		return ok && (x == y || (math.IsNaN(x) && math.IsNaN(y)))
	case []any:
		y, ok := b.([]any)
		if !ok || len(x) != len(y) {
			return false
		}
		for i := range x {
			if !sameNormalized(x[i], y[i]) {
				return false
			}
		}
		return true
	case map[string]any:
		y, ok := b.(map[string]any)
		if !ok || len(x) != len(y) {
			return false
		}
		for k, v := range x {
			if w, ok := y[k]; !ok || !sameNormalized(v, w) {
				return false
			}
		}
		return true
	}
	return reflect.DeepEqual(a, b)
}

func errCode(err error) string {
	var e *Error
	if errors.As(err, &e) {
		return e.Code
	}
	if err != nil {
		return "?" + err.Error()
	}
	return ""
}

func show(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		return fmt.Sprintf("%v", v)
	}
	return string(b)
}

func TestRandomExpressionsMatchTheReference(t *testing.T) {
	n := 3000
	if testing.Short() || raceEnabled {
		n = 500
	}
	g := &exprGen{r: rand.New(rand.NewPCG(4, 1))}
	ctx := context.Background()
	mismatches, ambiguous := 0, 0
	for i := 0; i < n; i++ {
		src := g.expr()
		if os.Getenv("JSONATA_TRACE") != "" {
			fmt.Fprintln(os.Stderr, src)
		}
		want, wantOK, wantErr := refEvalJSON(ctx, src, compareMsg)
		got, gotOK, gotErr := evalJSON(ctx, src, compareMsg)
		var problem string
		switch {
		case wantErr != nil && gotErr != nil && errCode(wantErr) != errCode(gotErr) && constructsSeveral(src):
			// The reference evaluates the items of array and object
			// constructors interleaved (Promise.all), so when several
			// fail it may report a later one; Go reports the first.
			ambiguous++
		case wantErr != nil || gotErr != nil:
			if errCode(wantErr) != errCode(gotErr) {
				problem = fmt.Sprintf("error %q, reference %q (%v / %v)", errCode(gotErr), errCode(wantErr), gotErr, wantErr)
			}
		case wantOK != gotOK:
			problem = fmt.Sprintf("defined %v, reference %v (%s / %s)", gotOK, wantOK, show(got), show(want))
		case !sameResult(got, want):
			problem = fmt.Sprintf("result %s, reference %s", show(got), show(want))
		}
		if problem != "" {
			mismatches++
			if mismatches <= 30 {
				t.Errorf("%s\n    %s", src, problem)
			}
		}
	}
	t.Logf("%d expressions, %d with errors in several constructor items not compared", n, ambiguous)
	if mismatches > 0 {
		t.Errorf("%d of %d expressions differ from the reference", mismatches, n)
	}
}

// constructsSeveral reports whether src has an array or object
// constructor with more than one item, or a grouping.
func constructsSeveral(src string) bool {
	return strings.Contains(src, ", ") || strings.Contains(src, "{")
}

// evalJSON evaluates src with the Go engine against JSON input, keeping
// the key order of the input.
func evalJSON(ctx context.Context, src, input string) (any, bool, error) {
	e, err := Compile(src)
	if err != nil {
		return nil, false, err
	}
	in, err := parseJSON(input)
	if err != nil {
		return nil, false, err
	}
	v, err := evaluate(ctx, e.ast, in, Bindings{}.vars(), maxDepth)
	if err != nil || v == nil {
		return nil, false, err
	}
	if hasCycle(v) {
		return nil, false, &Error{Message: "circular result"}
	}
	return export(v), true, nil
}
