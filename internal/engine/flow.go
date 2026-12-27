package engine

import (
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/google/uuid"
)

// FlowStatus represents the current status of a flow.
type FlowStatus string

const (
	// FlowStatusInactive means the flow is not currently running.
	FlowStatusInactive FlowStatus = "inactive"
	// FlowStatusActive means the flow is currently running.
	FlowStatusActive FlowStatus = "active"
	// FlowStatusError means the last deploy of the flow failed.
	FlowStatusError FlowStatus = "error"
)

// Node represents a node in a flow.
type Node struct {
	// ID is a unique identifier for this node within the flow.
	ID string `json:"id"`

	// Type is the type of node (e.g., "http-request", "function").
	Type string `json:"type"`

	// Name is an optional display name for the node.
	Name string `json:"name,omitempty"`

	// Description is free text the user keeps with the node (Markdown).
	Description string `json:"description,omitempty"`

	// Config contains the configuration for this node.
	Config map[string]interface{} `json:"config"`

	// X and Y are the coordinates of the node in the UI.
	X float64 `json:"x"`
	Y float64 `json:"y"`

	// Disabled indicates whether this node is disabled.
	Disabled bool `json:"disabled"`

	// Processing says in which order the node handles its messages.
	Processing Processing `json:"processing,omitempty"`
}

// Processing is the order in which a node handles its messages.
type Processing string

const (
	// ProcessingAuto starts messages in the order they came. A node that
	// waits for something else (an HTTP answer, a delay) starts the next
	// one meanwhile.
	ProcessingAuto Processing = ""
	// ProcessingOrdered handles one message after the other: the next one
	// starts when the current one is complete.
	ProcessingOrdered Processing = "ordered"
	// ProcessingTopic is ProcessingOrdered for each msg.topic; messages of
	// different topics run at the same time.
	ProcessingTopic Processing = "topic"
	// ProcessingParallel runs messages at the same time, in any order.
	ProcessingParallel Processing = "parallel"
)

// Overflow is what happens to messages from outside while a flow is full.
type Overflow string

const (
	// OverflowWait makes the source wait, and with it the sender where the
	// protocol allows it (TCP, MQTT from QoS 1, HTTP).
	OverflowWait Overflow = ""
	// OverflowDrop loses the message; it is counted and shown.
	OverflowDrop Overflow = "drop"
)

// KeepFailed says which failed messages a flow stores, see failed.go.
type KeepFailed string

const (
	KeepFailedOff KeepFailed = ""
	// KeepFailedUnhandled stores what no Catch node took.
	KeepFailedUnhandled KeepFailed = "unhandled"
	// KeepFailedAll stores what a Catch node took as well.
	KeepFailedAll KeepFailed = "all"
)

// NodeConnection represents a connection between two nodes.
type NodeConnection struct {
	// ID is a unique identifier for this connection.
	ID string `json:"id"`

	// SourceNode is the ID of the source node.
	SourceNode string `json:"sourceNode"`

	// SourcePort is the ID of the source port (e.g., "output1").
	SourcePort string `json:"sourcePort"`

	// TargetNode is the ID of the target node.
	TargetNode string `json:"targetNode"`

	// TargetPort is the ID of the target port (e.g., "input").
	TargetPort string `json:"targetPort"`
}

// FlowConfig contains configuration options for a flow.
type FlowConfig struct {
	// MaxConcurrency bounds how many node executions of this flow run at the
	// same time; 0 means the engine-wide default (EngineConfig.MaxInflightPerFlow).
	MaxConcurrency int `json:"maxConcurrency"`

	// Environment holds the flow's environment variables. Nodes read them
	// through registry.NodeRuntime.Env, which falls back to the process
	// environment.
	Environment map[string]string `json:"environment"`

	// Overflow is what happens to messages from outside while the flow has
	// more messages waiting than the server allows.
	Overflow Overflow `json:"overflow,omitempty"`

	// KeepFailed says which failed messages are stored, to look at them and
	// to send them again.
	KeepFailed KeepFailed `json:"keepFailed,omitempty"`

	// RunOnReserve keeps the flow running while this server is the reserve of
	// another one (passive.go).
	RunOnReserve bool `json:"runOnReserve,omitempty"`
}

// Flow represents a complete flow definition.
type Flow struct {
	// ID is a unique identifier for this flow.
	ID string `json:"id"`

	// Name is a human-readable name for the flow.
	Name string `json:"name"`

	// Description provides additional information about the flow.
	Description string `json:"description"`

	// Order is the position of the flow's tab in the editor (ascending).
	Order int `json:"order"`

	// Nodes contains all nodes in the flow, keyed by their ID.
	Nodes map[string]*Node `json:"nodes"`

	// Connections contains all connections between nodes.
	Connections []NodeConnection `json:"connections"`

	// Groups frames nodes on the canvas and gives them environment
	// variables, keyed by group ID.
	Groups map[string]*Group `json:"groups,omitempty"`

	// Config contains flow-level configuration.
	Config FlowConfig `json:"config"`

	// Status is the current status of the flow.
	Status FlowStatus `json:"status"`

	// CreatedAt is when the flow was created.
	CreatedAt time.Time `json:"createdAt"`

	// UpdatedAt is when the flow definition was last edited.
	UpdatedAt time.Time `json:"updatedAt"`

	// DeployedAt is when the flow was last deployed successfully (zero if
	// never). UpdatedAt after DeployedAt means the definition has changes
	// that are not running yet.
	DeployedAt time.Time `json:"deployedAt,omitzero"`
}

// NewFlow creates a new Flow with default values.
func NewFlow(id, name string) *Flow {
	return &Flow{
		ID:          id,
		Name:        name,
		Description: "",
		Nodes:       make(map[string]*Node),
		Connections: []NodeConnection{},
		Config: FlowConfig{
			Environment: make(map[string]string),
		},
		Status:    FlowStatusInactive,
		CreatedAt: time.Now().UTC(),
		UpdatedAt: time.Now().UTC(),
	}
}

// AddNode adds a node to the flow.
func (f *Flow) AddNode(node *Node) error {
	if node.ID == "" {
		return errors.New("node ID cannot be empty")
	}
	if _, exists := f.Nodes[node.ID]; exists {
		return errors.New("node with ID " + node.ID + " already exists")
	}

	f.Nodes[node.ID] = node
	f.UpdatedAt = time.Now().UTC()
	return nil
}

// RemoveNode removes a node from the flow.
func (f *Flow) RemoveNode(nodeID string) error {
	if _, exists := f.Nodes[nodeID]; !exists {
		return errors.New("node with ID " + nodeID + " not found")
	}

	// Remove all connections involving this node
	var newConnections []NodeConnection
	for _, conn := range f.Connections {
		if conn.SourceNode != nodeID && conn.TargetNode != nodeID {
			newConnections = append(newConnections, conn)
		}
	}
	f.Connections = newConnections

	delete(f.Nodes, nodeID)
	f.UpdatedAt = time.Now().UTC()
	return nil
}

// AddConnection adds a connection between two nodes.
func (f *Flow) AddConnection(conn NodeConnection) error {
	// Validate source node exists
	if _, exists := f.Nodes[conn.SourceNode]; !exists {
		return errors.New("source node " + conn.SourceNode + " not found")
	}

	// Validate target node exists
	if _, exists := f.Nodes[conn.TargetNode]; !exists {
		return errors.New("target node " + conn.TargetNode + " not found")
	}

	// Check for duplicate connection
	for _, existing := range f.Connections {
		if existing.SourceNode == conn.SourceNode &&
			existing.SourcePort == conn.SourcePort &&
			existing.TargetNode == conn.TargetNode &&
			existing.TargetPort == conn.TargetPort {
			return errors.New("connection already exists")
		}
	}

	// Generate ID if not provided
	if conn.ID == "" {
		conn.ID = "conn-" + uuid.New().String()
	}

	f.Connections = append(f.Connections, conn)
	f.UpdatedAt = time.Now().UTC()
	return nil
}

// RemoveConnection removes a connection from the flow.
func (f *Flow) RemoveConnection(connectionID string) error {
	for i, conn := range f.Connections {
		if conn.ID == connectionID {
			f.Connections = append(f.Connections[:i], f.Connections[i+1:]...)
			f.UpdatedAt = time.Now().UTC()
			return nil
		}
	}
	return errors.New("connection with ID " + connectionID + " not found")
}

// Validate checks if the flow is valid.
func (f *Flow) Validate() error {
	// Check flow has at least one node
	if len(f.Nodes) == 0 {
		return errors.New("flow must have at least one node")
	}

	// Check all connections reference existing nodes
	for _, conn := range f.Connections {
		if _, exists := f.Nodes[conn.SourceNode]; !exists {
			return errors.New("connection references non-existent source node: " + conn.SourceNode)
		}
		if _, exists := f.Nodes[conn.TargetNode]; !exists {
			return errors.New("connection references non-existent target node: " + conn.TargetNode)
		}
	}

	if f.Config.Overflow != OverflowWait && f.Config.Overflow != OverflowDrop {
		return fmt.Errorf("unknown overflow setting %q", f.Config.Overflow)
	}
	switch f.Config.KeepFailed {
	case KeepFailedOff, KeepFailedUnhandled, KeepFailedAll:
	default:
		return fmt.Errorf("unknown setting %q for failed messages", f.Config.KeepFailed)
	}
	if err := validateProcessing(f.Nodes); err != nil {
		return err
	}
	return validateGroups(f.Groups, f.Nodes)
}

func validateProcessing(nodes map[string]*Node) error {
	for id, n := range nodes {
		switch n.Processing {
		case ProcessingAuto, ProcessingOrdered, ProcessingTopic, ProcessingParallel:
		default:
			return fmt.Errorf("node %s: unknown processing setting %q", id, n.Processing)
		}
	}
	return nil
}

// Clone creates a deep copy of the flow.
func (f *Flow) Clone() *Flow {
	clone := &Flow{
		ID:          f.ID,
		Name:        f.Name,
		Description: f.Description,
		Order:       f.Order,
		Nodes:       cloneNodes(f.Nodes),
		Connections: append(make([]NodeConnection, 0, len(f.Connections)), f.Connections...),
		Groups:      cloneGroups(f.Groups),
		Config:      f.Config,
		Status:      f.Status,
		CreatedAt:   f.CreatedAt,
		UpdatedAt:   f.UpdatedAt,
		DeployedAt:  f.DeployedAt,
	}

	clone.Config.Environment = cloneStringMap(f.Config.Environment)

	return clone
}

// cloneMap creates a deep copy of a map[string]interface{}.
func cloneMap(m map[string]interface{}) map[string]interface{} {
	if m == nil {
		return nil
	}

	clone := make(map[string]interface{}, len(m))
	for k, v := range m {
		clone[k] = v
	}
	return clone
}

// cloneStringMap creates a deep copy of a map[string]string.
func cloneStringMap(m map[string]string) map[string]string {
	if m == nil {
		return nil
	}

	clone := make(map[string]string, len(m))
	for k, v := range m {
		clone[k] = v
	}
	return clone
}

// Revision identifies the current version of the definition for
// optimistic concurrency (PUT /api/flows/{id} with baseRevision): it
// changes with every edit (UpdatedAt, to the nanosecond).
func (f *Flow) Revision() string {
	return strconv.FormatInt(f.UpdatedAt.UnixNano(), 10)
}
