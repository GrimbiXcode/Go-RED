package dto

import "github.com/GrimbiXcode/Go-RED/internal/engine"

// EnvVar is one environment variable of a group, a subflow (a property with
// its default) or a subflow instance (an override, in the instance node's
// config under "env"). Type is "str" (default), "num", "bool", "json" or
// "env" (Value names a variable of the enclosing scope).
type EnvVar struct {
	Name  string `json:"name"`
	Type  string `json:"type,omitempty"`
	Value string `json:"value"`
}

// Group frames nodes on the canvas. Nodes lists member node IDs and nested
// group IDs; Env applies to every member. Style is Node-RED's group style
// object (stroke, fill, label, color, ...), kept as it is.
type Group struct {
	ID    string                 `json:"id"`
	Name  string                 `json:"name,omitempty"`
	Nodes []string               `json:"nodes"`
	Style map[string]interface{} `json:"style,omitempty"`
	Env   []EnvVar               `json:"env,omitempty"`
	X     float64                `json:"x"`
	Y     float64                `json:"y"`
	W     float64                `json:"w"`
	H     float64                `json:"h"`
}

// SubflowPort is where a subflow's input or output sits in the subflow
// editor, with an optional label.
type SubflowPort struct {
	X     float64 `json:"x"`
	Y     float64 `json:"y"`
	Label string  `json:"label,omitempty"`
}

// Subflow is a reusable piece of flow (GET/POST /api/subflows, GET/PUT
// /api/subflows/{id}, the subflow:list broadcast). A node of type
// "subflow:<id>" places an instance. Connections may start at the pseudo
// node "$in" (the input) and end at "$out" with targetPort "<output
// index>". Inputs has at most one entry, Outputs one per output port.
type Subflow struct {
	ID          string           `json:"id"`
	Name        string           `json:"name"`
	Description string           `json:"description,omitempty"`
	Category    string           `json:"category,omitempty"`
	Color       string           `json:"color,omitempty"`
	Icon        string           `json:"icon,omitempty"`
	Nodes       map[string]Node  `json:"nodes"`
	Connections []Connection     `json:"connections"`
	Groups      map[string]Group `json:"groups,omitempty"`
	Inputs      []SubflowPort    `json:"inputs"`
	Outputs     []SubflowPort    `json:"outputs"`
	Env         []EnvVar         `json:"env,omitempty"`
	CreatedAt   string           `json:"createdAt,omitempty"`
	UpdatedAt   string           `json:"updatedAt,omitempty"`
	// Revision changes with every edit. PUT /api/subflows/{id} refuses a
	// body with another one than the current; without one there is no check.
	Revision string `json:"revision,omitempty"`
}

func envToWire(vars []engine.EnvVar) []EnvVar {
	if vars == nil {
		return nil
	}
	out := make([]EnvVar, len(vars))
	for i, v := range vars {
		out[i] = EnvVar(v)
	}
	return out
}

func envFromWire(vars []EnvVar) []engine.EnvVar {
	if vars == nil {
		return nil
	}
	out := make([]engine.EnvVar, len(vars))
	for i, v := range vars {
		out[i] = engine.EnvVar(v)
	}
	return out
}

// GroupsToWire converts engine groups; nil stays nil (omitted).
func GroupsToWire(groups map[string]*engine.Group) map[string]Group {
	if groups == nil {
		return nil
	}
	out := make(map[string]Group, len(groups))
	for id, g := range groups {
		out[id] = Group{
			ID: g.ID, Name: g.Name, Nodes: append([]string{}, g.Nodes...), Style: g.Style,
			Env: envToWire(g.Env), X: g.X, Y: g.Y, W: g.W, H: g.H,
		}
	}
	return out
}

// GroupsFromWire converts wire groups, keyed by their map key; an empty
// map becomes nil.
func GroupsFromWire(groups map[string]Group) map[string]*engine.Group {
	if len(groups) == 0 {
		return nil
	}
	out := make(map[string]*engine.Group, len(groups))
	for id, g := range groups {
		nodes := g.Nodes
		if nodes == nil {
			nodes = []string{}
		}
		out[id] = &engine.Group{
			ID: id, Name: g.Name, Nodes: nodes, Style: g.Style,
			Env: envFromWire(g.Env), X: g.X, Y: g.Y, W: g.W, H: g.H,
		}
	}
	return out
}

func portsToWire(ports []engine.SubflowPort) []SubflowPort {
	out := make([]SubflowPort, len(ports))
	for i, p := range ports {
		out[i] = SubflowPort(p)
	}
	return out
}

func portsFromWire(ports []SubflowPort) []engine.SubflowPort {
	out := make([]engine.SubflowPort, len(ports))
	for i, p := range ports {
		out[i] = engine.SubflowPort(p)
	}
	return out
}

// SubflowToWire converts an engine Subflow to its wire representation.
func SubflowToWire(sf *engine.Subflow) Subflow {
	nodes := make(map[string]Node, len(sf.Nodes))
	for id, n := range sf.Nodes {
		nodes[id] = NodeToWire(n)
	}
	conns := make([]Connection, len(sf.Connections))
	for i, c := range sf.Connections {
		conns[i] = ConnectionToWire(c)
	}
	return Subflow{
		ID:          sf.ID,
		Name:        sf.Name,
		Description: sf.Description,
		Category:    sf.Category,
		Color:       sf.Color,
		Icon:        sf.Icon,
		Nodes:       nodes,
		Connections: conns,
		Groups:      GroupsToWire(sf.Groups),
		Inputs:      portsToWire(sf.Inputs),
		Outputs:     portsToWire(sf.Outputs),
		Env:         envToWire(sf.Env),
		CreatedAt:   formatOptionalTime(sf.CreatedAt),
		UpdatedAt:   formatOptionalTime(sf.UpdatedAt),
		Revision:    sf.Revision(),
	}
}

// SubflowFromWire converts a wire Subflow to an engine Subflow. Timestamps
// are not taken from the wire; the engine sets them.
func SubflowFromWire(w Subflow) *engine.Subflow {
	sf := &engine.Subflow{
		ID:          w.ID,
		Name:        w.Name,
		Description: w.Description,
		Category:    w.Category,
		Color:       w.Color,
		Icon:        w.Icon,
		Nodes:       make(map[string]*engine.Node, len(w.Nodes)),
		Connections: make([]engine.NodeConnection, len(w.Connections)),
		Groups:      GroupsFromWire(w.Groups),
		Inputs:      portsFromWire(w.Inputs),
		Outputs:     portsFromWire(w.Outputs),
		Env:         envFromWire(w.Env),
	}
	for id, n := range w.Nodes {
		sf.Nodes[id] = NodeFromWire(id, n)
	}
	for i, c := range w.Connections {
		sf.Connections[i] = ConnectionFromWire(c)
	}
	return sf
}

// ReplaceSubflow copies the editable fields of src into dst, keeping dst's
// ID and timestamps (PUT /api/subflows/{id}).
func ReplaceSubflow(dst, src *engine.Subflow) {
	id, created, updated := dst.ID, dst.CreatedAt, dst.UpdatedAt
	*dst = *src
	dst.ID, dst.CreatedAt, dst.UpdatedAt = id, created, updated
}
