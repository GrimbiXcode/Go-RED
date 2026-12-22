// Package typedvalue resolves Node-RED-style "typed input" values: a
// (type, value) pair such as {"str", "hello"} or {"msg", "payload.count"}
// that a node's configuration uses wherever Node-RED lets a user pick
// between a literal, a message property, flow/global context or an
// expression in the editor (Switch's rules, Change's set/to, Inject's
// properties, Template's fields, ...).
//
// Types: str, num, bool, json, bin (bytes from a JSON array or string),
// re (a regular expression), date (the current time), env, msg, flow,
// global and jsonata (an expression evaluated against the message, see
// internal/jsonata). msg, flow and global take property expressions as
// Node-RED writes them, with array indexes and quoted keys
// ("payload.items[0]['a b']", see ParsePath). Flow and global keys may
// name a context store as Node-RED does: "#:(file)::counter" (see
// ParseContextKey); a nested key reads into the value stored under its
// first segment.
package typedvalue

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"strconv"
	"time"

	"github.com/GrimbiXcode/Go-RED/internal/hostguard"
	"github.com/GrimbiXcode/Go-RED/internal/jsonata"
)

// Type identifies how Value should be interpreted.
type Type string

const (
	TypeString Type = "str"
	TypeNumber Type = "num"
	TypeBool   Type = "bool"
	TypeJSON   Type = "json"
	TypeEnv    Type = "env"
	TypeMsg    Type = "msg"
	TypeFlow   Type = "flow"
	TypeGlobal Type = "global"
	// TypeJSONata is a JSONata expression evaluated against the message.
	TypeJSONata Type = "jsonata"
	// TypeDate is the current time: "" milliseconds since the epoch (a
	// number), "iso" an ISO 8601 string in UTC, "object" a time.Time.
	TypeDate Type = "date"
	// TypeBin is a byte slice, written as a JSON array of byte values or
	// a JSON string (its UTF-8 bytes), as Node-RED's buffer editor stores it.
	TypeBin Type = "bin"
	// TypeRegexp is a regular expression (Go RE2 syntax); it resolves to a
	// *regexp.Regexp.
	TypeRegexp Type = "re"
)

// Value is a typed input as stored in a node's configuration.
type Value struct {
	Type  Type   `json:"type"`
	Value string `json:"value"`
}

// ContextGetter is the read side of a key-value context store. Both
// engine.ContextStore and any future backend implement it structurally, so
// this package has no dependency on internal/engine (which would create an
// import cycle, since engine will eventually construct Resolvers for
// nodes).
type ContextGetter interface {
	Get(key string) (interface{}, bool)
}

// Resolver supplies the data a Value may reference: the current message,
// and this flow's/the engine's context stores. FlowContext/GlobalContext
// may be nil if unavailable (e.g. in a unit test); resolving a "flow" or
// "global" Value against a nil store is an error.
type Resolver struct {
	Message       map[string]interface{}
	FlowContext   ContextGetter
	GlobalContext ContextGetter
	// Env looks up an environment variable for "env" values (the node's
	// view: flow environment first). Nil reads the process environment.
	Env func(name string) (string, bool)
	// Stores resolves "#:(store)::key" to a named context store; nil (or a
	// nil result) uses FlowContext/GlobalContext.
	Stores ContextStores
	// Context bounds a "jsonata" evaluation; nil means no deadline.
	Context context.Context
	// Now returns the current time for "date"; nil uses time.Now.
	Now func() time.Time
}

// Validate checks that the value can be resolved: literals parse, a
// regular expression compiles, a JSONata expression has no syntax error,
// a property expression is well formed. Nodes call it from Validate so a
// bad configuration fails at deploy instead of per message.
func (v Value) Validate() error {
	switch v.Type {
	case TypeString, TypeEnv, TypeDate:
		return nil
	case TypeMsg:
		_, err := ParsePath(v.Value)
		return err
	case TypeFlow, TypeGlobal:
		_, key := ParseContextKey(v.Value)
		if key == "" {
			return fmt.Errorf("typedvalue: %s key is empty", v.Type)
		}
		return nil
	case TypeJSONata:
		_, err := jsonata.Cached(v.Value)
		return err
	default:
		// The remaining types are literals: resolving them is the check.
		_, err := v.Resolve(Resolver{})
		return err
	}
}

// Resolve evaluates v against r, returning the resulting Go value.
func (v Value) Resolve(r Resolver) (interface{}, error) {
	switch v.Type {
	case TypeString:
		return v.Value, nil

	case TypeNumber:
		n, err := strconv.ParseFloat(v.Value, 64)
		if err != nil {
			return nil, fmt.Errorf("typedvalue: %q is not a valid number: %w", v.Value, err)
		}
		return n, nil

	case TypeBool:
		b, err := strconv.ParseBool(v.Value)
		if err != nil {
			return nil, fmt.Errorf("typedvalue: %q is not a valid bool: %w", v.Value, err)
		}
		return b, nil

	case TypeJSON:
		var out interface{}
		if err := json.Unmarshal([]byte(v.Value), &out); err != nil {
			return nil, fmt.Errorf("typedvalue: %q is not valid JSON: %w", v.Value, err)
		}
		return out, nil

	case TypeEnv:
		lookup := r.Env
		if lookup == nil {
			lookup = hostguard.LookupEnv
		}
		val, _ := lookup(v.Value)
		return val, nil

	case TypeMsg:
		val, _ := lookupPath(r.Message, v.Value)
		return val, nil

	case TypeDate:
		now := time.Now
		if r.Now != nil {
			now = r.Now
		}
		t := now()
		switch v.Value {
		case "", "ms":
			return float64(t.UnixMilli()), nil
		case "iso":
			return t.UTC().Format("2006-01-02T15:04:05.000Z"), nil
		case "object":
			return t, nil
		default:
			return nil, fmt.Errorf("typedvalue: unknown date format %q (want \"\", \"iso\" or \"object\")", v.Value)
		}

	case TypeBin:
		return parseBin(v.Value)

	case TypeRegexp:
		re, err := regexp.Compile(v.Value)
		if err != nil {
			return nil, fmt.Errorf("typedvalue: %q is not a valid regular expression: %w", v.Value, err)
		}
		return re, nil

	case TypeJSONata:
		val, _, err := v.Evaluate(r)
		return val, err

	case TypeFlow, TypeGlobal:
		def := r.FlowContext
		if v.Type == TypeGlobal {
			def = r.GlobalContext
		}
		store, key := contextFor(v.Type, v.Value, getterAccessor(def), r.Stores)
		if store == nil {
			return nil, fmt.Errorf("typedvalue: %s context is not available", v.Type)
		}
		val, _ := contextGet(store, key)
		return val, nil

	default:
		return nil, fmt.Errorf("typedvalue: unsupported type %q", v.Type)
	}
}

// Evaluate resolves a "jsonata" value: the expression runs against the
// message with $flowContext, $globalContext and $env bound to r's stores
// and environment, and extra bound as further variables ("A" is $A). The
// second result is false when the expression produced no value.
func (v Value) Evaluate(r Resolver, extra ...map[string]any) (interface{}, bool, error) {
	expr, err := jsonata.Cached(v.Value)
	if err != nil {
		return nil, false, err
	}
	ctx := r.Context
	if ctx == nil {
		ctx = context.Background()
	}
	b := r.bindings()
	if len(extra) > 0 {
		b.Extra = extra[0]
	}
	var input any
	if r.Message != nil {
		input = r.Message
	}
	return expr.Eval(ctx, input, b)
}

// bindings exposes r's context stores and environment to JSONata.
func (r Resolver) bindings() jsonata.Bindings {
	lookup := r.Env
	if lookup == nil {
		lookup = hostguard.LookupEnv
	}
	read := func(t Type, def ContextGetter) func(key, store string) any {
		return func(key, store string) any {
			if store != "" {
				key = "#:(" + store + ")::" + key
			}
			s, k := contextFor(t, key, getterAccessor(def), r.Stores)
			if s == nil {
				return nil
			}
			val, _ := contextGet(s, k)
			return val
		}
	}
	return jsonata.Bindings{
		FlowContext:   read(TypeFlow, r.FlowContext),
		GlobalContext: read(TypeGlobal, r.GlobalContext),
		Env: func(name string) string {
			val, _ := lookup(name)
			return val
		},
	}
}

// parseBin reads Node-RED's buffer notation: a JSON array of byte values
// or a JSON string.
func parseBin(s string) ([]byte, error) {
	var data interface{}
	if err := json.Unmarshal([]byte(s), &data); err != nil {
		return nil, fmt.Errorf("typedvalue: %q is not a valid buffer (want a JSON array or string): %w", s, err)
	}
	switch d := data.(type) {
	case string:
		return []byte(d), nil
	case []interface{}:
		out := make([]byte, len(d))
		for i, e := range d {
			n, ok := e.(float64)
			if !ok || n < 0 || n > 255 || n != float64(int(n)) {
				return nil, fmt.Errorf("typedvalue: buffer element %d (%v) is not a byte", i, e)
			}
			out[i] = byte(n)
		}
		return out, nil
	default:
		return nil, fmt.Errorf("typedvalue: %q is not a valid buffer (want a JSON array or string)", s)
	}
}

// getterAccessor adapts a read-only getter so contextFor can return either
// kind of store; the write methods are never called on it.
func getterAccessor(g ContextGetter) ContextAccessor {
	if g == nil {
		return nil
	}
	if a, ok := g.(ContextAccessor); ok {
		return a
	}
	return readOnly{g}
}

type readOnly struct{ ContextGetter }

func (readOnly) Set(string, interface{}) {}
func (readOnly) Delete(string)           {}

// lookupPath resolves a property expression ("payload.items[0].name",
// see ParsePath) against the message. A missing property at any depth,
// or an invalid expression, resolves to (nil, false), mirroring
// JavaScript's undefined rather than being an error.
func lookupPath(msg map[string]interface{}, path string) (interface{}, bool) {
	if msg == nil {
		return nil, false
	}
	if path == "" {
		return msg, true
	}
	segs := segmentsOf(path)
	if segs == nil {
		return nil, false
	}
	return get(msg, segs)
}
