package points

import (
	"fmt"
	"math"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

const (
	maxFields    = 30
	maxFieldText = 2000
)

var fieldName = regexp.MustCompile(`^[\p{L}\p{N}_][\p{L}\p{M}\p{N} _.-]{0,59}$`)

// ValidateFields checks the fields of a form; the error is fit for the user.
func ValidateFields(fields []registry.FormField) error {
	if len(fields) == 0 || len(fields) > maxFields {
		return fmt.Errorf("a form needs 1 to %d fields", maxFields)
	}
	seen := map[string]bool{}
	for _, f := range fields {
		if !fieldName.MatchString(f.Name) || seen[f.Name] {
			return fmt.Errorf("the fields of a form need different names of letters, digits, spaces and . _ -")
		}
		seen[f.Name] = true
		if utf8.RuneCountInString(f.Label) > maxLabel {
			return fmt.Errorf("a name may have at most %d characters", maxLabel)
		}
		if !slices.Contains(registry.FormFieldKinds, string(f.Kind)) {
			return fmt.Errorf("field %s has an unknown kind", f.Name)
		}
		if f.Kind == registry.FieldSelect {
			if err := ValidateOptions(f.Options); err != nil {
				return fmt.Errorf("field %s: %w", f.Name, err)
			}
		}
	}
	return nil
}

// ValidateOptions checks the choices of a question or field.
func ValidateOptions(options []string) error {
	if len(options) == 0 || len(options) > maxOptions {
		return fmt.Errorf("1 to %d options are needed", maxOptions)
	}
	for i, o := range options {
		if strings.TrimSpace(o) == "" || slices.Contains(options[:i], o) || utf8.RuneCountInString(o) > maxLabel {
			return fmt.Errorf("the options must differ, not be empty and have at most %d characters", maxLabel)
		}
	}
	return nil
}

// AcceptForm checks what somebody filled in and returns the fields of the
// form, nothing else. A field left empty is missing in the result; ErrValue
// when it is required or a value does not fit.
func AcceptForm(fields []registry.FormField, value any) (map[string]any, error) {
	in, ok := value.(map[string]any)
	if !ok {
		return nil, ErrValue
	}
	out := map[string]any{}
	for _, f := range fields {
		v := in[f.Name]
		if f.Kind == registry.FieldBoolean {
			b, ok := v.(bool)
			if v != nil && !ok {
				return nil, ErrValue
			}
			out[f.Name] = b
			continue
		}
		if s, ok := v.(string); v == nil || ok && strings.TrimSpace(s) == "" {
			if f.Required {
				return nil, ErrValue
			}
			continue
		}
		fits := false
		switch f.Kind {
		case registry.FieldNumber:
			n, ok := v.(float64)
			fits = ok && !math.IsNaN(n) && !math.IsInf(n, 0)
		case registry.FieldText:
			s, ok := v.(string)
			fits = ok && utf8.RuneCountInString(s) <= maxFieldText
		case registry.FieldSelect:
			s, ok := v.(string)
			fits = ok && slices.Contains(f.Options, s)
		case registry.FieldDate:
			s, _ := v.(string)
			_, err := time.Parse(time.DateOnly, s)
			fits = err == nil
		}
		if !fits {
			return nil, ErrValue
		}
		out[f.Name] = v
	}
	return out, nil
}
