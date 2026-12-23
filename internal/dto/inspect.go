package dto

import "github.com/GrimbiXcode/Go-RED/internal/engine"

// NodeContainer is the flow or subflow a node lives in.
type NodeContainer struct {
	// Kind is "flow", "subflow" or "shared" (the config nodes of all flows;
	// ID is "_shared").
	Kind string `json:"kind"`
	ID   string `json:"id"`
	Name string `json:"name"`
}

// SearchHit is one node found by GET /api/search. Property and Value show
// the config value that matched, if the match was not in the node's ID,
// name, type or description.
type SearchHit struct {
	Container NodeContainer `json:"container"`
	NodeID    string        `json:"nodeId"`
	Type      string        `json:"type"`
	Name      string        `json:"name,omitempty"`
	Disabled  bool          `json:"disabled,omitempty"`
	Property  string        `json:"property,omitempty"`
	Value     string        `json:"value,omitempty"`
}

// SearchResponse answers GET /api/search; More says that the limit cut
// hits off.
type SearchResponse struct {
	Hits []SearchHit `json:"hits"`
	More bool        `json:"more"`
}

// ConfigNode is one config node (GET /api/config-nodes) with the IDs of
// the nodes that use it: in the same flow or subflow, for a shared one
// anywhere (UsedIn says where). Changed means that a shared one was edited
// since it was deployed. Status is what the running node shows.
type ConfigNode struct {
	Container NodeContainer `json:"container"`
	NodeID    string        `json:"nodeId"`
	Type      string        `json:"type"`
	Name      string        `json:"name,omitempty"`
	Disabled  bool          `json:"disabled,omitempty"`
	UsedBy    []string      `json:"usedBy"`

	UsedIn  []ConfigNodeUse `json:"usedIn,omitempty"`
	Changed bool            `json:"changed,omitempty"`
	Status  *NodeStatus     `json:"status,omitempty"`
}

// ConfigNodeUse counts the nodes in a flow or subflow, or among the shared
// config nodes, that use a shared config node.
type ConfigNodeUse struct {
	Container NodeContainer `json:"container"`
	Nodes     int           `json:"nodes"`
}

// MoveConfigNodeResponse answers POST and DELETE
// /api/flows/{id}/nodes/{node}/shared: both drafts after the move.
type MoveConfigNodeResponse struct {
	Flow   Flow `json:"flow"`
	Shared Flow `json:"shared"`
}

// DeployedFlow answers GET /api/flows/{id}/deployed: the definition the
// flow runs with. Secrets are masked in it, so ChangedSecrets lists per
// node ID the secret properties that differ in the draft. ChangedSubflows
// are the subflows it uses that were edited since the deploy.
type DeployedFlow struct {
	Flow            Flow                `json:"flow"`
	ChangedSecrets  map[string][]string `json:"changedSecrets"`
	ChangedSubflows []NodeContainer     `json:"changedSubflows"`
}

// ScheduleResponse answers GET /api/nodes/inject/schedule: the cron
// expression a schedule stands for and its next times (RFC 3339, in the
// server's time zone), or why it is not valid.
type ScheduleResponse struct {
	Cron  string   `json:"cron"`
	Next  []string `json:"next"`
	Zone  string   `json:"zone"`
	Error string   `json:"error,omitempty"`
}

// ContainerToWire converts an engine container.
func ContainerToWire(c engine.Container) NodeContainer {
	kind := "flow"
	switch {
	case c.Subflow:
		kind = "subflow"
	case c.Shared():
		kind = "shared"
	}
	return NodeContainer{Kind: kind, ID: c.ID, Name: c.Name}
}

// SearchHitsToWire converts search results; never nil.
func SearchHitsToWire(hits []engine.NodeHit) []SearchHit {
	out := make([]SearchHit, len(hits))
	for i, h := range hits {
		out[i] = SearchHit{
			Container: ContainerToWire(h.Container), NodeID: h.Node.ID, Type: h.Node.Type, Name: h.Node.Name,
			Disabled: h.Node.Disabled, Property: h.Property, Value: h.Value,
		}
	}
	return out
}

// ConfigNodesToWire converts the config node list; never nil.
func ConfigNodesToWire(nodes []engine.ConfigNodeInfo) []ConfigNode {
	out := make([]ConfigNode, len(nodes))
	for i, n := range nodes {
		out[i] = ConfigNode{
			Container: ContainerToWire(n.Container), NodeID: n.Node.ID, Type: n.Node.Type, Name: n.Node.Name,
			Disabled: n.Node.Disabled, UsedBy: append([]string{}, n.UsedBy...), Changed: n.Changed,
		}
		if n.Status != nil {
			status := NodeStatusToWire(*n.Status)
			out[i].Status = &status
		}
		for _, use := range n.UsedIn {
			out[i].UsedIn = append(out[i].UsedIn, ConfigNodeUse{Container: ContainerToWire(use.Container), Nodes: use.Nodes})
		}
	}
	return out
}

// DeployedToWire converts a deployed definition.
func DeployedToWire(d *engine.DeployedFlow) DeployedFlow {
	out := DeployedFlow{Flow: ToWire(d.Flow), ChangedSecrets: d.ChangedSecrets, ChangedSubflows: []NodeContainer{}}
	for _, c := range d.ChangedSubflows {
		out.ChangedSubflows = append(out.ChangedSubflows, ContainerToWire(c))
	}
	return out
}
