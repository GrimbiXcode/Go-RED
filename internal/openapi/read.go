package openapi

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"math"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/GrimbiXcode/Go-RED/internal/msgschema"
)

const (
	maxOperations = 500
	maxRefs       = 20 // from one reference to the next
)

// Spec is what a description has for making endpoints.
type Spec struct {
	Title, Description string
	Operations         []Operation
	Warnings           []string
}

// Operation is an endpoint to make.
type Operation struct {
	Endpoint
	Name string
	// Secured says that the description asks for credentials.
	Secured bool
	// Status and Example are the example of a good answer; HasExample false:
	// there is none.
	Status     int
	Example    any
	HasExample bool
}

// Is reports whether a decoded text is an OpenAPI or Swagger document.
func Is(doc map[string]any) bool {
	_, isNew := doc["openapi"]
	_, isOld := doc["swagger"]
	return isNew || isOld
}

// Decode reads JSON or YAML. It reports false if the text is no document of
// this kind.
func Decode(text []byte) (map[string]any, bool) {
	var raw any
	if yaml.Unmarshal(text, &raw) != nil {
		return nil, false
	}
	doc, ok := plain(raw).(object)
	return doc, ok && Is(doc)
}

// plain gives YAML the shape of JSON: names are texts, there are no times
// and no infinite numbers.
func plain(v any) any {
	switch v := v.(type) {
	case map[string]any:
		out := make(object, len(v))
		for k, inner := range v {
			out[k] = plain(inner)
		}
		return out
	case map[any]any:
		out := make(object, len(v))
		for k, inner := range v {
			out[fmt.Sprint(k)] = plain(inner)
		}
		return out
	case []any:
		out := make([]any, len(v))
		for i, inner := range v {
			out[i] = plain(inner)
		}
		return out
	case time.Time:
		if v.Equal(v.Truncate(24*time.Hour)) && v.Location() == time.UTC {
			return v.Format(time.DateOnly)
		}
		return v.Format(time.RFC3339Nano)
	case float64:
		if math.IsNaN(v) || math.IsInf(v, 0) {
			return nil
		}
	}
	return v
}

type reader struct {
	doc      object
	old      bool // 3.0, whose schemas are no real JSON schemas
	warnings []string
	warned   map[string]int
}

// warn notes something once, with how often it came.
func (r *reader) warn(format string, args ...any) {
	text := fmt.Sprintf(format, args...)
	if r.warned[text]++; r.warned[text] == 1 {
		r.warnings = append(r.warnings, text)
	}
}

// Read finds the operations of an OpenAPI 3 document.
func Read(doc map[string]any) (*Spec, error) {
	if _, ok := doc["swagger"]; ok {
		return nil, errors.New("the description has the format Swagger 2.0: convert it to OpenAPI 3 first")
	}
	version := fmt.Sprint(doc["openapi"])
	if !strings.HasPrefix(version, "3.") {
		return nil, fmt.Errorf("the description has the format OpenAPI %.20s, only 3 can be read", version)
	}
	r := &reader{doc: doc, old: strings.HasPrefix(version, "3.0"), warned: map[string]int{}}
	info, _ := doc["info"].(object)
	spec := &Spec{Title: text(info["title"]), Description: text(info["description"])}
	paths, _ := doc["paths"].(object)
	base := r.basePath()
	for _, path := range slices.Sorted(maps.Keys(paths)) {
		item, ok := r.follow(paths[path])
		if !ok {
			r.warn("%s cannot be read", path)
			continue
		}
		own, err := pathOf(base + path)
		if err != nil {
			r.warn("%s was left out: %v", path, err)
			continue
		}
		if _, ok := item["trace"]; ok {
			r.warn("%s: TRACE is not possible", path)
		}
		for _, method := range []string{"get", "post", "put", "patch", "delete", "head", "options"} {
			op, ok := item[method].(object)
			if !ok {
				continue
			}
			if len(spec.Operations) == maxOperations {
				return nil, fmt.Errorf("the description has more than %d endpoints", maxOperations)
			}
			spec.Operations = append(spec.Operations, r.operation(strings.ToUpper(method), own, item, op))
		}
	}
	spec.Warnings = r.warnings
	if len(spec.Operations) == 0 {
		return nil, errors.New("the description has no endpoints that can be made")
	}
	return spec, nil
}

func text(v any) string { s, _ := v.(string); return strings.TrimSpace(s) }

// basePath is the path of the first server.
func (r *reader) basePath() string {
	servers, _ := r.doc["servers"].([]any)
	if len(servers) == 0 {
		return ""
	}
	server, _ := servers[0].(object)
	address := text(server["url"])
	variables, _ := server["variables"].(object)
	for name, v := range variables {
		if v, ok := v.(object); ok {
			address = strings.ReplaceAll(address, "{"+name+"}", fmt.Sprint(v["default"]))
		}
	}
	u, err := url.Parse(address)
	if err != nil {
		r.warn("the path of the server %.100q was not taken over", address)
		return ""
	}
	return strings.TrimSuffix(u.Path, "/")
}

// pathOf turns "/users/{id}" into "/users/:id".
func pathOf(path string) (string, error) {
	parts := strings.Split(path, "/")
	for i, part := range parts {
		inner, isParam := strings.CutPrefix(part, "{")
		inner, ends := strings.CutSuffix(inner, "}")
		switch {
		case isParam && ends && inner != "" && !strings.ContainsAny(inner, "{}"):
			parts[i] = ":" + inner
		case strings.ContainsAny(part, "{}"):
			return "", errors.New("a parameter must be a whole part of the path")
		case strings.HasPrefix(part, ":") || part == "*":
			return "", fmt.Errorf("%q has another meaning here", part)
		}
	}
	if path = strings.Join(parts, "/"); !strings.HasPrefix(path, "/") {
		path = "/" + path
	}
	return path, nil
}

// follow resolves a reference in the document.
func (r *reader) follow(v any) (object, bool) {
	for range maxRefs {
		o, ok := v.(object)
		if !ok {
			return nil, false
		}
		ref, ok := o["$ref"].(string)
		if !ok {
			return o, true
		}
		if v, ok = r.at(ref); !ok {
			r.warn("%.200s cannot be found; only references in the same file are possible", ref)
			return nil, false
		}
	}
	return nil, false
}

// at returns what "#/a/b" points to.
func (r *reader) at(ref string) (any, bool) {
	pointer, ok := strings.CutPrefix(ref, "#/")
	if !ok {
		return nil, false
	}
	var v any = r.doc
	for _, token := range strings.Split(pointer, "/") {
		name := unescape(token)
		switch in := v.(type) {
		case object:
			if v, ok = in[name]; !ok {
				return nil, false
			}
		case []any:
			i, err := strconv.Atoi(name)
			if err != nil || i < 0 || i >= len(in) {
				return nil, false
			}
			v = in[i]
		default:
			return nil, false
		}
	}
	return v, true
}

func unescape(token string) string {
	if decoded, err := url.PathUnescape(token); err == nil {
		token = decoded
	}
	return strings.ReplaceAll(strings.ReplaceAll(token, "~1", "/"), "~0", "~")
}

func (r *reader) operation(method, path string, item, op object) Operation {
	where := method + " " + path
	out := Operation{Endpoint: Endpoint{Method: method, Path: path, Summary: text(op["summary"]), Description: text(op["description"])}}
	if out.Summary == "" {
		out.Summary = text(item["summary"])
	}
	if out.Name = text(op["operationId"]); out.Name == "" {
		out.Name = where
	}
	if params := r.parameters(item, op); params != "" {
		out.Description = strings.TrimSpace(out.Description + "\n\n" + params)
	}
	security, ok := op["security"].([]any)
	if !ok {
		security, _ = r.doc["security"].([]any)
	}
	out.Secured = len(security) > 0
	for _, s := range security {
		if one, ok := s.(object); ok && len(one) == 0 {
			out.Secured = false // also without
		}
	}
	if body, ok := r.follow(op["requestBody"]); ok {
		content, _ := body["content"].(object)
		if _, ok := content["multipart/form-data"]; ok {
			out.Upload = true
		} else if media := jsonOf(content); media != nil {
			out.Body = r.schema(media["schema"], where, true)
		}
	}
	r.answer(op, where, &out)
	return out
}

// jsonOf returns the JSON form of a content.
func jsonOf(content object) object {
	for _, kind := range slices.Sorted(maps.Keys(content)) {
		name, _, _ := strings.Cut(kind, ";")
		if name = strings.ToLower(strings.TrimSpace(name)); name == "application/json" || strings.HasSuffix(name, "+json") {
			media, _ := content[kind].(object)
			return media
		}
	}
	return nil
}

// parameters lists those that are not in the path: the endpoint does not
// check them.
func (r *reader) parameters(item, op object) string {
	var names []string
	lines := map[string]string{}
	for _, from := range []object{item, op} {
		list, _ := from["parameters"].([]any)
		for _, raw := range list {
			p, ok := r.follow(raw)
			if !ok || text(p["in"]) == "path" {
				continue
			}
			key := text(p["in"]) + " " + text(p["name"])
			line := "- `" + text(p["name"]) + "` (" + text(p["in"])
			if p["required"] == true {
				line += ", required"
			}
			line += ")"
			if about := text(p["description"]); about != "" {
				line += ": " + strings.Join(strings.Fields(about), " ")
			}
			if _, ok := lines[key]; !ok {
				names = append(names, key)
			}
			lines[key] = line
		}
	}
	if len(names) == 0 {
		return ""
	}
	all := []string{"Parameters:\n"}
	for _, name := range names {
		all = append(all, lines[name])
	}
	return strings.Join(all, "\n")
}

// answer takes the schema and the example of the first good answer.
func (r *reader) answer(op object, where string, out *Operation) {
	responses, _ := op["responses"].(object)
	for _, code := range slices.Sorted(maps.Keys(responses)) {
		if len(code) != 3 || code[0] != '2' {
			continue
		}
		if out.Status, _ = strconv.Atoi(code); out.Status == 0 {
			out.Status = 200 // 2XX
		}
		response, ok := r.follow(responses[code])
		if !ok {
			return
		}
		content, _ := response["content"].(object)
		if len(content) == 0 {
			out.HasExample = true // nothing to say
			return
		}
		media := jsonOf(content)
		if media == nil {
			return
		}
		out.Answer = r.schema(media["schema"], where, false)
		out.Example, out.HasExample = r.example(media)
		return
	}
}

func (r *reader) example(media object) (any, bool) {
	if v, ok := media["example"]; ok {
		return v, true
	}
	examples, _ := media["examples"].(object)
	for _, name := range slices.Sorted(maps.Keys(examples)) {
		if one, ok := r.follow(examples[name]); ok {
			if v, ok := one["value"]; ok {
				return v, true
			}
		}
	}
	schema, ok := r.follow(media["schema"])
	if !ok {
		return nil, false
	}
	if v, ok := schema["example"]; ok {
		return v, true
	}
	if list, _ := schema["examples"].([]any); len(list) > 0 {
		return list[0], true
	}
	return nil, false
}

// schema makes a JSON schema that stands on its own, as a text. An empty one
// checks nothing.
func (r *reader) schema(raw any, where string, request bool) string {
	if raw == nil {
		return ""
	}
	const ours, theirs = "#/$defs/", "#/components/schemas/"
	defs := object{}
	var open []string
	convert := func(schema any) any {
		return walk(schema, func(s object) any {
			if ref, ok := s["$ref"].(string); ok {
				rest, ok := strings.CutPrefix(ref, theirs)
				name, _, _ := strings.Cut(rest, "/")
				if _, found := r.at(ref); !ok || !found {
					r.warn("%s: %.200s cannot be found; what it stands for is not checked", where, ref)
					return object{}
				}
				if _, known := defs[unescape(name)]; !known {
					defs[unescape(name)] = nil
					open = append(open, unescape(name))
				}
				if r.old {
					return object{"$ref": ours + rest}
				}
				s["$ref"] = ours + rest
			}
			return r.clean(s, where, request)
		})
	}
	root := convert(raw)
	components, _ := r.doc["components"].(object)
	schemas, _ := components["schemas"].(object)
	for len(open) > 0 {
		name := open[0]
		open = open[1:]
		defs[name] = convert(schemas[name])
	}
	if o, ok := root.(object); ok && len(defs) > 0 {
		if has, ok := o["$defs"].(object); ok {
			maps.Copy(defs, has)
		}
		o["$defs"] = defs
	}
	out, err := json.MarshalIndent(root, "", "  ")
	if err == nil {
		_, err = msgschema.Compile(string(out))
	}
	if err != nil {
		r.warn("%s: a schema has mistakes and was left out", where)
		return ""
	}
	if string(out) == "{}" {
		return ""
	}
	return string(out)
}

// clean turns what OpenAPI has of its own into JSON schema.
func (r *reader) clean(s object, where string, request bool) object {
	for _, k := range []string{"example", "xml", "externalDocs", "discriminator"} {
		delete(s, k)
	}
	if pattern, ok := s["pattern"].(string); ok {
		if _, err := regexp.Compile(pattern); err != nil {
			r.warn("%s: the pattern %.100q cannot be used here and is not checked", where, pattern)
			delete(s, "pattern")
		}
	}
	// What only the other side sends cannot be required.
	if required, ok := s["required"].([]any); ok {
		properties, _ := s["properties"].(object)
		not := "writeOnly"
		if request {
			not = "readOnly"
		}
		s["required"] = slices.DeleteFunc(slices.Clone(required), func(name any) bool {
			p, _ := properties[fmt.Sprint(name)].(object)
			return p[not] == true
		})
	}
	if !r.old {
		return s
	}
	if s["nullable"] == true {
		if kind, ok := s["type"].(string); ok {
			s["type"] = []any{kind, "null"}
		}
		if values, ok := s["enum"].([]any); ok && !slices.Contains(values, nil) {
			s["enum"] = append(slices.Clone(values), nil)
		}
	}
	delete(s, "nullable")
	for limit, exclusive := range map[string]string{"minimum": "exclusiveMinimum", "maximum": "exclusiveMaximum"} {
		only, ok := s[exclusive].(bool)
		if !ok {
			continue
		}
		delete(s, exclusive)
		if v, ok := s[limit]; ok && only {
			s[exclusive] = v
			delete(s, limit)
		}
	}
	return s
}
