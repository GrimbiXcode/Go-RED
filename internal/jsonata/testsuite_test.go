package jsonata

import (
	"context"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"
)

// suiteCase is one case of the official JSONata test suite
// (testdata/test-suite, see its README for origin and license).
type suiteCase struct {
	name      string
	expr      string
	data      any
	bindings  map[string]any
	result    any
	hasResult bool
	undefined bool
	code      string
	token     string
	hasToken  bool
	errFields *object
	timelimit time.Duration
	depth     int
}

const suiteDir = "testdata/test-suite"

func loadSuite(t testing.TB) []suiteCase {
	t.Helper()
	datasets := map[string]any{}
	files, err := os.ReadDir(filepath.Join(suiteDir, "datasets"))
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range files {
		b, err := os.ReadFile(filepath.Join(suiteDir, "datasets", f.Name()))
		if err != nil {
			t.Fatal(err)
		}
		v, err := parseJSON(string(b))
		if err != nil {
			t.Fatalf("dataset %s: %v", f.Name(), err)
		}
		datasets[strings.TrimSuffix(f.Name(), ".json")] = v
	}
	groups, err := os.ReadDir(filepath.Join(suiteDir, "groups"))
	if err != nil {
		t.Fatal(err)
	}
	var cases []suiteCase
	for _, g := range groups {
		if !g.IsDir() {
			continue
		}
		dir := filepath.Join(suiteDir, "groups", g.Name())
		entries, err := os.ReadDir(dir)
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range entries {
			if !strings.HasSuffix(e.Name(), ".json") {
				continue
			}
			b, err := os.ReadFile(filepath.Join(dir, e.Name()))
			if err != nil {
				t.Fatal(err)
			}
			spec, err := parseJSON(string(b))
			if err != nil {
				t.Fatalf("%s/%s: %v", g.Name(), e.Name(), err)
			}
			specs := []any{spec}
			if a, ok := spec.(*array); ok {
				specs = a.items
			}
			for i, s := range specs {
				name := g.Name() + "/" + strings.TrimSuffix(e.Name(), ".json")
				if len(specs) > 1 {
					name += fmt.Sprintf("[%d]", i)
				}
				cases = append(cases, toCase(t, name, dir, s.(*object), datasets))
			}
		}
	}
	return cases
}

func toCase(t testing.TB, name, dir string, o *object, datasets map[string]any) suiteCase {
	c := suiteCase{name: name}
	if v, ok := o.get("expr"); ok {
		c.expr = v.(string)
	}
	if v, ok := o.get("expr-file"); ok {
		b, err := os.ReadFile(filepath.Join(dir, v.(string)))
		if err != nil {
			t.Fatal(err)
		}
		c.expr = string(b)
	}
	if v, ok := o.get("data"); ok {
		c.data = v
	} else if v, ok := o.get("dataset"); ok && v != any(jnull) {
		d, found := datasets[v.(string)]
		if !found {
			t.Fatalf("%s: unknown dataset %v", name, v)
		}
		c.data = d
	}
	if v, ok := o.get("bindings"); ok {
		if bo, isObj := v.(*object); isObj {
			c.bindings = map[string]any{}
			for _, k := range bo.keys {
				c.bindings[k] = bo.vals[k]
			}
		}
	}
	if _, ok := o.get("undefinedResult"); ok {
		c.undefined = true
	} else if v, ok := o.get("result"); ok {
		c.result, c.hasResult = v, true
	}
	if v, ok := o.get("code"); ok {
		c.code = v.(string)
	}
	if v, ok := o.get("token"); ok {
		c.token, c.hasToken = v.(string), true
	}
	if v, ok := o.get("error"); ok {
		c.errFields = v.(*object)
		if code, ok := c.errFields.get("code"); ok {
			c.code = code.(string)
		}
	}
	if v, ok := o.get("timelimit"); ok {
		c.timelimit = time.Duration(v.(float64)) * time.Millisecond
	}
	if v, ok := o.get("depth"); ok {
		c.depth = int(v.(float64))
	}
	return c
}

// suiteEqual is chai's deep equality: object key order does not matter,
// -0 differs from 0, NaN equals NaN.
func suiteEqual(a, b any) bool {
	switch x := a.(type) {
	case float64:
		y, ok := b.(float64)
		if !ok {
			return false
		}
		if math.IsNaN(x) && math.IsNaN(y) {
			return true
		}
		return x == y && math.Signbit(x) == math.Signbit(y)
	case *array:
		y, ok := b.(*array)
		if !ok || len(x.items) != len(y.items) {
			return false
		}
		for i := range x.items {
			if !suiteEqual(x.items[i], y.items[i]) {
				return false
			}
		}
		return true
	case *object, map[string]any:
		if !isObject(b) || objLen(a) != objLen(b) {
			return false
		}
		for _, k := range objKeys(a) {
			bv, ok := objGet(b, k)
			if !ok {
				return false
			}
			av, _ := objGet(a, k)
			if !suiteEqual(av, bv) {
				return false
			}
		}
		return true
	}
	return deepEqual(a, b)
}

// runCase runs a case and returns a description of the failure, or "".
func runCase(c suiteCase) (failure string) {
	defer func() {
		if r := recover(); r != nil {
			failure = fmt.Sprintf("panic: %v", r)
		}
	}()
	ast, err := parse(c.expr)
	if err != nil {
		var e *Error
		if !errors.As(err, &e) {
			return "compile: " + err.Error()
		}
		if c.code == "" {
			return "unexpected compile error: " + err.Error()
		}
		if e.Code != c.code {
			return fmt.Sprintf("compile error code %s, want %s (%s)", e.Code, c.code, e.Message)
		}
		if c.hasToken && e.Token != c.token {
			return fmt.Sprintf("compile error token %q, want %q", e.Token, c.token)
		}
		return ""
	}
	ctx := context.Background()
	if c.timelimit > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, c.timelimit)
		defer cancel()
	}
	result, err := evaluate(ctx, ast, c.data, c.bindings, c.depth)
	if err != nil {
		code := ""
		var e *Error
		if errors.As(err, &e) {
			code = e.Code
		} else if errors.Is(err, context.DeadlineExceeded) {
			code = "U1001"
		}
		if c.code == "" {
			return "unexpected error: " + err.Error()
		}
		if code != c.code {
			return fmt.Sprintf("error code %s, want %s (%v)", code, c.code, err)
		}
		if c.errFields != nil && e != nil {
			for _, k := range c.errFields.keys {
				want := c.errFields.vals[k]
				var got any
				switch k {
				case "code":
					continue
				case "token":
					got = e.Token
				case "position":
					got = float64(e.Position)
				case "message":
					got = e.Message
				default:
					continue
				}
				if !suiteEqual(got, want) {
					return fmt.Sprintf("error %s = %v, want %v", k, got, want)
				}
			}
		}
		return ""
	}
	switch {
	case c.code != "":
		return fmt.Sprintf("want error %s, got %s", c.code, stringify(result, 0))
	case c.undefined:
		if result != nil {
			return "want undefined, got " + stringify(result, 0)
		}
	case c.hasResult:
		if !suiteEqual(result, c.result) {
			return fmt.Sprintf("got %s, want %s", describe(result), stringify(c.result, 0))
		}
	}
	return ""
}

func describe(v any) string {
	if v == nil {
		return "undefined"
	}
	var sb strings.Builder
	writeJSON(&sb, v, 0, 0, false)
	return sb.String()
}

// suiteExceptions lists the cases that are allowed to fail, each with the
// reason (see docs/NODE_RED_PARITY_PLAN.md, Phase 4.1).
var suiteExceptions = map[string]string{}

func TestOfficialSuite(t *testing.T) {
	cases := loadSuite(t)
	var failed []string
	filter := os.Getenv("JSONATA_SUITE")
	for _, c := range cases {
		if filter != "" && !strings.Contains(c.name, filter) {
			continue
		}
		done := make(chan string, 1)
		started := time.Now()
		go func() { done <- runCase(c) }()
		var f string
		select {
		case f = <-done:
		case <-time.After(30 * time.Second):
			f = "did not finish within 30s"
		}
		if d := time.Since(started); os.Getenv("JSONATA_SUITE_TIMES") != "" && d > 100*time.Millisecond {
			t.Logf("%s took %v", c.name, d)
		}
		if f != "" {
			if _, ok := suiteExceptions[c.name]; ok {
				continue
			}
			failed = append(failed, fmt.Sprintf("%s: %s\n    expr: %s", c.name, f, strings.TrimSpace(c.expr)))
		}
	}
	sort.Strings(failed)
	for _, f := range failed {
		t.Error(f)
	}
	t.Logf("%d cases, %d failed", len(cases), len(failed))
}
