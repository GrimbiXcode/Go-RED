// Package openapi writes descriptions of HTTP endpoints in the OpenAPI format
// and reads such descriptions, to make endpoints from them.
package openapi

import (
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"unicode"
)

// Info is what a description says about itself.
type Info struct {
	Title, Version, Description string
	// Server is the address in front of the paths, empty: the server that
	// gave the description.
	Server string
}

// Access is how callers prove who they are.
type Access struct {
	// Scheme is one of the Scheme constants.
	Scheme string
	// Header has the key or the signature.
	Header string
	Roles  []string
}

// The ways to prove it.
const (
	SchemeBasic     = "basic"
	SchemeKey       = "key"
	SchemeToken     = "token"
	SchemeJWT       = "jwt"
	SchemeSignature = "signature"
	SchemeCert      = "certificate"
)

// Endpoint is an endpoint as the server has it: ":id" in the path is a
// parameter, "*" at the end stands for the rest.
type Endpoint struct {
	Method, Path         string
	Summary, Description string
	// Body and Answer are JSON schemas as texts, empty if not known.
	Body, Answer string
	Upload       bool
	Access       *Access // nil: open to all
}

type object = map[string]any

// Describe writes an OpenAPI 3.1 document.
func Describe(info Info, endpoints []Endpoint) map[string]any {
	d := &description{schemas: object{}, schemes: object{}, ids: map[string]bool{}}
	paths := object{}
	endpoints = slices.Clone(endpoints)
	slices.SortStableFunc(endpoints, func(a, b Endpoint) int {
		return strings.Compare(a.Path+" "+a.Method, b.Path+" "+b.Method)
	})
	for _, e := range endpoints {
		path, params := templated(e.Path)
		item, _ := paths[path].(object)
		if item == nil {
			item = object{}
			paths[path] = item
		}
		item[strings.ToLower(e.Method)] = d.operation(e, params)
	}
	about := object{"title": info.Title, "version": info.Version}
	if info.Description != "" {
		about["description"] = info.Description
	}
	doc := object{"openapi": "3.1.0", "info": about, "paths": paths}
	if info.Server != "" {
		doc["servers"] = []any{object{"url": info.Server}}
	}
	components := object{}
	if len(d.schemas) > 0 {
		components["schemas"] = d.schemas
	}
	if len(d.schemes) > 0 {
		components["securitySchemes"] = d.schemes
	}
	if len(components) > 0 {
		doc["components"] = components
	}
	return doc
}

type description struct {
	schemas, schemes object
	ids              map[string]bool
}

// templated turns "/users/:id/*" into "/users/{id}/{path}".
func templated(path string) (string, []any) {
	var params []any
	names := map[string]bool{}
	parts := strings.Split(path, "/")
	for i, part := range parts {
		name, text := "", ""
		switch {
		case part == "*" && i == len(parts)-1:
			name, text = "path", "The rest of the path, also with slashes"
			for names[name] {
				name += "_"
			}
		case strings.HasPrefix(part, ":") && len(part) > 1:
			name = part[1:]
		default:
			continue
		}
		parts[i] = "{" + name + "}"
		if names[name] {
			continue
		}
		names[name] = true
		p := object{"name": name, "in": "path", "required": true, "schema": object{"type": "string"}}
		if text != "" {
			p["description"] = text
		}
		params = append(params, p)
	}
	return strings.Join(parts, "/"), params
}

func (d *description) operation(e Endpoint, params []any) object {
	id := d.id(e)
	op := object{"operationId": id}
	if e.Summary != "" {
		op["summary"] = e.Summary
	}
	if e.Description != "" {
		op["description"] = e.Description
	}
	if params != nil {
		op["parameters"] = params
	}
	responses := object{}
	problem := func(status, text string) { responses[status] = object{"description": text} }
	switch {
	case e.Upload:
		op["requestBody"] = object{"content": object{"multipart/form-data": object{"schema": object{"type": "object"}}}}
	case e.Body != "":
		op["requestBody"] = object{"required": true, "content": object{"application/json": object{"schema": d.schema(id+"Body", e.Body)}}}
		problem("422", "The body does not match the schema")
	case e.Method == "POST" || e.Method == "PUT" || e.Method == "PATCH":
		op["requestBody"] = object{"content": object{"*/*": object{}}}
	}
	if e.Answer != "" {
		responses["200"] = object{"description": "The answer", "content": object{"application/json": object{"schema": d.schema(id+"Answer", e.Answer)}}}
	} else {
		problem("default", "The answer")
	}
	if e.Access != nil {
		problem("401", "Credentials are missing or wrong")
		problem("403", "The caller may not do this")
		name := d.scheme(*e.Access)
		op["security"] = []any{object{name: append([]string{}, e.Access.Roles...)}}
	}
	op["responses"] = responses
	return op
}

// id makes a name such as "getUsersId".
func (d *description) id(e Endpoint) string {
	var b strings.Builder
	b.WriteString(strings.ToLower(e.Method))
	for _, word := range strings.FieldsFunc(e.Path, func(r rune) bool { return r > unicode.MaxASCII || !unicode.IsLetter(r) && !unicode.IsDigit(r) }) {
		b.WriteString(strings.ToUpper(word[:1]) + word[1:])
	}
	id := b.String()
	for i := 2; d.ids[id]; i++ {
		id = b.String() + strconv.Itoa(i)
	}
	d.ids[id] = true
	return id
}

// schema puts a schema into the document. What it refers to in itself must
// be looked for at its new place.
func (d *description) schema(name, text string) object {
	var schema any
	if json.Unmarshal([]byte(text), &schema) != nil {
		return object{}
	}
	place := "#/components/schemas/" + name
	if root, ok := schema.(object); !ok || root["$id"] == nil {
		schema = walk(schema, func(s object) any {
			if ref, ok := s["$ref"].(string); ok && (ref == "#" || strings.HasPrefix(ref, "#/")) {
				s["$ref"] = place + ref[1:]
			}
			return s
		})
	}
	d.schemas[name] = schema
	return object{"$ref": place}
}

func (d *description) scheme(a Access) string {
	name, scheme := a.Scheme, object{}
	switch a.Scheme {
	case SchemeBasic:
		scheme = object{"type": "http", "scheme": "basic"}
	case SchemeToken:
		scheme = object{"type": "http", "scheme": "bearer"}
	case SchemeJWT:
		scheme = object{"type": "http", "scheme": "bearer", "bearerFormat": "JWT"}
	case SchemeCert:
		scheme = object{"type": "mutualTLS"}
	default:
		scheme = object{"type": "apiKey", "in": "header", "name": a.Header}
		if a.Scheme == SchemeSignature {
			scheme["description"] = "A signature (HMAC) of the request with a shared key"
		}
	}
	for i := 2; d.schemes[name] != nil && fmt.Sprint(d.schemes[name]) != fmt.Sprint(scheme); i++ {
		name = a.Scheme + strconv.Itoa(i)
	}
	d.schemes[name] = scheme
	return name
}

// The keywords of a schema that have schemas: one, a list or by name.
var (
	oneSchema   = []string{"items", "additionalProperties", "not", "if", "then", "else", "contains", "propertyNames", "unevaluatedItems", "unevaluatedProperties", "additionalItems"}
	listSchemas = []string{"allOf", "anyOf", "oneOf", "prefixItems", "items"}
	mapSchemas  = []string{"properties", "patternProperties", "$defs", "definitions", "dependentSchemas"}
)

// walk returns a copy of a schema in which f changed every schema, the inner
// ones first. Examples and the like, which only look like schemas, stay.
func walk(schema any, f func(object) any) any {
	s, ok := schema.(object)
	if !ok {
		return schema // true or false
	}
	out := make(object, len(s))
	for k, v := range s {
		out[k] = v
	}
	for _, k := range oneSchema {
		if inner, ok := out[k].(object); ok {
			out[k] = walk(inner, f)
		}
	}
	for _, k := range listSchemas {
		if list, ok := out[k].([]any); ok {
			list = slices.Clone(list)
			for i := range list {
				list[i] = walk(list[i], f)
			}
			out[k] = list
		}
	}
	for _, k := range mapSchemas {
		if named, ok := out[k].(object); ok {
			next := make(object, len(named))
			for name, inner := range named {
				next[name] = walk(inner, f)
			}
			out[k] = next
		}
	}
	return f(out)
}
