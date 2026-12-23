package engine

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// SubflowTypePrefix starts the node type of a subflow instance: a node of
// type "subflow:<id>" runs the subflow with that ID in its place.
const SubflowTypePrefix = "subflow:"

// Pseudo node IDs inside a subflow definition. A connection from
// SubflowInputNode starts at the subflow's input; a connection to
// SubflowOutputNode ends at the output whose index is the TargetPort
// ("0", "1", ...). They are not nodes of the definition.
const (
	SubflowInputNode  = "$in"
	SubflowOutputNode = "$out"
)

// maxSubflowDepth bounds how deeply subflow instances may nest.
const maxSubflowDepth = 16

// SubflowID returns the subflow ID a node type refers to and whether the
// type is a subflow instance type at all.
func SubflowID(nodeType string) (string, bool) {
	if !strings.HasPrefix(nodeType, SubflowTypePrefix) {
		return "", false
	}
	id := strings.TrimPrefix(nodeType, SubflowTypePrefix)
	return id, id != ""
}

// EnvVar is one environment variable of a group, a subflow (its
// properties, with their default values) or a subflow instance (an
// override of a property). Type is how Value is read: "str", "num",
// "bool" and "json" are taken as written; "env" names another variable
// that is looked up in the enclosing scope.
type EnvVar struct {
	Name  string `json:"name"`
	Type  string `json:"type,omitempty"`
	Value string `json:"value"`
}

// Group frames nodes on the canvas, Node-RED's group. Nodes lists the IDs
// of the member nodes and of nested groups. Env gives every member its
// variables (a nested group's override the outer group's). Style is kept
// as Node-RED writes it (stroke, fill, label, color, ...) so it survives an
// import and export; X, Y, W and H are the frame on the canvas.
type Group struct {
	ID    string         `json:"id"`
	Name  string         `json:"name,omitempty"`
	Nodes []string       `json:"nodes"`
	Style map[string]any `json:"style,omitempty"`
	Env   []EnvVar       `json:"env,omitempty"`
	X     float64        `json:"x"`
	Y     float64        `json:"y"`
	W     float64        `json:"w"`
	H     float64        `json:"h"`
}

// Revision identifies the current version of the definition, like
// Flow.Revision.
func (s *Subflow) Revision() string {
	return strconv.FormatInt(s.UpdatedAt.UnixNano(), 10)
}

// Clone returns a deep copy of g.
func (g *Group) Clone() *Group {
	c := *g
	c.Nodes = append([]string(nil), g.Nodes...)
	c.Style = cloneMap(g.Style)
	c.Env = append([]EnvVar(nil), g.Env...)
	return &c
}

// SubflowPort is the position (and an optional label) of a subflow's input
// or output in the subflow editor.
type SubflowPort struct {
	X     float64 `json:"x"`
	Y     float64 `json:"y"`
	Label string  `json:"label,omitempty"`
}

// Subflow is a reusable piece of flow, Node-RED's subflow. Subflows are
// global: any flow (and any other subflow) can place instances of it, nodes
// of type SubflowTypePrefix+ID. Deploying a flow takes a snapshot of every
// subflow it uses, so editing a subflow changes running flows only when
// they are deployed again.
//
// Inputs has at most one entry; Outputs one per output port. Connections
// may start at SubflowInputNode and end at SubflowOutputNode. Env lists the
// subflow's properties with their defaults; an instance overrides them in
// its config ("env", a list of EnvVar).
type Subflow struct {
	ID          string            `json:"id"`
	Name        string            `json:"name"`
	Description string            `json:"description,omitempty"`
	Category    string            `json:"category,omitempty"`
	Color       string            `json:"color,omitempty"`
	Icon        string            `json:"icon,omitempty"`
	Nodes       map[string]*Node  `json:"nodes"`
	Connections []NodeConnection  `json:"connections"`
	Groups      map[string]*Group `json:"groups,omitempty"`
	Inputs      []SubflowPort     `json:"inputs"`
	Outputs     []SubflowPort     `json:"outputs"`
	Env         []EnvVar          `json:"env,omitempty"`
	CreatedAt   time.Time         `json:"createdAt"`
	UpdatedAt   time.Time         `json:"updatedAt"`
}

// NewSubflow returns an empty subflow with one input and one output.
func NewSubflow(id, name string) *Subflow {
	now := time.Now().UTC()
	return &Subflow{
		ID:          id,
		Name:        name,
		Nodes:       map[string]*Node{},
		Connections: []NodeConnection{},
		Inputs:      []SubflowPort{{X: 50, Y: 30}},
		Outputs:     []SubflowPort{{X: 400, Y: 30}},
		CreatedAt:   now,
		UpdatedAt:   now,
	}
}

// Validate checks the subflow's shape: at most one input, connections
// between existing nodes or the subflow's own input and outputs, groups
// that list existing members.
func (s *Subflow) Validate() error {
	if strings.TrimSpace(s.Name) == "" {
		return errors.New("subflow name is required")
	}
	if len(s.Inputs) > 1 {
		return errors.New("a subflow has at most one input")
	}
	for _, c := range s.Connections {
		switch {
		case c.SourceNode == SubflowInputNode:
			if len(s.Inputs) == 0 {
				return errors.New("connection from the input of a subflow without input")
			}
		case s.Nodes[c.SourceNode] == nil:
			return fmt.Errorf("connection references non-existent source node: %s", c.SourceNode)
		}
		switch {
		case c.TargetNode == SubflowOutputNode:
			i, err := strconv.Atoi(c.TargetPort)
			if err != nil || i < 0 || i >= len(s.Outputs) {
				return fmt.Errorf("connection to non-existent subflow output %q", c.TargetPort)
			}
		case s.Nodes[c.TargetNode] == nil:
			return fmt.Errorf("connection references non-existent target node: %s", c.TargetNode)
		}
	}
	if err := validateProcessing(s.Nodes); err != nil {
		return err
	}
	return validateGroups(s.Groups, s.Nodes)
}

// UsedSubflows returns the IDs of the subflows the nodes place directly.
func usedSubflows(nodes map[string]*Node) []string {
	seen := map[string]bool{}
	var out []string
	for _, n := range nodes {
		if id, ok := SubflowID(n.Type); ok && !seen[id] {
			seen[id] = true
			out = append(out, id)
		}
	}
	return out
}

// Clone returns a deep copy of s.
func (s *Subflow) Clone() *Subflow {
	c := *s
	c.Nodes = cloneNodes(s.Nodes)
	c.Connections = append([]NodeConnection{}, s.Connections...)
	c.Groups = cloneGroups(s.Groups)
	c.Inputs = append([]SubflowPort{}, s.Inputs...)
	c.Outputs = append([]SubflowPort{}, s.Outputs...)
	c.Env = append([]EnvVar(nil), s.Env...)
	return &c
}

func cloneNodes(nodes map[string]*Node) map[string]*Node {
	out := make(map[string]*Node, len(nodes))
	for k, v := range nodes {
		n := *v
		n.Config = cloneMap(v.Config)
		out[k] = &n
	}
	return out
}

func cloneGroups(groups map[string]*Group) map[string]*Group {
	if groups == nil {
		return nil
	}
	out := make(map[string]*Group, len(groups))
	for k, g := range groups {
		out[k] = g.Clone()
	}
	return out
}

// validateGroups checks that every group member exists (a node or another
// group), that no member belongs to two groups and that groups do not
// contain themselves.
func validateGroups(groups map[string]*Group, nodes map[string]*Node) error {
	owner := map[string]string{}
	for id, g := range groups {
		if g.ID != id {
			return fmt.Errorf("group %q is stored under %q", g.ID, id)
		}
		for _, m := range g.Nodes {
			if nodes[m] == nil && groups[m] == nil {
				return fmt.Errorf("group %q lists non-existent member %q", id, m)
			}
			if m == id {
				return fmt.Errorf("group %q contains itself", id)
			}
			if other, ok := owner[m]; ok && other != id {
				return fmt.Errorf("%q belongs to groups %q and %q", m, other, id)
			}
			owner[m] = id
		}
	}
	// A chain of parents longer than the number of groups is a cycle.
	for id := range groups {
		cur, steps := id, 0
		for {
			parent, ok := owner[cur]
			if !ok {
				break
			}
			if steps++; steps > len(groups) {
				return fmt.Errorf("groups nest in a cycle at %q", id)
			}
			cur = parent
		}
	}
	return nil
}
