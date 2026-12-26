package opcua

import (
	"cmp"
	"context"
	"slices"
	"strings"

	"github.com/gopcua/opcua/ua"
)

// maxReferences bounds what is read of one node.
const maxReferences = 5000

// Classes of nodes.
const (
	ClassObject   = "object"
	ClassVariable = "variable"
	ClassMethod   = "method"
)

// Node is a node of the address space.
type Node struct {
	Address Address
	Name    string // as people should see it
	Class   string
	// Type is the type of a variable's value, "Float" or "Float[]".
	Type     string
	Writable bool // for this login
}

// RootAddress is the folder that holds everything of interest.
var RootAddress = Address{id: "i=85"}

// Browse returns what is directly below a node, sorted by name as people sort
// it. more reports that there is more than that.
func (c *Client) Browse(ctx context.Context, parent Address) (nodes []Node, more bool, err error) {
	s, err := c.connected(ctx)
	if err != nil {
		return nil, false, err
	}
	id, err := parent.resolve(s.Namespaces())
	if err != nil {
		return nil, false, err
	}
	refs, err := s.references(ctx, id, ua.BrowseDirectionForward, refHierarchical, ua.NodeClassObject|ua.NodeClassVariable|ua.NodeClassMethod)
	if err != nil {
		return nil, false, tidy(err)
	}
	more = len(refs) >= maxReferences
	seen := map[string]bool{}
	var variables []*ua.NodeID
	var at []int
	for _, r := range refs {
		child := local(r.NodeID, s.Namespaces())
		if child == nil || seen[child.String()] {
			continue
		}
		seen[child.String()] = true
		n := Node{Address: addressOf(child, s.Namespaces()), Name: nameOf(r)}
		switch r.NodeClass {
		case ua.NodeClassObject:
			n.Class = ClassObject
		case ua.NodeClassMethod:
			n.Class = ClassMethod
		default:
			n.Class = ClassVariable
			variables, at = append(variables, child), append(at, len(nodes))
		}
		nodes = append(nodes, n)
	}
	if err := s.describe(ctx, nodes, variables, at); err != nil {
		return nil, false, tidy(err)
	}
	slices.SortStableFunc(nodes, func(a, b Node) int { return natural(a.Name, b.Name) })
	return nodes, more, nil
}

func nameOf(r *ua.ReferenceDescription) string {
	if r.DisplayName != nil && r.DisplayName.Text != "" {
		return r.DisplayName.Text
	}
	if r.BrowseName != nil && r.BrowseName.Name != "" {
		return r.BrowseName.Name
	}
	return r.NodeID.NodeID.String()
}

// describe adds the types of variables and whether they can be written.
func (s *session) describe(ctx context.Context, nodes []Node, variables []*ua.NodeID, at []int) error {
	if len(variables) == 0 {
		return nil
	}
	access, err := s.read(ctx, variables, ua.AttributeIDUserAccessLevel)
	if err != nil {
		return err
	}
	types, err := s.read(ctx, variables, ua.AttributeIDDataType)
	if err != nil {
		return err
	}
	ranks, err := s.read(ctx, variables, ua.AttributeIDValueRank)
	if err != nil {
		return err
	}
	names := map[string]string{}
	for i, j := range at {
		if v := access[i].Value; v != nil {
			level, _ := v.Value().(uint8)
			nodes[j].Writable = level&uint8(ua.AccessLevelTypeCurrentWrite) != 0
		}
		if types[i].Value == nil {
			continue
		}
		id, _ := types[i].Value.Value().(*ua.NodeID)
		if id == nil {
			continue
		}
		name, ok := names[id.String()]
		if !ok {
			if name, err = s.dataTypeName(ctx, id); err != nil {
				return err
			}
			names[id.String()] = name
		}
		if v := ranks[i].Value; v != nil && name != "" {
			if rank, _ := v.Value().(int32); rank >= 1 {
				name += "[]"
			}
		}
		nodes[j].Type = name
	}
	return nil
}

func (s *session) dataTypeName(ctx context.Context, id *ua.NodeID) (string, error) {
	if n := id.IntID(); id.Namespace() == 0 && n >= 1 && n <= 24 {
		return typeName(ua.TypeID(n)), nil
	}
	names, err := s.read(ctx, []*ua.NodeID{id}, ua.AttributeIDDisplayName)
	if err != nil {
		return "", err
	}
	name, _ := fromVariant(names[0].Value, nil).(string)
	return name, nil
}

// natural compares names so that "Line 2" comes before "Line 10".
func natural(a, b string) int {
	x, y := strings.ToLower(a), strings.ToLower(b)
	for x != "" && y != "" {
		m, n := digits(x), digits(y)
		if m > 0 && n > 0 {
			p, q := strings.TrimLeft(x[:m], "0"), strings.TrimLeft(y[:n], "0")
			if c := cmp.Or(cmp.Compare(len(p), len(q)), cmp.Compare(p, q)); c != 0 {
				return c
			}
			x, y = x[m:], y[n:]
			continue
		}
		if x[0] != y[0] {
			return cmp.Compare(x[0], y[0])
		}
		x, y = x[1:], y[1:]
	}
	return cmp.Or(cmp.Compare(len(x), len(y)), cmp.Compare(a, b))
}

func digits(s string) int {
	n := 0
	for n < len(s) && s[n] >= '0' && s[n] <= '9' {
		n++
	}
	return n
}
