// Package msgschema checks values of messages and JSON texts against a JSON
// schema.
package msgschema

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"reflect"
	"strconv"
	"strings"
	"time"

	"github.com/santhosh-tekuri/jsonschema/v6"
	"golang.org/x/text/language"
	"golang.org/x/text/message"
)

const (
	// maxProblems is how many problems of one value are told.
	maxProblems = 10
	// maxDepth stops a value that contains itself.
	maxDepth = 200
	// whole is the path of the value itself.
	whole = "/"
)

// Schema is a compiled JSON schema. It is safe for concurrent use.
type Schema struct{ compiled *jsonschema.Schema }

// Problem is one violation of a schema.
type Problem struct {
	// Path leads to the value as a JSON pointer does, but is "/" for the whole.
	Path    string `json:"path"`
	Message string `json:"message"`
}

func (p Problem) String() string {
	if p.Path == whole {
		return p.Message
	}
	return p.Path + ": " + p.Message
}

// noLoader keeps a schema from reading files or addresses with $ref.
type noLoader struct{}

func (noLoader) Load(url string) (any, error) {
	return nil, fmt.Errorf("%s: a schema can only refer to itself", url)
}

// Compile reads a schema; without $schema it is one of draft 2020-12.
func Compile(text string) (*Schema, error) {
	doc, err := jsonschema.UnmarshalJSON(strings.NewReader(text))
	if err != nil {
		return nil, fmt.Errorf("the schema is not valid JSON: %w", err)
	}
	c := jsonschema.NewCompiler()
	c.UseLoader(noLoader{})
	c.AssertFormat()
	const name = "mem:///schema.json"
	if err := c.AddResource(name, doc); err != nil {
		return nil, err
	}
	compiled, err := c.Compile(name)
	if err != nil {
		return nil, err
	}
	return &Schema{compiled}, nil
}

// CheckJSON checks a JSON text. The error says that it is none.
func (s *Schema) CheckJSON(text []byte) ([]Problem, error) {
	v, err := jsonschema.UnmarshalJSON(bytes.NewReader(text))
	if err != nil {
		return nil, err
	}
	return s.problems(v)
}

// Check checks a value of a message. Times count as texts; a value that JSON
// does not have, such as a buffer, is a problem.
func (s *Schema) Check(v any) ([]Problem, error) {
	plain, problem := toJSON(v, nil)
	if problem != nil {
		return []Problem{*problem}, nil
	}
	return s.problems(plain)
}

func (s *Schema) problems(v any) ([]Problem, error) {
	err := s.compiled.Validate(v)
	var invalid *jsonschema.ValidationError
	if !errors.As(err, &invalid) {
		return nil, err
	}
	var list []Problem
	printer := message.NewPrinter(language.English)
	var walk func(e *jsonschema.ValidationError)
	walk = func(e *jsonschema.ValidationError) {
		if len(e.Causes) == 0 && len(list) < maxProblems {
			list = append(list, Problem{Path: pointer(e.InstanceLocation), Message: e.ErrorKind.LocalizedString(printer)})
		}
		for _, cause := range e.Causes {
			walk(cause)
		}
	}
	walk(invalid)
	return list, nil
}

var pointerEscapes = strings.NewReplacer("~", "~0", "/", "~1")

func pointer(path []string) string {
	if len(path) == 0 {
		return whole
	}
	var b strings.Builder
	for _, part := range path {
		b.WriteString("/" + pointerEscapes.Replace(part))
	}
	return b.String()
}

// toJSON returns v made of the types the library knows.
func toJSON(v any, path []string) (any, *Problem) {
	refuse := func(why string) (any, *Problem) { return nil, &Problem{pointer(path), why} }
	if len(path) > maxDepth {
		return nil, &Problem{whole, "nested too deeply"}
	}
	switch x := v.(type) {
	case nil, bool, string, json.Number:
		return x, nil
	case float64:
		if math.IsNaN(x) || math.IsInf(x, 0) {
			return refuse("is " + strconv.FormatFloat(x, 'g', -1, 64) + ", not a number of JSON")
		}
		return x, nil
	case []byte:
		return refuse("is a buffer, not a value of JSON")
	case time.Time:
		return x.Format(time.RFC3339Nano), nil
	}
	r := reflect.ValueOf(v)
	switch r.Kind() {
	case reflect.Bool:
		return r.Bool(), nil
	case reflect.String:
		return r.String(), nil
	case reflect.Float32, reflect.Float64:
		return toJSON(r.Float(), path)
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		return r.Int(), nil
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		return r.Uint(), nil
	case reflect.Slice, reflect.Array:
		out := make([]any, r.Len())
		for i := range out {
			e, problem := toJSON(r.Index(i).Interface(), append(path, strconv.Itoa(i)))
			if problem != nil {
				return nil, problem
			}
			out[i] = e
		}
		return out, nil
	case reflect.Map:
		if r.Type().Key().Kind() != reflect.String {
			break
		}
		out := make(map[string]any, r.Len())
		for it := r.MapRange(); it.Next(); {
			key := it.Key().String()
			e, problem := toJSON(it.Value().Interface(), append(path, key))
			if problem != nil {
				return nil, problem
			}
			out[key] = e
		}
		return out, nil
	}
	return refuse("is not a value of JSON")
}
