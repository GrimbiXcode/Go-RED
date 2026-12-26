// Package parameters holds the parameters of a server: named values that
// differ between servers running the same flows, such as the address of a
// machine, a limit or a password. Flows refer to them by name, so that the
// flow itself is the same everywhere.
package parameters

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"
)

// Kind says what a parameter holds.
type Kind string

const (
	// Text is a string.
	Text Kind = "text"
	// Number is a float64.
	Number Kind = "number"
	// Boolean is a bool.
	Boolean Kind = "boolean"
	// Secret is a string that only credential properties of nodes get. It may
	// refer to a secret of the server, ${secret:name}.
	Secret Kind = "secret"
)

// Limits of a set.
const (
	MaxParameters  = 1000
	maxValue       = 64 << 10
	maxDescription = 500
)

// ErrInvalid means that a list of parameters cannot be used.
var ErrInvalid = errors.New("invalid parameter")

// Parameter is one named value.
type Parameter struct {
	Name        string `json:"name"`
	Kind        Kind   `json:"kind"`
	Value       any    `json:"value,omitempty"`
	Description string `json:"description,omitempty"`
}

// Text returns the value as an environment variable has it.
func (p Parameter) Text() string {
	switch v := p.Value.(type) {
	case string:
		return v
	case float64:
		return strconv.FormatFloat(v, 'f', -1, 64)
	case bool:
		return strconv.FormatBool(v)
	}
	return ""
}

var validName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]{0,127}$`)

func (p Parameter) check() error {
	if !validName.MatchString(p.Name) {
		return fmt.Errorf("%w: a name has letters, digits and _ only and does not begin with a digit: %.140q", ErrInvalid, p.Name)
	}
	for _, reserved := range []string{"GR_", "NR_"} {
		if strings.HasPrefix(p.Name, reserved) {
			return fmt.Errorf("%w %s: names that begin with %s are set by the server", ErrInvalid, p.Name, reserved)
		}
	}
	ok := false
	switch p.Kind {
	case Text, Secret:
		var s string
		if s, ok = p.Value.(string); ok && len(s) > maxValue {
			return fmt.Errorf("%w %s: the value is too long", ErrInvalid, p.Name)
		}
		if p.Kind == Secret && s == "" {
			return fmt.Errorf("%w %s: a secret needs a value", ErrInvalid, p.Name)
		}
	case Number:
		_, ok = p.Value.(float64)
	case Boolean:
		_, ok = p.Value.(bool)
	default:
		return fmt.Errorf("%w %s: unknown kind %.20q", ErrInvalid, p.Name, p.Kind)
	}
	if !ok {
		return fmt.Errorf("%w %s: the value is no %s", ErrInvalid, p.Name, p.Kind)
	}
	if utf8.RuneCountInString(p.Description) > maxDescription {
		return fmt.Errorf("%w %s: the description is too long", ErrInvalid, p.Name)
	}
	return nil
}

// Set is a list of parameters that never changes. A nil Set is empty.
type Set struct {
	list   []Parameter
	byName map[string]int
}

// New checks a list and returns it as a Set, sorted by name.
func New(list []Parameter) (*Set, error) {
	if len(list) > MaxParameters {
		return nil, fmt.Errorf("%w: more than %d parameters", ErrInvalid, MaxParameters)
	}
	s := &Set{list: slices.Clone(list), byName: make(map[string]int, len(list))}
	slices.SortFunc(s.list, func(a, b Parameter) int { return strings.Compare(a.Name, b.Name) })
	for i, p := range s.list {
		if err := p.check(); err != nil {
			return nil, err
		}
		if _, twice := s.byName[p.Name]; twice {
			return nil, fmt.Errorf("%w %s: the name is there twice", ErrInvalid, p.Name)
		}
		s.byName[p.Name] = i
	}
	return s, nil
}

// All returns the parameters by name.
func (s *Set) All() []Parameter {
	if s == nil {
		return nil
	}
	return slices.Clone(s.list)
}

// Get returns the parameter with this name.
func (s *Set) Get(name string) (Parameter, bool) {
	if s == nil {
		return Parameter{}, false
	}
	i, ok := s.byName[name]
	if !ok {
		return Parameter{}, false
	}
	return s.list[i], true
}

// Diff returns the names that nodes see differently in s and other: added,
// removed, with another value, or a secret in only one of them.
func (s *Set) Diff(other *Set) map[string]bool {
	out := map[string]bool{}
	if s == other {
		return out
	}
	names := map[string]bool{}
	for _, set := range []*Set{s, other} {
		if set != nil {
			for name := range maps.Keys(set.byName) {
				names[name] = true
			}
		}
	}
	for name := range names {
		a, inA := s.Get(name)
		b, inB := other.Get(name)
		if inA != inB || a.Text() != b.Text() || (a.Kind == Secret) != (b.Kind == Secret) {
			out[name] = true
		}
	}
	return out
}

// String keeps the values out of logs.
func (s *Set) String() string { return fmt.Sprintf("%d parameters", len(s.All())) }

// MarshalJSON keeps the values out of whatever holds a Set by accident.
func (s *Set) MarshalJSON() ([]byte, error) { return json.Marshal(s.String()) }
