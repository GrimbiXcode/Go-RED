package registry

import (
	"errors"
	"fmt"
	"maps"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// Settings of a node can refer to a value that is not in the flow: ${NAME} as
// the whole value of a property, or of a string in a list or an object. The
// name is that of an environment variable, a parameter of the server among
// them. The engine puts the value in when the node starts; the definition
// keeps the reference.

var envRef = regexp.MustCompile(`^\$\{([A-Za-z_][A-Za-z0-9_]{0,127})\}$`)

// EnvRef returns the name in ${NAME}.
func EnvRef(v any) (name string, ok bool) {
	s, _ := v.(string)
	if !strings.HasPrefix(s, "${") {
		return "", false
	}
	m := envRef.FindStringSubmatch(s)
	if m == nil {
		return "", false
	}
	return m[1], true
}

// IsReference reports whether the value of a credential property only says
// where the secret is (EnvRef, SecretRef). It is no secret itself: it is
// shown, exported and kept in flow files.
func IsReference(v any) bool {
	if _, ok := EnvRef(v); ok {
		return true
	}
	_, ok := SecretRef(v)
	return ok
}

// EnvLookup returns what ${name} stands for. credential says that it is for a
// credential property, the only ones that may get a secret.
type EnvLookup func(name string, credential bool) (string, error)

// ResolveEnv returns config with the values its references stand for,
// converted to the type of the property; config itself does not change. The
// error names the property.
func (m NodeMetadata) ResolveEnv(config map[string]any, lookup EnvLookup) (map[string]any, error) {
	fixed := map[string]bool{}
	if m.OutputsFrom != nil {
		fixed[m.OutputsFrom.Property] = true // the wires depend on it
	}
	if m.Buffer != nil {
		fixed["buffer"] = true // a node of its own in front of this one
	}
	for name := range fixed {
		if ref, ok := EnvRef(config[name]); ok {
			return nil, fmt.Errorf("%s: this setting cannot be a parameter (${%s})", name, ref)
		}
	}
	out, _, err := m.ConfigSchema.resolveEnv(config, lookup)
	return out, err
}

func (s Schema) resolveEnv(config map[string]any, lookup EnvLookup) (out map[string]any, copied bool, err error) {
	out = config
	failed := map[string]error{}
	names := envNames(config)
	for key, v := range config {
		if names[key] {
			continue
		}
		next, changed, err := s.Properties[key].resolveEnv(v, lookup)
		if err != nil {
			failed[key] = err
			continue
		}
		if !changed {
			continue
		}
		if !copied {
			out, copied = maps.Clone(config), true
		}
		out[key] = next
	}
	for _, key := range slices.Sorted(maps.Keys(failed)) {
		// What a hidden property says does not count.
		if p, known := s.Properties[key]; !known || p.visible(s, out) {
			return nil, false, fmt.Errorf("%s: %w", key, failed[key])
		}
	}
	return out, copied, nil
}

func (p Property) resolveEnv(v any, lookup EnvLookup) (out any, changed bool, err error) {
	switch p.Widget {
	case WidgetNodeSelect, WidgetCode: // IDs of nodes, and languages of their own
		return v, false, nil
	}
	switch x := v.(type) {
	case string:
		name, ok := EnvRef(x)
		if !ok {
			return v, false, nil
		}
		text, err := lookup(name, p.Widget == WidgetCredential)
		if err != nil {
			return nil, false, err
		}
		out, err := p.fromText(text)
		if err != nil {
			return nil, false, fmt.Errorf("${%s} %w", name, err)
		}
		return out, true, nil
	case map[string]any:
		return Schema{}.resolveEnv(x, lookup)
	case []any:
		var list []any
		for i, item := range x {
			var next any
			var changed bool
			var err error
			if m, ok := item.(map[string]any); ok && p.Items != nil {
				next, changed, err = p.Items.resolveEnv(m, lookup)
			} else {
				next, changed, err = Property{}.resolveEnv(item, lookup)
			}
			if err != nil {
				return nil, false, fmt.Errorf("%d: %w", i+1, err)
			}
			if !changed {
				continue
			}
			if list == nil {
				list = slices.Clone(x)
			}
			list[i] = next
		}
		if list == nil {
			return v, false, nil
		}
		return list, true, nil
	}
	return v, false, nil
}

// fromText converts the text of a variable to the type of the property and
// checks it as the editor does.
func (p Property) fromText(text string) (any, error) {
	var v any = text
	switch p.Type {
	case "number", "integer":
		f, err := strconv.ParseFloat(strings.TrimSpace(text), 64)
		if err != nil || math.IsNaN(f) || math.IsInf(f, 0) {
			return nil, errors.New("is not a number")
		}
		if p.Type == "integer" && f != math.Trunc(f) {
			return nil, errors.New("is not a whole number")
		}
		v = f
	case "boolean":
		b, err := strconv.ParseBool(strings.TrimSpace(text))
		if err != nil {
			return nil, errors.New("is neither true nor false")
		}
		v = b
	}
	if problem := p.validateValue(v); problem != "" {
		return nil, errors.New(problem)
	}
	if s, ok := v.(string); ok && s != "" && len(p.Options) > 0 && !slices.ContainsFunc(p.Options, func(o Option) bool { return o.Value == s }) {
		return nil, errors.New("is not one of the choices")
	}
	return v, nil
}

// envNames returns the keys of an object whose strings are names of
// variables, as typed values have them: {type: "env", value}, {fooType:
// "env", foo}.
func envNames(m map[string]any) map[string]bool {
	var out map[string]bool
	for key, v := range m {
		of, typed := strings.CutSuffix(key, "Type")
		if key == "type" {
			of, typed = "value", true
		}
		if !typed || v != TypedEnv {
			continue
		}
		if out == nil {
			out = map[string]bool{}
		}
		out[of] = true
	}
	return out
}

// envInText finds variables named in code and expressions.
var envInText = regexp.MustCompile("(?:\\benv\\.get\\(\\s*|\\$env\\(\\s*)[\"'`]([A-Za-z_][A-Za-z0-9_]*)[\"'`]")

// EnvNamesIn calls fn with the name of every variable that v, a setting of a
// node or all of them, refers to. needed is false where the node may do
// without the variable. A name put together by code is not found.
func EnvNamesIn(v any, fn func(name string, needed bool)) {
	switch x := v.(type) {
	case string:
		if name, ok := EnvRef(x); ok {
			fn(name, true)
			return
		}
		if !strings.Contains(x, "env") {
			return
		}
		for _, m := range envInText.FindAllStringSubmatch(x, -1) {
			fn(m[1], false)
		}
	case map[string]any:
		names := envNames(x)
		for key, item := range x {
			if names[key] {
				s, _ := item.(string)
				if name, ok := EnvRef(s); ok {
					s = name
				}
				if s != "" {
					fn(s, true)
				}
				continue
			}
			EnvNamesIn(item, fn)
		}
	case []any:
		for _, item := range x {
			EnvNamesIn(item, fn)
		}
	case []string:
		for _, item := range x {
			EnvNamesIn(item, fn)
		}
	}
}
