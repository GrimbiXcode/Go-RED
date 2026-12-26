package opcua

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/gopcua/opcua/ua"
)

// method is what the server says about a method.
type method struct {
	object *ua.NodeID // it belongs to
	inputs []argument
}

type argument struct {
	name string
	kind
}

// Call calls a method. An empty object is the one the method belongs to.
// input is an array with the arguments in their order, an object with them by
// name, or the value of the only one.
func (c *Client) Call(ctx context.Context, object, address Address, input any) ([]any, error) {
	s, err := c.connected(ctx)
	if err != nil {
		return nil, err
	}
	id, err := address.resolve(s.Namespaces())
	if err != nil {
		return nil, err
	}
	m, err := s.method(ctx, id)
	if err != nil {
		return nil, tidy(err)
	}
	owner := m.object
	if !object.IsZero() {
		if owner, err = object.resolve(s.Namespaces()); err != nil {
			return nil, err
		}
	}
	if owner == nil {
		return nil, errors.New("the server does not say which object the method belongs to; enter it")
	}
	args, err := m.arguments(input, s.Namespaces())
	if err != nil {
		return nil, err
	}
	res, err := s.Client.Call(ctx, &ua.CallMethodRequest{ObjectID: owner, MethodID: id, InputArguments: args})
	if err != nil {
		if unanswered(err) {
			return nil, ErrUncertain
		}
		return nil, tidy(err)
	}
	if code := Status(res.StatusCode); !code.Good() {
		for i, code := range res.InputArgumentResults {
			if !Status(code).Good() && i < len(m.inputs) {
				return nil, fmt.Errorf("argument %s: %w", m.inputs[i].name, Status(code))
			}
		}
		return nil, code
	}
	out := make([]any, len(res.OutputArguments))
	for i, v := range res.OutputArguments {
		out[i] = fromVariant(v, s.Namespaces())
	}
	return out, nil
}

// method finds out what a method needs. The answer is kept.
func (s *session) method(ctx context.Context, id *ua.NodeID) (*method, error) {
	s.mu.Lock()
	m := s.methods[id.String()]
	s.mu.Unlock()
	if m != nil {
		return m, nil
	}
	m = &method{}
	parents, err := s.references(ctx, id, ua.BrowseDirectionInverse, refComponent, ua.NodeClassObject)
	if err != nil {
		return nil, err
	}
	if len(parents) > 0 {
		m.object = local(parents[0].NodeID, s.Namespaces())
	}
	properties, err := s.references(ctx, id, ua.BrowseDirectionForward, refProperty, ua.NodeClassVariable)
	if err != nil {
		return nil, err
	}
	for _, p := range properties {
		if p.BrowseName == nil || p.BrowseName.Name != "InputArguments" {
			continue
		}
		values, err := s.read(ctx, []*ua.NodeID{local(p.NodeID, s.Namespaces())}, ua.AttributeIDValue)
		if err != nil {
			return nil, err
		}
		if values[0].Value == nil {
			continue
		}
		list, _ := values[0].Value.Value().([]*ua.ExtensionObject)
		for _, item := range list {
			a, ok := item.Value.(*ua.Argument)
			if !ok {
				return nil, errors.New("the server describes the arguments in a way that Go-RED cannot read")
			}
			in := argument{name: a.Name, kind: kind{rank: a.ValueRank}}
			if in.id, err = s.builtin(ctx, a.DataType); err != nil {
				return nil, err
			}
			m.inputs = append(m.inputs, in)
		}
	}
	s.mu.Lock()
	s.methods[id.String()] = m
	s.mu.Unlock()
	return m, nil
}

func (m *method) arguments(input any, namespaces []string) ([]*ua.Variant, error) {
	names := make([]string, len(m.inputs))
	for i, in := range m.inputs {
		names[i] = in.name
	}
	want := fmt.Sprintf("the method takes %d arguments: %s", len(names), strings.Join(names, ", "))
	var values []any
	switch x := input.(type) {
	case []any:
		values = x
		if len(names) == 1 && m.inputs[0].rank >= 1 {
			if len(x) != 1 {
				values = []any{x} // the array itself
			} else if _, inner := x[0].([]any); !inner {
				values = []any{x}
			}
		}
	case map[string]any:
		for _, name := range names {
			value, ok := x[name]
			if !ok {
				return nil, fmt.Errorf("argument %s is missing", name)
			}
			values = append(values, value)
		}
		for _, name := range slices.Sorted(maps.Keys(x)) {
			if len(names) > 0 && !slices.Contains(names, name) {
				return nil, fmt.Errorf("there is no argument %s; %s", name, want)
			}
		}
	default:
		if len(names) == 1 {
			values = []any{input}
		}
	}
	if len(names) == 0 {
		return nil, nil // whatever started the flow
	}
	if len(values) != len(names) {
		return nil, errors.New(want)
	}
	out := make([]*ua.Variant, len(values))
	for i, in := range m.inputs {
		if in.id == ua.TypeIDVariant {
			return nil, fmt.Errorf("argument %s: the server does not say which type it has", in.name)
		}
		v, err := toVariant(in.kind, values[i], namespaces)
		if err != nil {
			return nil, fmt.Errorf("argument %s: %w", in.name, err)
		}
		out[i] = v
	}
	return out, nil
}
